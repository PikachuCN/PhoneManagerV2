package socks5_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"github.com/xtaci/smux"
)

// pickFreePortPoolRange selects a contiguous non-ephemeral TCP port pool [poolMin, poolMin+width]
// safely below Linux (32768-60999) and Windows/macOS (49152-65535) ephemeral port ranges.
// It verifies [base, base+checkFirstN] can all be bound via net.Listen("tcp", ":<port>") and
// immediately releases them, advancing by step on any conflict until an all-free block is found.
func pickFreePortPoolRange(t *testing.T, startCandidate, width, checkFirstN int) (int, int) {
	t.Helper()
	const (
		minSafePort = 20000
		maxSafePort = 31999 // strictly below Linux ephemeral range (32768-60999)
	)
	if width <= 0 {
		width = 100
	}
	if checkFirstN <= 0 {
		checkFirstN = 6
	}
	if checkFirstN > width {
		checkFirstN = width
	}
	if startCandidate < minSafePort || startCandidate+width > maxSafePort {
		startCandidate = 22100
	}

	step := width + 1
	if step < 100 {
		step = 100
	}

	tryRange := func(base int) bool {
		listeners := make([]net.Listener, 0, checkFirstN+1)
		defer func() {
			for _, ln := range listeners {
				_ = ln.Close()
			}
		}()
		for p := base; p <= base+checkFirstN; p++ {
			ln, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
			if err != nil {
				return false
			}
			listeners = append(listeners, ln)
		}
		return true
	}

	for base := startCandidate; base+width <= maxSafePort; base += step {
		if tryRange(base) {
			return base, base + width
		}
	}
	for base := minSafePort; base+width < startCandidate; base += step {
		if tryRange(base) {
			return base, base + width
		}
	}

	t.Fatalf("failed to find free non-ephemeral port pool range (start=%d width=%d checkFirstN=%d)",
		startCandidate, width, checkFirstN)
	return 0, 0
}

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
	poolMin, poolMax := pickFreePortPoolRange(t, 22100, 100, 6)
	s5Cfg := config.Socks5Config{
		Enabled:          true,
		UnifiedAddr:      "127.0.0.1:0",
		PublicHost:       "127.0.0.1",
		PortPoolMin:      poolMin,
		PortPoolMax:      poolMax,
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

// startConfigurableMockAgent launches a Smux v2 Android Agent client whose cellular reply byte
// and virtual DNS host mapping (domain -> local test server addr) can be controlled dynamically.
func startConfigurableMockAgent(
	t *testing.T,
	wsURL string,
	forceReplyCode *atomic.Int32,
	domainMap map[string]string,
	observedHosts chan string,
) (hbAcked chan bool, cleanup func()) {
	t.Helper()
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

	ctrlStream, err := clientSess.OpenStream()
	if err != nil {
		t.Fatalf("mock agent open control stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})
	hbPayload, _ := json.Marshal(map[string]any{
		"heartbeatSeq":  1,
		"batteryLevel":  95,
		"cellularReady": true,
	})
	_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgHeartbeat,
		ID:      "hb-cfg-1",
		Ts:      time.Now().UnixMilli(),
		Payload: hbPayload,
	})

	go func() {
		for {
			msg, rErr := tunnel.ReadControlFrame(ctrlStream)
			if rErr != nil {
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

	go func() {
		for {
			st, aErr := clientSess.AcceptStream()
			if aErr != nil {
				return
			}
			go func(stream *smux.Stream) {
				defer stream.Close()
				var kind [1]byte
				if _, rErr := io.ReadFull(stream, kind[:]); rErr != nil || kind[0] != tunnel.StreamProxyTCP {
					return
				}
				var meta [2]byte
				if _, rErr := io.ReadFull(stream, meta[:]); rErr != nil {
					return
				}
				hostBuf := make([]byte, int(meta[1]))
				if _, rErr := io.ReadFull(stream, hostBuf); rErr != nil {
					return
				}
				var portBuf [2]byte
				if _, rErr := io.ReadFull(stream, portBuf[:]); rErr != nil {
					return
				}
				reqHost := string(hostBuf)
				reqPort := binary.BigEndian.Uint16(portBuf[:])
				if observedHosts != nil {
					select {
					case observedHosts <- reqHost:
					default:
					}
				}

				if forceReplyCode != nil {
					if code := forceReplyCode.Load(); code > 0 {
						_, _ = stream.Write([]byte{byte(code)})
						return
					}
				}

				dialAddr := net.JoinHostPort(reqHost, strconv.Itoa(int(reqPort)))
				if mapped, ok := domainMap[reqHost]; ok {
					dialAddr = mapped
				}
				targetConn, dErr := net.DialTimeout("tcp", dialAddr, 5*time.Second)
				if dErr != nil {
					_, _ = stream.Write([]byte{tunnel.ReplyErrConnect})
					return
				}
				defer targetConn.Close()
				_, _ = stream.Write([]byte{tunnel.ReplyOK})

				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(targetConn, stream); done <- struct{}{} }()
				go func() { _, _ = io.Copy(stream, targetConn); done <- struct{}{} }()
				<-done
			}(st)
		}
	}()

	return hbAcked, func() {
		_ = clientSess.Close()
		_ = wsConn.Close()
	}
}

func TestDedicatedPolicyIPMatchingAndSSRFGuard(t *testing.T) {
	trustedCases := []string{
		"127.0.0.1",
		"127.0.1.5",
		"::1",
		"[::1]",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.50",
		"::ffff:192.168.1.50",
		"[::ffff:10.20.30.40]",
		"::ffff:127.0.0.1",
		"fc00::1",
		"fd12:3456:789a::1",
		"fe80::1%eth0",
	}
	for _, ip := range trustedCases {
		if !socks5.IsTrustedLANOrLoopback(ip) {
			t.Fatalf("expected %q to be recognized as trusted LAN/loopback", ip)
		}
	}

	untrustedCases := []string{
		"",
		"invalid-ip",
		"8.8.8.8",
		"203.0.113.25",
		"172.32.0.1",
		"100.64.0.1",           // CGNAT must NEVER be treated as trusted LAN!
		"100.127.255.254",      // CGNAT upper bound
		"::ffff:100.64.10.20",  // IPv4-mapped CGNAT
		"::ffff:203.0.113.100", // IPv4-mapped public IP
		"2409:8900:1234::1",
	}
	for _, ip := range untrustedCases {
		if socks5.IsTrustedLANOrLoopback(ip) {
			t.Fatalf("expected %q to NOT be trusted LAN/loopback", ip)
		}
	}

	// Verify IPv4-mapped IPv6 compatibility in MatchIPWhitelist
	if !socks5.MatchIPWhitelist("::ffff:192.168.88.15", "192.168.88.0/24", false) {
		t.Fatalf("expected ::ffff:192.168.88.15 to match 192.168.88.0/24")
	}
	if !socks5.MatchIPWhitelist("::ffff:203.0.113.9", "203.0.113.9", false) {
		t.Fatalf("expected ::ffff:203.0.113.9 to match 203.0.113.9")
	}
	if socks5.MatchIPWhitelist("::ffff:203.0.113.10", "203.0.113.9", false) {
		t.Fatalf("expected ::ffff:203.0.113.10 not to match 203.0.113.9")
	}

	// Verify SSRF protection on ValidateTargetURL
	blockedURLs := []string{
		"ftp://example.com/file",
		"file:///etc/passwd",
		"http://localhost:5000/api/v1/system/version",
		"http://127.0.0.1:5000/",
		"http://[::1]:5000/",
		"http://192.168.1.1/admin",
		"http://10.0.0.5/internal",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.0.1/",
		"https://printer.local/status",
	}
	for _, u := range blockedURLs {
		if _, err := socks5.ValidateTargetURL(u); err == nil {
			t.Fatalf("expected SSRF guard to block %q, but it succeeded", u)
		}
	}
	allowedURLs := []string{
		"https://www.baidu.com",
		"http://biz.cellular.test/health?check=1",
	}
	for _, u := range allowedURLs {
		if _, err := socks5.ValidateTargetURL(u); err != nil {
			t.Fatalf("expected ValidateTargetURL(%q) to succeed, got: %v", u, err)
		}
	}
}

func TestAutoPortLifecycleMixedPortAndLANNoAuthSecurity(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "mixed_port_e2e.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	dev1 := model.Device{
		DeviceUUID:    "phone-uuid-initial",
		Name:          "4G主力机1号",
		AssetCode:     "PM-001",
		GroupID:       1,
		Status:        1,
		CellularReady: true,
	}
	dev2 := model.Device{
		DeviceUUID:    "phone-uuid-002",
		Name:          "4G主力机2号",
		AssetCode:     "PM-002",
		GroupID:       1,
		Status:        1,
		CellularReady: true,
	}
	st.DB.Create(&dev1)
	st.DB.Create(&dev2)

	acc := model.ProxyAccount{
		Username:      "smartuser",
		Password:      "smartpass",
		Enabled:       true,
		NetworkPolicy: "cellular_strict",
	}
	st.DB.Create(&acc)

	// Start echo TCP server + HTTP origin inspection server (simulating internet targets reachable via phone 4G)
	_, echoPort, closeEcho := startEchoTCPServer(t)
	defer closeEcho()

	httpOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"path":           r.URL.RequestURI(),
			"proxyAuthHdr":   r.Header.Get("Proxy-Authorization"),
			"proxyConnHdr":   r.Header.Get("Proxy-Connection"),
			"connectionHdr":  r.Header.Get("Connection"),
			"receivedHost":   r.Host,
			"customTestHdr":  r.Header.Get("X-Business-Trace"),
		})
	}))
	defer httpOrigin.Close()
	originAddr := strings.TrimPrefix(httpOrigin.URL, "http://")

	// Domain map exists ONLY inside mock Android Agent -> proves Go server performs ZERO local DNS resolution!
	domainMap := map[string]string{
		"echo.cellular.test": fmt.Sprintf("127.0.0.1:%d", echoPort),
		"web.cellular.test":  originAddr,
	}
	observedHosts := make(chan string, 32)

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return map[string]any{"serverTime": time.Now().UnixMilli()}, nil
	}

	var activeWSDeviceUUID atomic.Value
	activeWSDeviceUUID.Store(dev1.DeviceUUID)

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev1.ID, activeWSDeviceUUID.Load().(string))
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	hbAcked, closeAgent1 := startConfigurableMockAgent(t, wsURL, nil, domainMap, observedHosts)
	select {
	case <-hbAcked:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for mock agent 1 heartbeat_ack")
	}

	poolMin, poolMax := pickFreePortPoolRange(t, 22400, 100, 6)
	s5Cfg := config.Socks5Config{
		Enabled:          true,
		UnifiedAddr:      "127.0.0.1:0",
		PublicHost:       "127.0.0.1",
		PortPoolMin:      poolMin,
		PortPoolMax:      poolMax,
		StickyTTLSeconds: 600,
	}
	socksSrv := socks5.NewServer(st.DB, hub, s5Cfg)
	if err := socksSrv.Start(); err != nil {
		t.Fatalf("start unified server: %v", err)
	}
	defer socksSrv.Close()

	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, s5Cfg)
	defer portMgr.CloseAll()

	// 1. SyncAllFromDB auto-assigns deterministic ports (PortPoolMin + DeviceID)
	if err := portMgr.SyncAllFromDB(); err != nil {
		t.Fatalf("SyncAllFromDB failed: %v", err)
	}
	policy := portMgr.GetPolicy()
	if policy.AuthMode != socks5.AuthModeLANNoAuth || policy.UnifiedUsername != "pmproxy" || len(policy.UnifiedPassword) != 8 {
		t.Fatalf("unexpected auto-initialized default policy: %+v", policy)
	}

	var p1, p2 model.DeviceProxyPort
	if err := st.DB.Where("device_id = ?", dev1.ID).First(&p1).Error; err != nil {
		t.Fatalf("expected auto-assigned port for dev1: %v", err)
	}
	if err := st.DB.Where("device_id = ?", dev2.ID).First(&p2).Error; err != nil {
		t.Fatalf("expected auto-assigned port for dev2: %v", err)
	}
	if p1.Port != poolMin+int(dev1.ID) || p2.Port != poolMin+int(dev2.ID) {
		t.Fatalf("expected deterministic ports %d and %d, got %d and %d",
			poolMin+int(dev1.ID), poolMin+int(dev2.ID), p1.Port, p2.Port)
	}

	// Simulate reconnect & factory-reset UUID merge on dev1 -> port MUST remain unchanged and dynamic DeviceID lookup MUST work!
	closeAgent1()
	newUUID := "phone-uuid-after-reset"
	st.DB.Model(&model.Device{}).Where("id = ?", dev1.ID).Update("device_uuid", newUUID)
	activeWSDeviceUUID.Store(newUUID)
	hbAcked2, closeAgent2 := startConfigurableMockAgent(t, wsURL, nil, domainMap, observedHosts)
	defer closeAgent2()
	select {
	case <-hbAcked2:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for merged agent heartbeat_ack")
	}
	portMgr.EnsureDevicePortIfAuto(dev1.ID)

	var p1After model.DeviceProxyPort
	st.DB.Where("device_id = ?", dev1.ID).First(&p1After)
	if p1After.Port != p1.Port {
		t.Fatalf("expected port %d unchanged across reconnect/UUID change, got %d", p1.Port, p1After.Port)
	}

	dedAddr := fmt.Sprintf("127.0.0.1:%d", p1.Port)

	// 2. Mixed-Port Protocol 1: SOCKS5 passwordless on LAN/loopback (ATYP=Domain -> remote cellular DNS)
	gotSocksNoAuth := dialSocks5AndEcho(t, dedAddr, "", "", "echo.cellular.test", echoPort, "lan-zero-cfg")
	if gotSocksNoAuth != "ECHO:lan-zero-cfg" {
		t.Fatalf("expected SOCKS5 passwordless echo, got %q", gotSocksNoAuth)
	}

	// SOCKS5 WITH unified credentials on LAN/loopback must ALSO succeed
	gotSocksWithAuth := dialSocks5AndEcho(t, dedAddr, policy.UnifiedUsername, policy.UnifiedPassword, "echo.cellular.test", echoPort, "lan-with-creds")
	if gotSocksWithAuth != "ECHO:lan-with-creds" {
		t.Fatalf("expected SOCKS5 with unified auth echo, got %q", gotSocksWithAuth)
	}

	// 3. Mixed-Port Protocol 2: HTTP CONNECT tunnel on the EXACT SAME dedicated port (p1.Port)
	httpConnectEcho := func(proxyAddr, user, pass, payload string) (int, string) {
		c, dErr := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
		if dErr != nil {
			t.Fatalf("dial http proxy %s: %v", proxyAddr, dErr)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))

		authHdr := ""
		if user != "" {
			tok := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
			authHdr = "Proxy-Authorization: Basic " + tok + "\r\n"
		}
		reqStr := fmt.Sprintf("CONNECT echo.cellular.test:%d HTTP/1.1\r\nHost: echo.cellular.test:%d\r\n%s\r\n", echoPort, echoPort, authHdr)
		_, _ = io.WriteString(c, reqStr)

		br := bufio.NewReader(c)
		resp, rErr := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if rErr != nil {
			t.Fatalf("read CONNECT response: %v", rErr)
		}
		if resp.StatusCode != http.StatusOK {
			return resp.StatusCode, ""
		}
		_, _ = io.WriteString(c, payload)
		want := "ECHO:" + payload
		buf := make([]byte, len(want))
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatalf("read CONNECT tunnel echo: %v", err)
		}
		return resp.StatusCode, string(buf)
	}

	code, connectOut := httpConnectEcho(dedAddr, "", "", "http-connect-lan")
	if code != 200 || connectOut != "ECHO:http-connect-lan" {
		t.Fatalf("HTTP CONNECT passwordless failed: code=%d out=%q", code, connectOut)
	}
	// Also test HTTP CONNECT on :1080 Unified Smart-Routing port!
	uCode, uConnectOut := httpConnectEcho(socksSrv.Addr(), "smartuser__dev-PM-001", "smartpass", "unified-http-connect")
	if uCode != 200 || uConnectOut != "ECHO:unified-http-connect" {
		t.Fatalf("Unified :1080 HTTP CONNECT failed: code=%d out=%q", uCode, uConnectOut)
	}

	// 4. Mixed-Port Protocol 3: Plain HTTP Proxy (GET http://web.cellular.test/...) & zero credential leak check
	doPlainHTTPViaProxy := func(proxyAddr, user, pass string) (int, map[string]any) {
		c, dErr := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
		if dErr != nil {
			t.Fatalf("dial plain http proxy: %v", dErr)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))

		authHdr := ""
		if user != "" {
			tok := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
			authHdr = "Proxy-Authorization: Basic " + tok + "\r\n"
		}
		rawReq := "GET http://web.cellular.test/check?from=mixed HTTP/1.1\r\n" +
			"Host: web.cellular.test\r\n" +
			"Proxy-Connection: keep-alive\r\n" +
			"X-Business-Trace: trace-99\r\n" +
			authHdr + "\r\n"
		_, _ = io.WriteString(c, rawReq)

		resp, rErr := http.ReadResponse(bufio.NewReader(c), nil)
		if rErr != nil {
			t.Fatalf("read plain http response: %v", rErr)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}

	pStatus, pBody := doPlainHTTPViaProxy(dedAddr, policy.UnifiedUsername, policy.UnifiedPassword)
	if pStatus != 200 {
		t.Fatalf("expected 200 from plain HTTP proxy, got %d", pStatus)
	}
	if pBody["proxyAuthHdr"] != "" || pBody["proxyConnHdr"] != "" {
		t.Fatalf("SECURITY LEAK: Proxy-Authorization or Proxy-Connection leaked to origin! %+v", pBody)
	}
	if pBody["connectionHdr"] != "close" || pBody["path"] != "/check?from=mixed" || pBody["customTestHdr"] != "trace-99" {
		t.Fatalf("unexpected forwarded HTTP request headers/path: %+v", pBody)
	}

	// Verify mock Android Agent received raw domain names (proving zero server-side DNS leak)
	foundDomain := false
	for len(observedHosts) > 0 {
		h := <-observedHosts
		if h == "echo.cellular.test" || h == "web.cellular.test" {
			foundDomain = true
		}
	}
	if !foundDomain {
		t.Fatalf("expected raw target domain to be delivered directly to Android Agent")
	}

	// 5. lan_no_auth Public IP & CGNAT enforcement test
	var simulatedClientIP atomic.Value
	simulatedClientIP.Store("203.0.113.77") // Public non-whitelisted IP
	portMgr.SetClientIPResolver(func(net.Addr) string {
		return simulatedClientIP.Load().(string)
	})

	// Public IP attempting SOCKS5 without auth MUST receive AuthNoAccept (0xFF)
	rawS5, err := net.DialTimeout("tcp", dedAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial socks5 public sim: %v", err)
	}
	_, _ = rawS5.Write([]byte{0x05, 0x01, 0x00})
	var s5Rep [2]byte
	if _, err := io.ReadFull(rawS5, s5Rep[:]); err != nil {
		t.Fatalf("read public no-auth reply: %v", err)
	}
	_ = rawS5.Close()
	if s5Rep[1] != socks5.AuthNoAccept {
		t.Fatalf("expected public passwordless SOCKS5 to be rejected with 0xFF, got 0x%02x", s5Rep[1])
	}

	// Public IP attempting HTTP CONNECT & plain HTTP without auth MUST receive 407
	if pubConnectCode, _ := httpConnectEcho(dedAddr, "", "", "should-fail"); pubConnectCode != http.StatusProxyAuthRequired {
		t.Fatalf("expected 407 for public passwordless HTTP CONNECT, got %d", pubConnectCode)
	}
	if pubHTTPCode, _ := doPlainHTTPViaProxy(dedAddr, "", ""); pubHTTPCode != http.StatusProxyAuthRequired {
		t.Fatalf("expected 407 for public passwordless plain HTTP, got %d", pubHTTPCode)
	}

	// CGNAT 100.64.1.1 attempting passwordless HTTP MUST ALSO receive 407
	simulatedClientIP.Store("100.64.1.1")
	if cgnatCode, _ := doPlainHTTPViaProxy(dedAddr, "", ""); cgnatCode != http.StatusProxyAuthRequired {
		t.Fatalf("expected 407 for CGNAT 100.64.1.1 passwordless HTTP, got %d", cgnatCode)
	}

	// Public IP WITH valid unified credentials MUST succeed on both SOCKS5 and HTTP!
	simulatedClientIP.Store("203.0.113.77")
	if got := dialSocks5AndEcho(t, dedAddr, policy.UnifiedUsername, policy.UnifiedPassword, "echo.cellular.test", echoPort, "pub-authed"); got != "ECHO:pub-authed" {
		t.Fatalf("expected public authenticated SOCKS5 to succeed, got %q", got)
	}
	if pubOKCode, _ := doPlainHTTPViaProxy(dedAddr, policy.UnifiedUsername, policy.UnifiedPassword); pubOKCode != 200 {
		t.Fatalf("expected public authenticated plain HTTP to return 200, got %d", pubOKCode)
	}

	// Hot-updating DefaultIPWhitelist to whitelist 203.0.113.0/24 MUST take effect immediately without restarting listener!
	policy.DefaultIPWhitelist = "203.0.113.0/24"
	if _, err := portMgr.SavePolicy(policy); err != nil {
		t.Fatalf("SavePolicy whitelist update failed: %v", err)
	}
	if wlCode, _ := doPlainHTTPViaProxy(dedAddr, "", ""); wlCode != 200 {
		t.Fatalf("expected whitelisted public IP passwordless HTTP to return 200 immediately, got %d", wlCode)
	}

	time.Sleep(120 * time.Millisecond)

	// Verify ProxyAccessLog accurately recorded protocols (socks5, https_connect, http) and auth_failed / ok statuses
	var logs []model.ProxyAccessLog
	st.DB.Where("device_id = ?", dev1.ID).Find(&logs)
	seenProto := map[string]bool{}
	seenAuthFailed := false
	for _, lg := range logs {
		seenProto[lg.Protocol] = true
		if lg.Status == "auth_failed" {
			seenAuthFailed = true
		}
	}
	if !seenProto["socks5"] || !seenProto["https_connect"] || !seenProto["http"] {
		t.Fatalf("expected ProxyAccessLog to record socks5, https_connect, and http protocols; got %+v", seenProto)
	}
	if !seenAuthFailed {
		t.Fatalf("expected ProxyAccessLog to record auth_failed events")
	}
}

func TestFourStepClosedLoopDiagnosticsAndProxyManagementAPIs(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "diag_api_e2e.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789abcdef"
	poolMin, poolMax := pickFreePortPoolRange(t, 22700, 99, 6)
	cfg.Socks5.Enabled = true
	cfg.Socks5.UnifiedAddr = "127.0.0.1:0"
	cfg.Socks5.PortPoolMin = poolMin
	cfg.Socks5.PortPoolMax = poolMax

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	grpA := model.DeviceGroup{Code: "grp-a", Name: "电商组A"}
	grpB := model.DeviceGroup{Code: "grp-b", Name: "风控组B"}
	st.DB.Create(&grpA)
	st.DB.Create(&grpB)

	devOnline := model.Device{
		DeviceUUID:    "diag-online-001",
		Name:          "在线测试机A1",
		AssetCode:     "EC-001",
		GroupID:       grpA.ID,
		Status:        1,
		Carrier:       "中国移动",
		NetworkType:   "5G",
		CellularReady: true,
	}
	devUnassigned := model.Device{
		DeviceUUID:    "diag-offline-002",
		Name:          "离线待配机A2",
		AssetCode:     "EC-002",
		GroupID:       grpA.ID,
		Status:        1,
		CellularReady: false,
	}
	devOtherGroup := model.Device{
		DeviceUUID: "diag-other-003",
		Name:       "其他组手机B1",
		AssetCode:  "RK-001",
		GroupID:    grpB.ID,
		Status:     1,
	}
	st.DB.Create(&devOnline)
	st.DB.Create(&devUnassigned)
	st.DB.Create(&devOtherGroup)

	// Mock public IP probe endpoint & business target site (reachable via mock Android Agent cellular DNS)
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/myip":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "117.136.40.88\n")
		case "/biz-ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"service":"shop-api"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer probeSrv.Close()
	probeAddr := strings.TrimPrefix(probeSrv.URL, "http://")

	domainMap := map[string]string{
		"probe.cellular.test": probeAddr,
		"biz.cellular.test":   probeAddr,
	}
	forceReplyCode := &atomic.Int32{}

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return map[string]any{"serverTime": time.Now().UnixMilli()}, nil
	}

	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	if err := socksSrv.Start(); err != nil {
		t.Fatalf("start unified server: %v", err)
	}
	defer socksSrv.Close()

	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	defer portMgr.CloseAll()
	portMgr.SetProbeEndpoints([]string{"http://probe.cellular.test/myip"})
	portMgr.SetServerPublicIP("223.5.5.5")

	if err := portMgr.SyncAllFromDB(); err != nil {
		t.Fatalf("SyncAllFromDB: %v", err)
	}
	// Release devUnassigned's port to verify left-join returns hasPort=false, port=0
	portMgr.StopPort(devUnassigned.ID)
	st.DB.Where("device_id = ?", devUnassigned.ID).Delete(&model.DeviceProxyPort{})

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, devOnline.ID, devOnline.DeviceUUID)
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	hbAcked, closeAgent := startConfigurableMockAgent(t, wsURL, forceReplyCode, domainMap, nil)
	defer closeAgent()
	select {
	case <-hbAcked:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for mock agent heartbeat_ack")
	}

	otaSvc := ota.NewService(st.DB, hub, filepath.Join(dir, "apks"))
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	passkeys, _ := auth.NewPasskeyService(st.DB, cfg.Auth)

	apiSrv := api.NewServer(api.Dependencies{
		Cfg:       cfg,
		BuildInfo: config.BuildInfo{Version: "2.2.0-test"},
		Store:     st,
		JWT:       auth.NewJWTManager(cfg.Auth.JWTSecret, 24),
		Passkeys:  passkeys,
		Hub:       hub,
		SocksSrv:  socksSrv,
		PortMgr:   portMgr,
		WebAdbGW:  remote.NewWebAdbGateway(st.DB, hub),
		AccHub:    remote.NewAccessibilityHub(st.DB, hub),
		OtaSvc:    otaSvc,
		McmsSvc:   mcms.NewSyncService(st.DB),
		CfgCache:  cfgCache,
		HbProc:    hbProc,
		AlertEval: worker.NewAlertEvaluator(st.DB, hub),
	})
	router := apiSrv.Router()

	callAPI := func(method, path string, body any, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var env map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return rec, env
	}

	// Login as superadmin
	_, loginEnv := callAPI(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	adminToken := loginEnv["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// Create a scoped operator restricted ONLY to grpA with device:list + proxy:view
	_, roleEnv := callAPI(http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "grp_a_op",
		"name":            "电商组操作员",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"device:list", "proxy:view"},
		"groupIds":        []uint{grpA.ID},
	}, adminHdr)
	opRoleID := uint(roleEnv["data"].(map[string]any)["id"].(float64))
	_, _ = callAPI(http.MethodPost, "/api/v1/users", map[string]any{
		"username": "op_a",
		"password": "password123",
		"roleIds":  []uint{opRoleID},
	}, adminHdr)
	_, opLoginEnv := callAPI(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "op_a",
		"password": "password123",
	}, nil)
	opHdr := map[string]string{"Authorization": "Bearer " + opLoginEnv["data"].(map[string]any)["token"].(string)}

	// 1. GET /api/v1/proxy/overview & GET /api/v1/proxy/policy
	rec, ovEnv := callAPI(http.MethodGet, "/api/v1/proxy/overview", nil, opHdr)
	if rec.Code != 200 {
		t.Fatalf("overview failed: %d %s", rec.Code, rec.Body.String())
	}
	ovData := ovEnv["data"].(map[string]any)
	if int(ovData["totalDevices"].(float64)) != 2 || ovData["serverPublicIp"] != "223.5.5.5" || ovData["policy"] == nil {
		t.Fatalf("unexpected scoped overview payload: %+v", ovData)
	}

	// 2. GET /api/v1/proxy/ports (left-joined active devices in scope, sorted online first then hasPort)
	rec, portsEnv := callAPI(http.MethodGet, "/api/v1/proxy/ports", nil, opHdr)
	if rec.Code != 200 {
		t.Fatalf("list ports failed: %d %s", rec.Code, rec.Body.String())
	}
	portItems := portsEnv["data"].([]any)
	if len(portItems) != 2 {
		t.Fatalf("expected op_a to see exactly 2 grpA devices, got %d", len(portItems))
	}
	firstItem := portItems[0].(map[string]any)
	secondItem := portItems[1].(map[string]any)
	if firstItem["hasPort"] != true || firstItem["isOnline"] != true || firstItem["effectiveAuthMode"] != "lan_no_auth" {
		t.Fatalf("unexpected first online port item: %+v", firstItem)
	}
	if secondItem["hasPort"] != false || int(secondItem["port"].(float64)) != 0 {
		t.Fatalf("expected second unassigned device to have hasPort=false, port=0; got %+v", secondItem)
	}

	// 3. Four-step closed-loop real-port test via SOCKS5 + custom targetUrl (callable with device:list / proxy:view!)
	rec, testEnv := callAPI(http.MethodPost, fmt.Sprintf("/api/v1/proxy/test/%d", devOnline.ID), map[string]any{
		"protocol":  "socks5",
		"targetUrl": "http://biz.cellular.test/biz-ok",
	}, opHdr)
	if rec.Code != 200 {
		t.Fatalf("proxy test socks5 failed: %d %s", rec.Code, rec.Body.String())
	}
	tData := testEnv["data"].(map[string]any)
	if tData["success"] != true || tData["exitIp"] != "117.136.40.88" || tData["ipIsolated"] != true || int(tData["targetStatus"].(float64)) != 200 {
		t.Fatalf("unexpected 4-step SOCKS5 diagnostic result: %+v", tData)
	}
	steps := tData["steps"].([]any)
	if len(steps) != 4 {
		t.Fatalf("expected 4 diagnostic steps, got %d", len(steps))
	}
	for idx, wantKey := range []string{"local_port", "tunnel", "cellular_exit", "target_url"} {
		stMap := steps[idx].(map[string]any)
		if stMap["key"] != wantKey || stMap["status"] != "ok" {
			t.Fatalf("step %d (%s) expected ok, got %+v", idx, wantKey, stMap)
		}
	}

	// 4. Four-step closed-loop real-port test via HTTP protocol on the same port
	rec, httpTestEnv := callAPI(http.MethodPost, fmt.Sprintf("/api/v1/proxy/test/%d", devOnline.ID), map[string]any{
		"protocol":  "http",
		"targetUrl": "http://biz.cellular.test/biz-ok",
	}, opHdr)
	if rec.Code != 200 || httpTestEnv["data"].(map[string]any)["success"] != true {
		t.Fatalf("proxy test http failed: %d %s", rec.Code, rec.Body.String())
	}

	// SSRF attempt on targetUrl MUST be rejected with 400 Bad Request
	rec, _ = callAPI(http.MethodPost, fmt.Sprintf("/api/v1/proxy/test/%d", devOnline.ID), map[string]any{
		"protocol":  "socks5",
		"targetUrl": "http://127.0.0.1:5000/api/v1/system/version",
	}, opHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on SSRF targetUrl, got %d", rec.Code)
	}

	// Cross-group test attempt by op_a on devOtherGroup MUST return 404
	rec, _ = callAPI(http.MethodPost, fmt.Sprintf("/api/v1/proxy/test/%d", devOtherGroup.ID), map[string]any{}, opHdr)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-group device test, got %d", rec.Code)
	}

	// 5. Simulate 0x02 ReplyErrNoCell (cellular data unavailable on phone) -> verify exact errorCode & step classification!
	forceReplyCode.Store(int32(tunnel.ReplyErrNoCell))
	rec, noCellEnv := callAPI(http.MethodPost, fmt.Sprintf("/api/v1/proxy/test/%d", devOnline.ID), map[string]any{
		"protocol": "socks5",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("expected 200 envelope with diagnostic payload on 0x02 failure, got %d", rec.Code)
	}
	ncData := noCellEnv["data"].(map[string]any)
	if ncData["success"] != false || ncData["errorCode"] != "no_cellular" {
		t.Fatalf("expected success=false & errorCode=no_cellular on 0x02, got %+v", ncData)
	}
	ncSteps := ncData["steps"].([]any)
	if ncSteps[0].(map[string]any)["status"] != "ok" ||
		ncSteps[1].(map[string]any)["status"] != "ok" ||
		ncSteps[2].(map[string]any)["status"] != "failed" ||
		ncSteps[3].(map[string]any)["status"] != "skipped" {
		t.Fatalf("unexpected step statuses on 0x02 no_cellular: %+v", ncSteps)
	}
	forceReplyCode.Store(0)

	// 6. Batch test API (POST /api/v1/proxy/test-batch) & Policy applyToExisting API
	rec, batchEnv := callAPI(http.MethodPost, "/api/v1/proxy/test-batch", map[string]any{
		"onlyOnline": true,
		"protocol":   "socks5",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("batch test failed: %d %s", rec.Code, rec.Body.String())
	}
	bData := batchEnv["data"].(map[string]any)
	if int(bData["total"].(float64)) != 1 || int(bData["succeeded"].(float64)) != 1 {
		t.Fatalf("expected 1 online device batch-tested & succeeded, got %+v", bData)
	}

	rec, polEnv := callAPI(http.MethodPut, "/api/v1/proxy/policy", map[string]any{
		"authMode":        "unified_auth",
		"unifiedUsername": "corp4g",
		"unifiedPassword": "CorpPass99",
		"applyToExisting": true,
	}, adminHdr)
	if rec.Code != 200 || int(polEnv["data"].(map[string]any)["updatedCount"].(float64)) < 3 {
		t.Fatalf("applyToExisting policy update failed: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Proxy Logs API (GET & DELETE /api/v1/proxy/logs) with row-level DataScope check
	st.DB.Create(&model.ProxyAccessLog{
		DeviceID:   devOtherGroup.ID,
		Port:       poolMin + int(devOtherGroup.ID),
		Protocol:   "socks5",
		ClientIP:   "10.0.0.9",
		TargetHost: "secret-group-b.example.com",
		TargetPort: 443,
		Status:     "ok",
		CreatedAt:  time.Now().UTC(),
	})

	rec, logsEnv := callAPI(http.MethodGet, "/api/v1/proxy/logs?page=1&pageSize=50&protocol="+url.QueryEscape("http"), nil, opHdr)
	if rec.Code != 200 {
		t.Fatalf("list proxy logs failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, rawLog := range logsEnv["data"].(map[string]any)["list"].([]any) {
		lg := rawLog.(map[string]any)
		if uint(lg["deviceId"].(float64)) == devOtherGroup.ID {
			t.Fatalf("RBAC DataScope violation: op_a saw group B proxy log! %+v", lg)
		}
		if lg["deviceName"] != devOnline.Name {
			t.Fatalf("expected enriched deviceName %q, got %+v", devOnline.Name, lg)
		}
	}

	// OpenAPI /api/open/v1/proxies verification (dedicatedAuthMode + protocols)
	_, akEnv := callAPI(http.MethodPost, "/api/v1/openapi-keys", map[string]any{
		"name":        "Proxy-OpenAPI",
		"permissions": []string{"openapi:proxy:list"},
	}, adminHdr)
	akData := akEnv["data"].(map[string]any)
	rec, openProxiesEnv := callAPI(http.MethodGet, "/api/open/v1/proxies", nil, map[string]string{
		"X-Access-Key": akData["accessKey"].(string),
		"X-Secret-Key": akData["secretKey"].(string),
	})
	if rec.Code != 200 {
		t.Fatalf("openapi proxies failed: %d %s", rec.Code, rec.Body.String())
	}
	openItems := openProxiesEnv["data"].([]any)
	if len(openItems) != 1 {
		t.Fatalf("expected 1 online proxy in openapi, got %d", len(openItems))
	}
	openFirst := openItems[0].(map[string]any)
	if openFirst["dedicatedAuthMode"] != "unified_auth" || len(openFirst["protocols"].([]any)) != 2 {
		t.Fatalf("expected dedicatedAuthMode=unified_auth & protocols=[socks5,http], got %+v", openFirst)
	}

	// Clear logs for devOnline
	rec, clearEnv := callAPI(http.MethodDelete, fmt.Sprintf("/api/v1/proxy/logs?deviceId=%d", devOnline.ID), nil, adminHdr)
	if rec.Code != 200 || clearEnv["data"].(map[string]any)["deleted"].(float64) < 1 {
		t.Fatalf("clear proxy logs failed: %d %s", rec.Code, rec.Body.String())
	}
}
