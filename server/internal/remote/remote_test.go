package remote_test

import (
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

func TestAccessibilityHubSessionLifecycleAndFrameRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "remote.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID:           "acc-dev-001",
		Name:                 "AccPhone",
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

	// Connect mock Agent Smux v2 client and open 0x03 control stream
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

	agentMsgs := make(chan *tunnel.ControlMessage, 8)
	go func() {
		for {
			m, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				if err != io.EOF {
					return
				}
				return
			}
			agentMsgs <- m
		}
	}()

	// Wait briefly for server AcceptStream to register 0x03 ctrlStream
	time.Sleep(100 * time.Millisecond)

	// Connect browser viewer -> must trigger acc_session_start to Agent!
	viewerWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?fps=4&quality=70", nil)
	if err != nil {
		t.Fatalf("viewer dial acc ws: %v", err)
	}

	select {
	case m := <-agentMsgs:
		if m.Type != tunnel.MsgAccSessionStart {
			t.Fatalf("expected acc_session_start, got %q", m.Type)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for acc_session_start")
	}

	// Browser sends tap command -> Agent receives acc_cmd
	_ = viewerWS.WriteJSON(map[string]any{"action": "tap", "x": 320, "y": 640})
	select {
	case m := <-agentMsgs:
		if m.Type != tunnel.MsgAccCmd {
			t.Fatalf("expected acc_cmd, got %q", m.Type)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for acc_cmd")
	}

	// Agent pushes acc_frame -> Browser receives it
	framePayload, _ := json.Marshal(map[string]any{"format": "webp", "width": 720, "height": 1280, "data": "UklGRg=="})
	_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgAccFrame,
		Ts:      time.Now().UnixMilli(),
		Payload: framePayload,
	})

	// Read messages from viewer until acc_frame arrives (first message is initial acc_state)
	gotFrame := false
	_ = viewerWS.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 3; i++ {
		var msg map[string]any
		if err := viewerWS.ReadJSON(&msg); err != nil {
			t.Fatalf("viewer read json: %v", err)
		}
		if msg["type"] == tunnel.MsgAccFrame {
			gotFrame = true
			break
		}
	}
	if !gotFrame {
		t.Fatalf("viewer did not receive acc_frame from agent")
	}

	// Last viewer disconnects -> Agent MUST receive acc_session_stop (so idle eventTypes resets to 0!)
	_ = viewerWS.Close()
	select {
	case m := <-agentMsgs:
		if m.Type != tunnel.MsgAccSessionStop {
			t.Fatalf("expected acc_session_stop on last viewer disconnect, got %q", m.Type)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for acc_session_stop")
	}
}

func TestAccessibilityHubImeStateAndClipboardInputRelayToAllViewers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "remote_ime_clip.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID:           "acc-ime-dev-001",
		Name:                 "ImePhone",
		Status:               1,
		AccessibilityEnabled: true,
		ImeEnabled:           true,
		ImeActive:            true,
		ImeAutoSwitch:        true,
		AdbdPort:             5555,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	hub.OnAccMessage = func(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
		accHub.HandleAgentMessage(sess, msg)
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

	// Drain agent control messages so writes never block
	go func() {
		for {
			if _, err := tunnel.ReadControlFrame(ctrlStream); err != nil {
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)

	// Connect both a WebP viewer and an H.264 viewer simultaneously
	vWebP, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=webp", nil)
	if err != nil {
		t.Fatalf("dial webp viewer: %v", err)
	}
	defer vWebP.Close()

	vH264, _, err := websocket.DefaultDialer.Dial(wsBase+"/acc/ws?mode=h264", nil)
	if err != nil {
		t.Fatalf("dial h264 viewer: %v", err)
	}
	defer vH264.Close()

	// Both viewers MUST receive initial acc_state containing imeEnabled, imeActive, imeAutoSwitch
	for name, ws := range map[string]*websocket.Conn{"webp": vWebP, "h264": vH264} {
		initState := readNextTextMessageOfType(t, ws, tunnel.MsgAccState, 3*time.Second)
		payload, ok := initState["payload"].(map[string]any)
		if !ok {
			t.Fatalf("[%s] missing acc_state payload: %+v", name, initState)
		}
		if payload["imeEnabled"] != true || payload["imeActive"] != true || payload["imeAutoSwitch"] != true {
			t.Fatalf("[%s] expected ime booleans true in initial acc_state, got %+v", name, payload)
		}
	}

	// Agent sends acc_clipboard and acc_input_result -> BOTH WebP and H.264 viewers MUST receive them!
	nowMs := time.Now().UnixMilli()
	clipPayload, _ := json.Marshal(map[string]any{
		"direction": "from_phone",
		"ok":        true,
		"text":      "实时手机剪贴板内容-8899",
		"source":    "ime",
		"ts":        nowMs,
	})
	if err := tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgAccClipboard,
		Ts:      nowMs,
		Payload: clipPayload,
	}); err != nil {
		t.Fatalf("write acc_clipboard frame: %v", err)
	}

	inputResPayload, _ := json.Marshal(map[string]any{
		"ok":       true,
		"channel":  "ime_humanized",
		"autoSent": false,
		"message":  "ok",
		"ts":       nowMs,
	})
	if err := tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgAccInputResult,
		Ts:      nowMs,
		Payload: inputResPayload,
	}); err != nil {
		t.Fatalf("write acc_input_result frame: %v", err)
	}

	for name, ws := range map[string]*websocket.Conn{"webp": vWebP, "h264": vH264} {
		clipMsg := readNextTextMessageOfType(t, ws, tunnel.MsgAccClipboard, 3*time.Second)
		cp := clipMsg["payload"].(map[string]any)
		if cp["direction"] != "from_phone" || cp["ok"] != true || cp["text"] != "实时手机剪贴板内容-8899" || cp["source"] != "ime" || int64(cp["ts"].(float64)) != nowMs {
			t.Fatalf("[%s] unexpected acc_clipboard payload: %+v", name, cp)
		}

		resMsg := readNextTextMessageOfType(t, ws, tunnel.MsgAccInputResult, 3*time.Second)
		rp := resMsg["payload"].(map[string]any)
		if rp["ok"] != true || rp["channel"] != "ime_humanized" || rp["autoSent"] != false || int64(rp["ts"].(float64)) != nowMs {
			t.Fatalf("[%s] unexpected acc_input_result payload: %+v", name, rp)
		}
	}
}
