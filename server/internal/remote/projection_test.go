package remote_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/xtaci/smux"
)

func writeProjectionFrame(t *testing.T, w io.Writer, flags byte, ptsUs int64, payload []byte) {
	t.Helper()
	var hdr [13]byte
	hdr[0] = flags
	binary.BigEndian.PutUint64(hdr[1:9], uint64(ptsUs))
	binary.BigEndian.PutUint32(hdr[9:13], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		t.Fatalf("write projection header: %v", err)
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			t.Fatalf("write projection payload: %v", err)
		}
	}
}

func readNextBinaryFrame(t *testing.T, ws *websocket.Conn, timeout time.Duration) []byte {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(timeout))
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read ws binary frame: %v", err)
		}
		if mt == websocket.BinaryMessage {
			return data
		}
	}
}

func readNextTextMessageOfType(t *testing.T, ws *websocket.Conn, wantType string, timeout time.Duration) map[string]any {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(timeout))
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read ws text message %q: %v", wantType, err)
		}
		if mt != websocket.TextMessage {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err == nil && m["type"] == wantType {
			return m
		}
	}
}

func waitAgentControlType(t *testing.T, ch <-chan *tunnel.ControlMessage, want string, timeout time.Duration) *tunnel.ControlMessage {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case msg := <-ch:
			if msg.Type == want {
				return msg
			}
		case <-deadline:
			t.Fatalf("timed out waiting for agent control message %q", want)
		}
	}
}

func assertNoAgentControlMessage(t *testing.T, ch <-chan *tunnel.ControlMessage, wait time.Duration) {
	t.Helper()
	select {
	case msg := <-ch:
		t.Fatalf("unexpected agent control message %q (payload=%s)", msg.Type, string(msg.Payload))
	case <-time.After(wait):
	}
}

func TestProjectionStreamBroadcastCacheReplayAndRefCounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "proj_remote.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID:           "proj-dev-001",
		Name:                 "ProjPhone",
		Status:               1,
		AccessibilityEnabled: true,
		AdbdPort:             5555,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	hub.OnAccMessage = func(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
		accHub.HandleAgentMessage(sess, msg)
	}
	hub.OnProjectionStream = func(sess *tunnel.AgentSession, stream *smux.Stream) {
		accHub.HandleProjectionStream(sess, stream)
	}

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	r.GET("/acc/ws", func(c *gin.Context) {
		accHub.ServeWS(c, &dev, 1, "admin")
	})

	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	// Connect mock Agent Smux v2 client + 0x03 control stream
	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open control stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	agentMsgs := make(chan *tunnel.ControlMessage, 32)
	go func() {
		for {
			m, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			agentMsgs <- m
		}
	}()
	time.Sleep(100 * time.Millisecond)

	// 1. Viewer 1 joins in default WebP mode -> only acc_session_start sent
	vWebP, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=webp&fps=5", nil)
	if err != nil {
		t.Fatalf("dial webp viewer: %v", err)
	}
	defer vWebP.Close()
	waitAgentControlType(t, agentMsgs, tunnel.MsgAccSessionStart, 3*time.Second)
	assertNoAgentControlMessage(t, agentMsgs, 120*time.Millisecond)

	// 2. Viewer 2 joins in H.264 mode -> proj_session_start sent (WebP untouched)
	vH264A, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=h264&maxWidth=720&maxFps=30&bitrate=2000000&autoConfirm=true", nil)
	if err != nil {
		t.Fatalf("dial h264 viewer A: %v", err)
	}
	defer vH264A.Close()
	startMsg := waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStart, 3*time.Second)
	var startPayload map[string]any
	if err := json.Unmarshal(startMsg.Payload, &startPayload); err != nil {
		t.Fatalf("unmarshal proj_session_start payload: %v", err)
	}
	if int(startPayload["maxWidth"].(float64)) != 720 || int(startPayload["maxFps"].(float64)) != 30 ||
		int(startPayload["bitrate"].(float64)) != 2000000 || startPayload["autoConfirm"] != true {
		t.Fatalf("unexpected proj_session_start payload: %+v", startPayload)
	}

	// Identical proj_session_start right after ?mode=h264 connect MUST be deduplicated (no duplicate RPC to Agent),
	// whereas changing maxWidth/bitrate MUST forward a reconfiguration proj_session_start.
	_ = vH264A.WriteJSON(map[string]any{
		"type": tunnel.MsgProjSessionStart,
		"payload": map[string]any{
			"maxWidth":    720,
			"maxFps":      30,
			"bitrate":     2000000,
			"autoConfirm": true,
		},
	})
	assertNoAgentControlMessage(t, agentMsgs, 120*time.Millisecond)

	_ = vH264A.WriteJSON(map[string]any{
		"type": tunnel.MsgProjSessionStart,
		"payload": map[string]any{
			"maxWidth":    1080,
			"maxFps":      30,
			"bitrate":     4000000,
			"autoConfirm": true,
		},
	})
	reconfMsg := waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStart, 3*time.Second)
	var reconfPayload map[string]any
	_ = json.Unmarshal(reconfMsg.Payload, &reconfPayload)
	if int(reconfPayload["maxWidth"].(float64)) != 1080 || int(reconfPayload["bitrate"].(float64)) != 4000000 {
		t.Fatalf("expected updated reconfiguration params, got %+v", reconfPayload)
	}

	// 3. Agent opens Smux 0x04 MediaProjection stream and pushes Meta(0x03), Config(0x01), IDR(0x02), Delta(0x00)
	projStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open projection stream: %v", err)
	}
	defer projStream.Close()
	_, _ = projStream.Write([]byte{tunnel.StreamMediaProjection})

	metaJSON := []byte(`{"width":720,"height":1600,"screenWidth":1080,"screenHeight":2400,"fps":30,"bitrate":2000000}`)
	spsPps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1e, 0x00, 0x00, 0x00, 0x01, 0x68, 0xce, 0x3c, 0x80}
	idrData := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21}
	deltaData := []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9a, 0x22}

	writeProjectionFrame(t, projStream, tunnel.ProjFlagMeta, 0, metaJSON)
	writeProjectionFrame(t, projStream, tunnel.ProjFlagConfig, 1000, spsPps)
	writeProjectionFrame(t, projStream, tunnel.ProjFlagIDR, 33333, idrData)
	writeProjectionFrame(t, projStream, tunnel.ProjFlagDelta, 66666, deltaData)

	// Verify Viewer 2 receives all 4 binary packets prefixed with 0x48 ('H') + [flags][ptsUs BE][payload]
	expected := []struct {
		flags byte
		pts   int64
		body  []byte
	}{
		{tunnel.ProjFlagMeta, 0, metaJSON},
		{tunnel.ProjFlagConfig, 1000, spsPps},
		{tunnel.ProjFlagIDR, 33333, idrData},
		{tunnel.ProjFlagDelta, 66666, deltaData},
	}
	for i, exp := range expected {
		pkt := readNextBinaryFrame(t, vH264A, 3*time.Second)
		if len(pkt) < 10 || pkt[0] != remote.ProjWSMagicByte || pkt[1] != exp.flags {
			t.Fatalf("frame %d invalid header: len=%d magic=0x%02x flags=0x%02x", i, len(pkt), pkt[0], pkt[1])
		}
		gotPts := int64(binary.BigEndian.Uint64(pkt[2:10]))
		if gotPts != exp.pts {
			t.Fatalf("frame %d pts mismatch: got %d want %d", i, gotPts, exp.pts)
		}
		if !bytes.Equal(pkt[10:], exp.body) {
			t.Fatalf("frame %d payload mismatch: got %x want %x", i, pkt[10:], exp.body)
		}
	}

	// 4. Viewer 3 joins H.264 while stream is live:
	//    - MUST NOT re-send proj_session_start; MUST send proj_request_idr
	//    - MUST immediately receive cached 0x03 Meta + 0x01 Config frames!
	vH264B, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=h264", nil)
	if err != nil {
		t.Fatalf("dial h264 viewer B: %v", err)
	}
	defer vH264B.Close()

	idrReq := waitAgentControlType(t, agentMsgs, tunnel.MsgProjRequestIDR, 3*time.Second)
	if idrReq.Type != tunnel.MsgProjRequestIDR {
		t.Fatalf("expected proj_request_idr for late joiner, got %s", idrReq.Type)
	}

	replayedMeta := readNextBinaryFrame(t, vH264B, 3*time.Second)
	if replayedMeta[0] != remote.ProjWSMagicByte || replayedMeta[1] != tunnel.ProjFlagMeta || !bytes.Equal(replayedMeta[10:], metaJSON) {
		t.Fatalf("late joiner did not receive cached meta frame: %x", replayedMeta)
	}
	replayedCfg := readNextBinaryFrame(t, vH264B, 3*time.Second)
	if replayedCfg[0] != remote.ProjWSMagicByte || replayedCfg[1] != tunnel.ProjFlagConfig || !bytes.Equal(replayedCfg[10:], spsPps) {
		t.Fatalf("late joiner did not receive cached SPS/PPS frame: %x", replayedCfg)
	}

	// 5. Agent sends proj_state (with fallback="webp") and record_status -> broadcast to ALL viewers without disconnecting!
	projStateRaw, _ := json.Marshal(map[string]any{
		"active":   false,
		"fallback": "webp",
		"reason":   "user_denied",
		"message":  "用户拒绝投屏权限",
	})
	_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgProjState,
		Ts:      time.Now().UnixMilli(),
		Payload: projStateRaw,
	})
	recStatusRaw, _ := json.Marshal(map[string]any{
		"recordingUid": "rec-demo-1",
		"status":       "recording",
		"durationSec":  5,
	})
	_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgRecordStatus,
		Ts:      time.Now().UnixMilli(),
		Payload: recStatusRaw,
	})

	for _, viewer := range []*websocket.Conn{vWebP, vH264A, vH264B} {
		ps := readNextTextMessageOfType(t, viewer, tunnel.MsgProjState, 3*time.Second)
		pl := ps["payload"].(map[string]any)
		if pl["fallback"] != "webp" {
			t.Fatalf("expected proj_state fallback=webp, got %+v", pl)
		}
		rs := readNextTextMessageOfType(t, viewer, tunnel.MsgRecordStatus, 3*time.Second)
		rpl := rs["payload"].(map[string]any)
		if rpl["recordingUid"] != "rec-demo-1" || rpl["status"] != "recording" {
			t.Fatalf("unexpected record_status: %+v", rpl)
		}
	}

	// 6. Dynamic switch on Viewer 1: WebP -> H.264 (proj_session_start + acc_session_stop)
	//    - WebP count drops 1 -> 0 => Agent receives acc_session_stop!
	//    - H.264 count rises 2 -> 3 => Agent receives proj_request_idr (NOT duplicate proj_session_start)!
	_ = vWebP.WriteJSON(map[string]any{"type": tunnel.MsgProjSessionStart, "payload": map[string]any{"maxWidth": 720, "maxFps": 30}})
	_ = vWebP.WriteJSON(map[string]any{"type": tunnel.MsgAccSessionStop, "payload": map[string]any{}})
	waitAgentControlType(t, agentMsgs, tunnel.MsgProjRequestIDR, 3*time.Second)
	waitAgentControlType(t, agentMsgs, tunnel.MsgAccSessionStop, 3*time.Second)

	// Viewer 1 (now H.264) gets cached meta & SPS/PPS immediately!
	v1Meta := readNextBinaryFrame(t, vWebP, 3*time.Second)
	if v1Meta[0] != remote.ProjWSMagicByte || v1Meta[1] != tunnel.ProjFlagMeta {
		t.Fatalf("switched viewer did not receive cached meta frame")
	}
	v1Cfg := readNextBinaryFrame(t, vWebP, 3*time.Second)
	if v1Cfg[0] != remote.ProjWSMagicByte || v1Cfg[1] != tunnel.ProjFlagConfig {
		t.Fatalf("switched viewer did not receive cached config frame")
	}

	// 7. Disconnect vH264A and vH264B -> H.264 count drops 3 -> 1 => MUST NOT send proj_session_stop yet!
	_ = vH264A.Close()
	_ = vH264B.Close()
	assertNoAgentControlMessage(t, agentMsgs, 200*time.Millisecond)

	// 8. Last H.264 viewer switches back to WebP (proj_session_stop + acc_session_start)
	//    -> Agent MUST receive proj_session_stop and acc_session_start!
	_ = vWebP.WriteJSON(map[string]any{"type": tunnel.MsgProjSessionStop, "payload": map[string]any{}})
	waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStop, 3*time.Second)

	_ = vWebP.WriteJSON(map[string]any{"type": tunnel.MsgAccSessionStart, "payload": map[string]any{"fps": 5, "quality": 65}})
	waitAgentControlType(t, agentMsgs, tunnel.MsgAccSessionStart, 3*time.Second)

	// 9. Last viewer disconnects -> Agent receives acc_session_stop (and NOT duplicate proj_session_stop)
	_ = vWebP.Close()
	waitAgentControlType(t, agentMsgs, tunnel.MsgAccSessionStop, 3*time.Second)
	assertNoAgentControlMessage(t, agentMsgs, 150*time.Millisecond)
}

func TestProjectionAutoConfirmPolicyCannotBeBypassed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "proj_policy.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID:           "proj-policy-dev",
		Name:                 "PolicyPhone",
		GroupID:              1,
		Status:               1,
		AccessibilityEnabled: true,
	}
	st.DB.Create(&dev)
	st.DB.Create(&model.AgentRemoteConfig{
		GroupID:   0,
		CfgKey:    "projection.autoConfirm",
		Value:     "false",
		ValueType: "bool",
	})

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	accHub := remote.NewAccessibilityHub(st.DB, hub)

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	r.GET("/acc/ws", func(c *gin.Context) {
		accHub.ServeWS(c, &dev, 1, "admin")
	})

	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()
	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})
	agentMsgs := make(chan *tunnel.ControlMessage, 16)
	go func() {
		for {
			m, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			agentMsgs <- m
		}
	}()
	time.Sleep(100 * time.Millisecond)

	// 1. Query ?mode=h264&autoConfirm=true MUST NOT bypass server projection.autoConfirm=false
	v1, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=h264&maxWidth=720&autoConfirm=true", nil)
	if err != nil {
		t.Fatalf("dial v1: %v", err)
	}
	msg1 := waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStart, 3*time.Second)
	var pl1 map[string]any
	_ = json.Unmarshal(msg1.Payload, &pl1)
	if pl1["autoConfirm"] != false {
		t.Fatalf("expected autoConfirm=false when policy disabled (query override blocked), got %+v", pl1)
	}

	// 2. Dynamic JSON proj_session_start with autoConfirm=true MUST still produce autoConfirm=false
	_ = v1.WriteJSON(map[string]any{
		"type": tunnel.MsgProjSessionStart,
		"payload": map[string]any{
			"maxWidth":    1080,
			"maxFps":      30,
			"bitrate":     4000000,
			"autoConfirm": true,
		},
	})
	msg2 := waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStart, 3*time.Second)
	var pl2 map[string]any
	_ = json.Unmarshal(msg2.Payload, &pl2)
	if pl2["autoConfirm"] != false {
		t.Fatalf("expected autoConfirm=false on dynamic JSON proj_session_start, got %+v", pl2)
	}
	_ = v1.Close()
	waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStop, 3*time.Second)

	// 3. Live policy change while WS already connected: starts with policy=true in WebP mode,
	//    admin flips policy to false, then viewer switches to H.264 sending autoConfirm=true -> MUST send false!
	st.DB.Model(&model.AgentRemoteConfig{}).Where("cfg_key = ?", "projection.autoConfirm").Update("value", "true")
	v2, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=webp", nil)
	if err != nil {
		t.Fatalf("dial v2: %v", err)
	}
	defer v2.Close()
	waitAgentControlType(t, agentMsgs, tunnel.MsgAccSessionStart, 3*time.Second)

	st.DB.Model(&model.AgentRemoteConfig{}).Where("cfg_key = ?", "projection.autoConfirm").Update("value", "false")
	_ = v2.WriteJSON(map[string]any{
		"type": tunnel.MsgProjSessionStart,
		"payload": map[string]any{
			"maxWidth":    720,
			"maxFps":      30,
			"bitrate":     2000000,
			"autoConfirm": true,
		},
	})
	msg3 := waitAgentControlType(t, agentMsgs, tunnel.MsgProjSessionStart, 3*time.Second)
	var pl3 map[string]any
	_ = json.Unmarshal(msg3.Payload, &pl3)
	if pl3["autoConfirm"] != false {
		t.Fatalf("expected live re-read of projection.autoConfirm=false on dynamic switch, got %+v", pl3)
	}
}
