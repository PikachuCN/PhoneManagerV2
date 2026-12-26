package socks5_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/xtaci/smux"
)

// startEchoTCPServer launches a local TCP server that prefixes every message with "ECHO:".
func startEchoTCPServer(t *testing.T) (host string, port uint16, closer func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo tcp: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, rerr := conn.Read(buf)
					if n > 0 {
						_, _ = conn.Write(append([]byte("ECHO:"), buf[:n]...))
					}
					if rerr != nil {
						return
					}
				}
			}(c)
		}
	}()
	tcpAddr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", uint16(tcpAddr.Port), func() { _ = ln.Close() }
}

// startMockAndroidAgent connects to the WS tunnel endpoint as an Android Smux v2 Client
// implementing the exact byte protocol (0x03 Control RPC, 0x01 PROXY_TCP, 0x02 LOCAL_ADB).
func startMockAndroidAgent(t *testing.T, wsURL string, adbTargetPort uint16) (lastPolicy *atomic.Int32, hbAcked chan bool, cleanup func()) {
	t.Helper()
	lastPolicy = &atomic.Int32{}
	lastPolicy.Store(-1)
	hbAcked = make(chan bool, 1)

	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("mock agent dial ws: %v", err)
	}
	netConn := tunnel.NewWSNetConn(wsConn)
	clientSess, err := smux.Client(netConn, tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("mock agent smux client: %v", err)
	}

	// 1. Open persistent 0x03 CONTROL_RPC odd stream and send a heartbeat
	ctrlStream, err := clientSess.OpenStream()
	if err != nil {
		t.Fatalf("mock agent open control stream: %v", err)
	}
	if _, err := ctrlStream.Write([]byte{tunnel.StreamControlRPC}); err != nil {
		t.Fatalf("mock agent write 0x03: %v", err)
	}
	hbPayload, _ := json.Marshal(map[string]any{
		"heartbeatSeq":  1,
		"batteryLevel":  88,
		"cellularReady": true,
	})
	if err := tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgHeartbeat,
		ID:      "hb-1",
		Ts:      time.Now().UnixMilli(),
		Payload: hbPayload,
	}); err != nil {
		t.Fatalf("mock agent write heartbeat: %v", err)
	}

	go func() {
		for {
			msg, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			if msg.Type == tunnel.MsgHeartbeatAck {
				select {
				case hbAcked <- true:
				default:
				}
			}
		}
	}()

	// 2. Accept server-initiated even streams (0x01 PROXY_TCP, 0x02 LOCAL_ADB)
	go func() {
		for {
			st, err := clientSess.AcceptStream()
			if err != nil {
				return
			}
			go func(stream *smux.Stream) {
				defer stream.Close()
				var kind [1]byte
				if _, err := io.ReadFull(stream, kind[:]); err != nil {
					return
				}
				switch kind[0] {
				case tunnel.StreamProxyTCP:
					var meta [2]byte
					if _, err := io.ReadFull(stream, meta[:]); err != nil {
						return
					}
					lastPolicy.Store(int32(meta[0]))
					hostLen := int(meta[1])
					hostBuf := make([]byte, hostLen)
					if _, err := io.ReadFull(stream, hostBuf); err != nil {
						return
					}
					var portBuf [2]byte
					if _, err := io.ReadFull(stream, portBuf[:]); err != nil {
						return
					}
					port := binary.BigEndian.Uint16(portBuf[:])
					targetConn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", string(hostBuf), port), 5*time.Second)
					if err != nil {
						_, _ = stream.Write([]byte{tunnel.ReplyErrConnect})
						return
					}
					defer targetConn.Close()
					_, _ = stream.Write([]byte{tunnel.ReplyOK})
					done := make(chan struct{}, 2)
					go func() { _, _ = io.Copy(targetConn, stream); done <- struct{}{} }()
					go func() { _, _ = io.Copy(stream, targetConn); done <- struct{}{} }()
					<-done

				case tunnel.StreamLocalADB:
					var portBuf [2]byte
					if _, err := io.ReadFull(stream, portBuf[:]); err != nil {
						return
					}
					// Route local ADB port to test echo target
					targetPort := adbTargetPort
					if targetPort == 0 {
						targetPort = binary.BigEndian.Uint16(portBuf[:])
					}
					targetConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", targetPort), 5*time.Second)
					if err != nil {
						_, _ = stream.Write([]byte{tunnel.ReplyErrConnect})
						return
					}
					defer targetConn.Close()
					_, _ = stream.Write([]byte{tunnel.ReplyOK})
					done := make(chan struct{}, 2)
					go func() { _, _ = io.Copy(targetConn, stream); done <- struct{}{} }()
					go func() { _, _ = io.Copy(stream, targetConn); done <- struct{}{} }()
					<-done
				}
			}(st)
		}
	}()

	return lastPolicy, hbAcked, func() {
		_ = clientSess.Close()
		_ = wsConn.Close()
	}
}

func dialSocks5AndEcho(t *testing.T, socksAddr, username, password, targetHost string, targetPort uint16, msg string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", socksAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial socks5 %s: %v", socksAddr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if username != "" {
		// Greeting: VER=5, NMETHODS=1, METHOD=USERPASS(2)
		_, _ = conn.Write([]byte{0x05, 0x01, 0x02})
		var rep [2]byte
		if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[1] != 0x02 {
			t.Fatalf("socks5 method neg failed: %v %x", err, rep)
		}
		// RFC 1929 auth
		authBuf := []byte{0x01, byte(len(username))}
		authBuf = append(authBuf, []byte(username)...)
		authBuf = append(authBuf, byte(len(password)))
		authBuf = append(authBuf, []byte(password)...)
		_, _ = conn.Write(authBuf)
		if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[1] != 0x00 {
			t.Fatalf("socks5 userpass auth failed: %v %x", err, rep)
		}
	} else {
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00})
		var rep [2]byte
		if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[1] != 0x00 {
			t.Fatalf("socks5 no-auth failed: %v %x", err, rep)
		}
	}

	// CONNECT using ATYP=DOMAIN(0x03)
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(targetHost))}
	req = append(req, []byte(targetHost)...)
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], targetPort)
	req = append(req, p[:]...)
	_, _ = conn.Write(req)

	var connRep [10]byte
	if _, err := io.ReadFull(conn, connRep[:]); err != nil || connRep[1] != 0x00 {
		t.Fatalf("socks5 connect failed: %v rep=%x", err, connRep)
	}

	if _, err := conn.Write([]byte(msg)); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	want := "ECHO:" + msg
	out := make([]byte, len(want))
	if _, err := io.ReadFull(conn, out); err != nil {
		t.Fatalf("read echo payload: %v", err)
	}
	return string(out)
}

func TestSmuxV2TunnelAndDualModeSocks5EndToEnd(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "socks5_e2e.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	grp := model.DeviceGroup{Code: "live", Name: "直播组"}
	st.DB.Create(&grp)

	dev := model.Device{
		DeviceUUID:    "android-sim-001",
		Name:          "测试机1号",
		AssetCode:     "SJ-2026-0001",
		GroupID:       grp.ID,
		Status:        1,
		CellularReady: true,
	}
	st.DB.Create(&dev)

	acc := model.ProxyAccount{
		Username:      "crawler",
		Password:      "secret123",
		Enabled:       true,
		NetworkPolicy: "cellular_strict",
		GroupIDs:      fmt.Sprintf("[%d]", grp.ID),
	}
	st.DB.Create(&acc)

	// Start local TCP echo server simulating target internet site + local adbd
	echoHost, echoPort, closeEcho := startEchoTCPServer(t)
	defer closeEcho()

	// Start Tunnel Hub & WS endpoint
	hub := tunnel.NewHub()
	defer hub.CloseAll()
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return map[string]any{"serverTime": time.Now().UnixMilli()}, nil
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	lastPolicy, hbAcked, closeAgent := startMockAndroidAgent(t, wsURL, echoPort)
	defer closeAgent()

	// Wait for Control RPC heartbeat_ack to confirm tunnel & 0x03 stream are fully established
	select {
	case <-hbAcked:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for Smux v2 0x03 Control RPC heartbeat_ack")
	}

	if !hub.IsOnline(dev.DeviceUUID) {
		t.Fatalf("expected device tunnel to be online")
	}

	// Start Dual-Mode SOCKS5 Engine (Unified port + Dedicated port pool)
	s5Cfg := config.Socks5Config{
		Enabled:          true,
		UnifiedAddr:      "127.0.0.1:0",
		PublicHost:       "127.0.0.1",
		PortPoolMin:      32000,
		PortPoolMax:      32100,
		StickyTTLSeconds: 600,
	}
	socksSrv := socks5.NewServer(st.DB, hub, s5Cfg)
	if err := socksSrv.Start(); err != nil {
		t.Fatalf("start unified socks5: %v", err)
	}
	defer socksSrv.Close()

	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, s5Cfg)
	defer portMgr.CloseAll()

	// 1. Unified Smart Routing: pin device via AssetCode (__dev-SJ-2026-0001)
	got := dialSocks5AndEcho(t, socksSrv.Addr(), "crawler__dev-SJ-2026-0001", "secret123", echoHost, echoPort, "hello-4g-pin")
	if got != "ECHO:hello-4g-pin" {
		t.Fatalf("unexpected unified pinned reply: %q", got)
	}
	if lastPolicy.Load() != int32(tunnel.NetPolicyCellularStrict) {
		t.Fatalf("expected NetPolicyCellularStrict (0), got %d", lastPolicy.Load())
	}

	// 2. Unified Smart Routing: group + sticky session (__grp-live__sid-shop01)
	gotSticky := dialSocks5AndEcho(t, socksSrv.Addr(), "crawler__grp-live__sid-shop01", "secret123", echoHost, echoPort, "hello-sticky")
	if gotSticky != "ECHO:hello-sticky" {
		t.Fatalf("unexpected sticky session reply: %q", gotSticky)
	}

	// 3. Dedicated Per-Device Port Pool: assign dynamic port, verify relay, then stop port
	assigned, err := portMgr.AssignPort(dev.ID, 0, true, "portuser", "portpass", "", "cellular_preferred", true)
	if err != nil {
		t.Fatalf("AssignPort failed: %v", err)
	}
	dedAddr := fmt.Sprintf("127.0.0.1:%d", assigned.Port)
	gotDed := dialSocks5AndEcho(t, dedAddr, "portuser", "portpass", echoHost, echoPort, "hello-dedicated")
	if gotDed != "ECHO:hello-dedicated" {
		t.Fatalf("unexpected dedicated port reply: %q", gotDed)
	}
	if lastPolicy.Load() != int32(tunnel.NetPolicyCellularPreferred) {
		t.Fatalf("expected NetPolicyCellularPreferred (1), got %d", lastPolicy.Load())
	}

	portMgr.StopPort(dev.ID)
	if listening, _ := portMgr.IsListening(dev.ID); listening {
		t.Fatalf("expected dedicated port stopped")
	}

	// 4. LOCAL_ADB (0x02) stream end-to-end relay check
	adbConn, err := hub.DialDeviceLocalADB(context.Background(), dev.DeviceUUID, 5555)
	if err != nil {
		t.Fatalf("DialDeviceLocalADB failed: %v", err)
	}
	defer adbConn.Close()
	_, _ = adbConn.Write([]byte("CNXN-ADB"))
	adbReply := make([]byte, len("ECHO:CNXN-ADB"))
	if _, err := io.ReadFull(adbConn, adbReply); err != nil {
		t.Fatalf("read adb echo failed: %v", err)
	}
	if !bytes.Equal(adbReply, []byte("ECHO:CNXN-ADB")) {
		t.Fatalf("unexpected adb echo: %q", string(adbReply))
	}

	// Allow async connection handlers to complete DB traffic writes cleanly before deferred st.Close()
	time.Sleep(150 * time.Millisecond)
}
