package remote

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/xtaci/smux"
	"gorm.io/gorm"
)

// ProjWSMagicByte prefixes MediaProjection H.264 binary frames sent over /accessibility/ws
// so browsers can unambiguously distinguish them from raw WebP screenshot binary frames.
// Wire format: [0x48('H'):1B][flags:1B][ptsUs:int64 BE (8B)][payload]
const ProjWSMagicByte byte = 0x48

type projStartParams struct {
	MaxWidth    int
	MaxFps      int
	Bitrate     int
	AutoConfirm bool
}

func (p projStartParams) toMap() map[string]any {
	return map[string]any{
		"maxWidth":    p.MaxWidth,
		"maxFps":      p.MaxFps,
		"bitrate":     p.Bitrate,
		"autoConfirm": p.AutoConfirm,
	}
}

type accViewer struct {
	ws         *websocket.Conn
	writeMu    sync.Mutex
	wantWebP   bool
	wantH264   bool
	projParams projStartParams

	h264Ch   chan []byte
	done     chan struct{}
	stopOnce sync.Once
}

func newAccViewer(ws *websocket.Conn) *accViewer {
	return &accViewer{
		ws:     ws,
		h264Ch: make(chan []byte, 64),
		done:   make(chan struct{}),
	}
}

func (v *accViewer) stop() {
	v.stopOnce.Do(func() {
		close(v.done)
	})
}

func (v *accViewer) writeJSON(msg any) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	_ = v.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return v.ws.WriteJSON(msg)
}

func (v *accViewer) writeBinary(data []byte) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	_ = v.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return v.ws.WriteMessage(websocket.BinaryMessage, data)
}

// enqueueH264 enqueues an immutable H.264 WS binary packet without blocking the Smux read loop.
// For slow viewers, Delta P-frames are dropped first while Meta/Config/IDR frames displace one stale entry.
func (v *accViewer) enqueueH264(pkt []byte, flags byte) {
	select {
	case <-v.done:
		return
	default:
	}

	select {
	case v.h264Ch <- pkt:
		return
	default:
	}

	if flags == tunnel.ProjFlagDelta {
		return
	}
	// Priority frame (Meta / SPS+PPS Config / IDR): evict oldest buffered frame and retry once.
	select {
	case <-v.h264Ch:
	default:
	}
	select {
	case v.h264Ch <- pkt:
	default:
	}
}

func (v *accViewer) runH264Writer() {
	for {
		select {
		case <-v.done:
			return
		case pkt := <-v.h264Ch:
			if err := v.writeBinary(pkt); err != nil {
				_ = v.ws.Close()
				return
			}
		}
	}
}

type deviceProjCache struct {
	streamID    uint64
	metaFrame   []byte // [0x48][0x03][ptsUs:8B][json]
	configFrame []byte // [0x48][0x01][ptsUs:8B][sps+pps]
}

// AccessibilityHub manages browser viewers subscribed to an Android device's on-demand
// AccessibilityService (WebP) and/or MediaProjection (H.264 30fps) remote desktop sessions.
type AccessibilityHub struct {
	db        *gorm.DB
	hub       *tunnel.Hub
	snapshots *SnapshotStore

	mu           sync.RWMutex
	viewers      map[string]map[*accViewer]struct{} // deviceUUID -> active browser viewers
	projCache    map[string]*deviceProjCache        // deviceUUID -> latest active 0x04 stream cache
	nextStreamID atomic.Uint64
}

func NewAccessibilityHub(db *gorm.DB, hub *tunnel.Hub) *AccessibilityHub {
	return &AccessibilityHub{
		db:        db,
		hub:       hub,
		viewers:   make(map[string]map[*accViewer]struct{}),
		projCache: make(map[string]*deviceProjCache),
	}
}

// SetSnapshotStore attaches the Device Wall SnapshotStore for 3-second sampled frame updates.
func (a *AccessibilityHub) SetSnapshotStore(store *SnapshotStore) {
	a.snapshots = store
}

// HandleAgentMessage relays acc_frame, acc_tree, acc_state, acc_clipboard, acc_input_result,
// proj_state, and record_status messages from the Agent to subscribed browser viewers.
func (a *AccessibilityHub) HandleAgentMessage(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
	if msg == nil || sess == nil {
		return
	}
	if msg.Type == tunnel.MsgAccFrame && a.snapshots != nil {
		a.snapshots.HandleAccFrameSampled(sess.DeviceID, msg.Payload)
	}

	webpOnly := msg.Type == tunnel.MsgAccFrame

	a.mu.RLock()
	set := a.viewers[sess.DeviceUUID]
	if len(set) == 0 {
		a.mu.RUnlock()
		return
	}
	list := make([]*accViewer, 0, len(set))
	for v := range set {
		if webpOnly && !v.wantWebP {
			continue
		}
		list = append(list, v)
	}
	a.mu.RUnlock()

	for _, v := range list {
		if err := v.writeJSON(msg); err != nil {
			_ = v.ws.Close()
		}
	}
}

// BroadcastRecordStatus broadcasts a record_status control message (e.g. from HTTP status/upload endpoints)
// to all active viewers connected to deviceUUID.
func (a *AccessibilityHub) BroadcastRecordStatus(deviceUUID string, payload json.RawMessage) {
	if a == nil || strings.TrimSpace(deviceUUID) == "" || len(payload) == 0 {
		return
	}
	msg := &tunnel.ControlMessage{
		Type:    tunnel.MsgRecordStatus,
		Ts:      time.Now().UnixMilli(),
		Payload: payload,
	}
	a.mu.RLock()
	set := a.viewers[deviceUUID]
	if len(set) == 0 {
		a.mu.RUnlock()
		return
	}
	list := make([]*accViewer, 0, len(set))
	for v := range set {
		list = append(list, v)
	}
	a.mu.RUnlock()

	for _, v := range list {
		if err := v.writeJSON(msg); err != nil {
			_ = v.ws.Close()
		}
	}
}

// HandleProjectionStream consumes an Agent-initiated Smux v2 0x04 MediaProjection stream:
// Frame format: [flags:1B][ptsUs:int64 BE][payloadLen:uint32 BE][payload] (max 4 MiB per frame).
// It caches the latest 0x03 metadata and 0x01 SPS/PPS frames and broadcasts WS BinaryMessage packets
// prefixed with magic byte 0x48 ('H') to all h264-subscribed viewers.
func (a *AccessibilityHub) HandleProjectionStream(sess *tunnel.AgentSession, stream *smux.Stream) {
	if sess == nil || stream == nil {
		return
	}
	sid := a.nextStreamID.Add(1)

	a.mu.Lock()
	a.projCache[sess.DeviceUUID] = &deviceProjCache{streamID: sid}
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		if cur, ok := a.projCache[sess.DeviceUUID]; ok && cur.streamID == sid {
			delete(a.projCache, sess.DeviceUUID)
		}
		a.mu.Unlock()
	}()

	var hdr [13]byte
	for {
		if _, err := io.ReadFull(stream, hdr[:]); err != nil {
			return
		}
		flags := hdr[0]
		payloadLen := binary.BigEndian.Uint32(hdr[9:13])
		if payloadLen > tunnel.MaxProjectionFrameSize {
			return
		}

		// Build immutable WS binary packet once: [0x48('H'):1B][flags:1B][ptsUs:8B BE][payload]
		wsPacket := make([]byte, 10+int(payloadLen))
		wsPacket[0] = ProjWSMagicByte
		wsPacket[1] = flags
		copy(wsPacket[2:10], hdr[1:9])
		if payloadLen > 0 {
			if _, err := io.ReadFull(stream, wsPacket[10:]); err != nil {
				return
			}
		}

		a.mu.Lock()
		if cur, ok := a.projCache[sess.DeviceUUID]; ok && cur.streamID == sid {
			switch flags {
			case tunnel.ProjFlagMeta:
				cur.metaFrame = wsPacket
			case tunnel.ProjFlagConfig:
				cur.configFrame = wsPacket
			}
		}
		if set := a.viewers[sess.DeviceUUID]; len(set) > 0 {
			for v := range set {
				if v.wantH264 {
					v.enqueueH264(wsPacket, flags)
				}
			}
		}
		a.mu.Unlock()
	}
}

// ServeWS upgrades an admin browser connection for dual-engine Accessibility (WebP) & MediaProjection (H.264) remote desktop.
// Independent viewer reference counts ensure acc_session_start/stop and proj_session_start/stop never interfere.
func (a *AccessibilityHub) ServeWS(c *gin.Context, dev *model.Device, userID uint, username string) {
	if !a.hub.IsOnline(dev.DeviceUUID) {
		c.JSON(http.StatusBadGateway, gin.H{
			"code":    502,
			"message": "设备隧道未在线，无法启动无障碍远控",
			"data":    nil,
		})
		return
	}

	mode := strings.ToLower(strings.TrimSpace(c.Query("mode")))
	if mode != "h264" {
		mode = "webp"
	}

	fps := 5
	if v, err := strconv.Atoi(c.Query("fps")); err == nil && v >= 1 && v <= 15 {
		fps = v
	}
	quality := 65
	if v, err := strconv.Atoi(c.Query("quality")); err == nil && v >= 20 && v <= 95 {
		quality = v
	}
	maxWidth := 720
	if v, err := strconv.Atoi(c.Query("maxWidth")); err == nil && v >= 240 && v <= 1440 {
		maxWidth = v
	}
	maxFps := 30
	if v, err := strconv.Atoi(c.Query("maxFps")); err == nil && v >= 5 && v <= 60 {
		maxFps = v
	}
	bitrate := 2000000
	if v, err := strconv.Atoi(c.Query("bitrate")); err == nil && v >= 200000 && v <= 12000000 {
		bitrate = v
	}
	policyAutoConfirm := a.resolveProjectionAutoConfirm(dev.GroupID)
	autoConfirm := policyAutoConfirm
	if rawAC := strings.TrimSpace(c.Query("autoConfirm")); rawAC != "" {
		if parsed, ok := parseLooseBool(rawAC); ok {
			autoConfirm = policyAutoConfirm && parsed
		}
	}

	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	viewer := newAccViewer(ws)
	go viewer.runH264Writer()

	start := time.Now()
	clientIP := c.ClientIP()

	a.registerViewer(dev.DeviceUUID, viewer)
	if mode == "h264" {
		initParams := projStartParams{
			MaxWidth:    maxWidth,
			MaxFps:      maxFps,
			Bitrate:     bitrate,
			AutoConfirm: autoConfirm,
		}
		prevH264, _, _, hasCached := a.enableH264(dev.DeviceUUID, viewer, initParams)
		if prevH264 == 0 {
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjSessionStart, "", initParams.toMap())
			if hasCached {
				_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjRequestIDR, "", map[string]any{})
			}
		} else {
			// Active H.264 session already running: cached meta/config were queued under lock; request immediate IDR.
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjRequestIDR, "", map[string]any{})
		}
	} else {
		prevWebP, _ := a.enableWebP(dev.DeviceUUID, viewer)
		if prevWebP == 0 {
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStart, "", map[string]any{
				"fps":      fps,
				"quality":  quality,
				"maxWidth": maxWidth,
			})
		}
	}

	defer func() {
		stopWebP, stopProj := a.removeViewer(dev.DeviceUUID, viewer)
		viewer.stop()
		if stopWebP {
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStop, "", map[string]any{})
		}
		if stopProj {
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjSessionStop, "", map[string]any{})
		}
		if a.db != nil {
			_ = a.db.Create(&model.SysAuditLog{
				UserID:     userID,
				Username:   username,
				Action:     "accessibility_remote_session",
				Resource:   "device",
				ResourceID: fmt.Sprintf("%d", dev.ID),
				Method:     "WS",
				Path:       c.Request.URL.Path,
				StatusCode: http.StatusSwitchingProtocols,
				ClientIP:   clientIP,
				Detail:     fmt.Sprintf("device=%s uuid=%s mode=%s", dev.Name, dev.DeviceUUID, mode),
				DurationMs: time.Since(start).Milliseconds(),
				CreatedAt:  time.Now().UTC(),
			}).Error
		}
	}()

	// Send initial connection state to viewer
	_ = viewer.writeJSON(map[string]any{
		"type": tunnel.MsgAccState,
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"enabled":       dev.AccessibilityEnabled,
			"streaming":     true,
			"adbdPort":      dev.AdbdPort,
			"mode":          mode,
			"imeEnabled":    dev.ImeEnabled,
			"imeActive":     dev.ImeActive,
			"imeAutoSwitch": dev.ImeAutoSwitch,
			"message":       "connected",
		},
	})

	// Read browser remote control commands and dynamic mode switches
	for {
		_, data, rerr := ws.ReadMessage()
		if rerr != nil {
			return
		}
		var incoming struct {
			Type    string          `json:"type"`
			Action  string          `json:"action"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(data, &incoming); err != nil {
			continue
		}

		switch incoming.Type {
		case tunnel.MsgProjSessionStart:
			livePolicyAutoConfirm := a.resolveProjectionAutoConfirm(dev.GroupID)
			projParams := normalizeProjStartParams(incoming.Payload, maxWidth, maxFps, bitrate, livePolicyAutoConfirm)
			prevH264, wasH264, paramsChanged, hasCached := a.enableH264(dev.DeviceUUID, viewer, projParams)
			if prevH264 == 0 {
				if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjSessionStart, "", projParams.toMap()); err != nil {
					sendCommandError(viewer, err)
					continue
				}
				if hasCached {
					_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjRequestIDR, "", map[string]any{})
				}
			} else if wasH264 {
				// Only forward proj_session_start when encoding parameters actually changed;
				// deduplicate identical initial onopen re-sends after ?mode=h264 connect.
				if paramsChanged {
					if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjSessionStart, "", projParams.toMap()); err != nil {
						sendCommandError(viewer, err)
					}
				}
			} else {
				// Second+ viewer switched to H.264: cached meta/config already replayed, request IDR keyframe.
				if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjRequestIDR, "", map[string]any{}); err != nil {
					sendCommandError(viewer, err)
				}
			}

		case tunnel.MsgProjSessionStop:
			if a.disableH264(dev.DeviceUUID, viewer) {
				if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjSessionStop, "", map[string]any{}); err != nil {
					sendCommandError(viewer, err)
				}
			}

		case tunnel.MsgProjRequestIDR:
			if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgProjRequestIDR, "", map[string]any{}); err != nil {
				sendCommandError(viewer, err)
			}

		case tunnel.MsgAccSessionStart:
			var accPayload any
			if len(incoming.Payload) > 0 && string(incoming.Payload) != "null" {
				accPayload = incoming.Payload
			} else {
				accPayload = map[string]any{
					"fps":      fps,
					"quality":  quality,
					"maxWidth": maxWidth,
				}
			}
			prevWebP, wasWebP := a.enableWebP(dev.DeviceUUID, viewer)
			if prevWebP == 0 || wasWebP {
				if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStart, "", accPayload); err != nil {
					sendCommandError(viewer, err)
				}
			}

		case tunnel.MsgAccSessionStop:
			if a.disableWebP(dev.DeviceUUID, viewer) {
				if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStop, "", map[string]any{}); err != nil {
					sendCommandError(viewer, err)
				}
			}

		default:
			// Accept both wrapped {type:"acc_cmd", payload:{...}} and flat {action:"tap", x:..., y:...}
			var payload any
			if len(incoming.Payload) > 0 {
				payload = incoming.Payload
			} else {
				payload = json.RawMessage(data)
			}
			if err := a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccCmd, "", payload); err != nil {
				sendCommandError(viewer, err)
			}
		}
	}
}

func sendCommandError(viewer *accViewer, err error) {
	_ = viewer.writeJSON(map[string]any{
		"type": tunnel.MsgAccState,
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"streaming": false,
			"message":   "send command failed: " + err.Error(),
		},
	})
}

func normalizeProjStartParams(raw json.RawMessage, defWidth, defFps, defBitrate int, policyAutoConfirm bool) projStartParams {
	var parsed struct {
		MaxWidth    int   `json:"maxWidth"`
		MaxFps      int   `json:"maxFps"`
		Bitrate     int   `json:"bitrate"`
		AutoConfirm *bool `json:"autoConfirm"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	w := parsed.MaxWidth
	if w <= 0 {
		w = defWidth
	}
	if w < 240 {
		w = 240
	} else if w > 1440 {
		w = 1440
	}
	f := parsed.MaxFps
	if f <= 0 {
		f = defFps
	}
	if f < 5 {
		f = 5
	} else if f > 60 {
		f = 60
	}
	br := parsed.Bitrate
	if br <= 0 {
		br = defBitrate
	}
	if br < 200000 {
		br = 200000
	} else if br > 12000000 {
		br = 12000000
	}
	// Double-AND tightening gate: when server policy disables autoConfirm, client requests can never override it to true.
	ac := policyAutoConfirm
	if parsed.AutoConfirm != nil {
		ac = policyAutoConfirm && *parsed.AutoConfirm
	}
	return projStartParams{
		MaxWidth:    w,
		MaxFps:      f,
		Bitrate:     br,
		AutoConfirm: ac,
	}
}

func parseLooseBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}

func (a *AccessibilityHub) resolveProjectionAutoConfirm(groupID uint) bool {
	if a.db == nil {
		return true
	}
	var rows []model.AgentRemoteConfig
	if groupID > 0 {
		a.db.Where("cfg_key = ? AND group_id IN ?", "projection.autoConfirm", []uint{0, groupID}).
			Order("group_id ASC").
			Find(&rows)
	} else {
		a.db.Where("cfg_key = ? AND group_id = 0", "projection.autoConfirm").Find(&rows)
	}
	val := true
	for _, r := range rows {
		if b, ok := parseLooseBool(r.Value); ok {
			val = b
		}
	}
	return val
}

func (a *AccessibilityHub) registerViewer(deviceUUID string, v *accViewer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		set = make(map[*accViewer]struct{})
		a.viewers[deviceUUID] = set
	}
	set[v] = struct{}{}
}

func (a *AccessibilityHub) enableWebP(deviceUUID string, v *accViewer) (prevWebP int, wasWebP bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		set = make(map[*accViewer]struct{})
		a.viewers[deviceUUID] = set
	}
	set[v] = struct{}{}
	for other := range set {
		if other.wantWebP {
			prevWebP++
		}
	}
	wasWebP = v.wantWebP
	v.wantWebP = true
	return prevWebP, wasWebP
}

func (a *AccessibilityHub) disableWebP(deviceUUID string, v *accViewer) (stoppedLast bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !v.wantWebP {
		return false
	}
	v.wantWebP = false
	for other := range a.viewers[deviceUUID] {
		if other.wantWebP {
			return false
		}
	}
	return true
}

func (a *AccessibilityHub) enableH264(deviceUUID string, v *accViewer, params projStartParams) (prevH264 int, wasH264 bool, paramsChanged bool, hasCached bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		set = make(map[*accViewer]struct{})
		a.viewers[deviceUUID] = set
	}
	set[v] = struct{}{}
	for other := range set {
		if other.wantH264 {
			prevH264++
		}
	}
	wasH264 = v.wantH264
	paramsChanged = !wasH264 || v.projParams != params
	v.wantH264 = true
	v.projParams = params

	// Replay cached 0x03 metadata and 0x01 SPS/PPS frames immediately for newly subscribed H.264 viewers.
	// Holding a.mu guarantees these frames enter v.h264Ch strictly before subsequent live stream frames.
	if !wasH264 {
		if cache := a.projCache[deviceUUID]; cache != nil {
			if len(cache.metaFrame) > 0 {
				v.enqueueH264(cache.metaFrame, tunnel.ProjFlagMeta)
				hasCached = true
			}
			if len(cache.configFrame) > 0 {
				v.enqueueH264(cache.configFrame, tunnel.ProjFlagConfig)
				hasCached = true
			}
		}
	}
	return prevH264, wasH264, paramsChanged, hasCached
}

func (a *AccessibilityHub) disableH264(deviceUUID string, v *accViewer) (stoppedLast bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !v.wantH264 {
		return false
	}
	v.wantH264 = false
	for other := range a.viewers[deviceUUID] {
		if other.wantH264 {
			return false
		}
	}
	return true
}

func (a *AccessibilityHub) removeViewer(deviceUUID string, v *accViewer) (stopWebP bool, stopProj bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		return false, false
	}
	hadWebP := v.wantWebP
	hadH264 := v.wantH264
	v.wantWebP = false
	v.wantH264 = false
	delete(set, v)

	remWebP := 0
	remH264 := 0
	for other := range set {
		if other.wantWebP {
			remWebP++
		}
		if other.wantH264 {
			remH264++
		}
	}
	if len(set) == 0 {
		delete(a.viewers, deviceUUID)
	}
	return hadWebP && remWebP == 0, hadH264 && remH264 == 0
}
