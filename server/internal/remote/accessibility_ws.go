package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

type accViewer struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

func (v *accViewer) writeJSON(msg any) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	_ = v.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return v.ws.WriteJSON(msg)
}

// AccessibilityHub manages browser viewers subscribed to an Android device's on-demand
// AccessibilityService remote screen/control session.
type AccessibilityHub struct {
	db        *gorm.DB
	hub       *tunnel.Hub
	snapshots *SnapshotStore
	mu        sync.RWMutex
	viewers   map[string]map[*accViewer]struct{} // deviceUUID -> active browser viewers
}

func NewAccessibilityHub(db *gorm.DB, hub *tunnel.Hub) *AccessibilityHub {
	return &AccessibilityHub{
		db:      db,
		hub:     hub,
		viewers: make(map[string]map[*accViewer]struct{}),
	}
}

// SetSnapshotStore attaches the Device Wall SnapshotStore for 3-second sampled frame updates.
func (a *AccessibilityHub) SetSnapshotStore(store *SnapshotStore) {
	a.snapshots = store
}

// HandleAgentMessage relays acc_frame, acc_tree, and acc_state messages from the Agent
// to all browser viewers subscribed to that device.
func (a *AccessibilityHub) HandleAgentMessage(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
	if msg.Type == tunnel.MsgAccFrame && a.snapshots != nil {
		a.snapshots.HandleAccFrameSampled(sess.DeviceID, msg.Payload)
	}
	a.mu.RLock()
	set := a.viewers[sess.DeviceUUID]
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

// ServeWS upgrades an admin browser connection for Accessibility remote desktop control.
// Sends acc_session_start when the first viewer connects, and acc_session_stop when the last viewer leaves.
func (a *AccessibilityHub) ServeWS(c *gin.Context, dev *model.Device, userID uint, username string) {
	if !a.hub.IsOnline(dev.DeviceUUID) {
		c.JSON(http.StatusBadGateway, gin.H{
			"code":    502,
			"message": "设备隧道未在线，无法启动无障碍远控",
			"data":    nil,
		})
		return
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

	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	viewer := &accViewer{ws: ws}
	start := time.Now()
	clientIP := c.ClientIP()

	isFirst := a.addViewer(dev.DeviceUUID, viewer)
	if isFirst {
		_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStart, "", map[string]any{
			"fps":      fps,
			"quality":  quality,
			"maxWidth": maxWidth,
		})
	}

	defer func() {
		isLast := a.removeViewer(dev.DeviceUUID, viewer)
		if isLast {
			_ = a.hub.SendRPC(dev.DeviceUUID, tunnel.MsgAccSessionStop, "", map[string]any{})
		}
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
			Detail:     fmt.Sprintf("device=%s uuid=%s", dev.Name, dev.DeviceUUID),
			DurationMs: time.Since(start).Milliseconds(),
			CreatedAt:  time.Now().UTC(),
		}).Error
	}()

	// Send initial connection state to viewer
	_ = viewer.writeJSON(map[string]any{
		"type": tunnel.MsgAccState,
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"enabled":   dev.AccessibilityEnabled,
			"streaming": true,
			"adbdPort":  dev.AdbdPort,
			"message":   "connected",
		},
	})

	// Read browser remote control commands and relay to Agent over Control RPC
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

		// Accept both wrapped {type:"acc_cmd", payload:{...}} and flat {action:"tap", x:..., y:...}
		msgType := incoming.Type
		var payload any
		if msgType == tunnel.MsgAccSessionStart || msgType == tunnel.MsgAccSessionStop {
			if len(incoming.Payload) > 0 {
				payload = incoming.Payload
			} else {
				payload = map[string]any{}
			}
		} else {
			msgType = tunnel.MsgAccCmd
			if len(incoming.Payload) > 0 {
				payload = incoming.Payload
			} else {
				payload = json.RawMessage(data)
			}
		}

		if err := a.hub.SendRPC(dev.DeviceUUID, msgType, "", payload); err != nil {
			_ = viewer.writeJSON(map[string]any{
				"type": tunnel.MsgAccState,
				"ts":   time.Now().UnixMilli(),
				"payload": map[string]any{
					"streaming": false,
					"message":   "send command failed: " + err.Error(),
				},
			})
		}
	}
}

func (a *AccessibilityHub) addViewer(deviceUUID string, v *accViewer) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		set = make(map[*accViewer]struct{})
		a.viewers[deviceUUID] = set
	}
	wasEmpty := len(set) == 0
	set[v] = struct{}{}
	return wasEmpty
}

func (a *AccessibilityHub) removeViewer(deviceUUID string, v *accViewer) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	set := a.viewers[deviceUUID]
	if set == nil {
		return false
	}
	delete(set, v)
	if len(set) == 0 {
		delete(a.viewers, deviceUUID)
		return true
	}
	return false
}
