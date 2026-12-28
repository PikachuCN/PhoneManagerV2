package api_test

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

func TestWirelessAdbPairingHTTPAPIAndRBACDataScope(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "wireless_adb_api.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789abcdef"
	cfg.Socks5.Enabled = false

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	hub := tunnel.NewHub()
	t.Cleanup(func() { hub.CloseAll() })
	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	otaSvc := ota.NewService(st.DB, hub, filepath.Join(dir, "apks"))
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	passkeys, _ := auth.NewPasskeyService(st.DB, cfg.Auth)

	keyMgr := remote.NewAdbKeyManager(dir)
	wirelessMgr := remote.NewWirelessAdbManager(st.DB, hub, keyMgr)
	webAdbGW := remote.NewWebAdbGateway(st.DB, hub)
	webAdbGW.SetWirelessManager(wirelessMgr)

	srv := api.NewServer(api.Dependencies{
		Cfg:         cfg,
		BuildInfo:   config.BuildInfo{Version: "2.0.0-test"},
		Store:       st,
		JWT:         auth.NewJWTManager(cfg.Auth.JWTSecret, 24),
		Passkeys:    passkeys,
		Hub:         hub,
		SocksSrv:    socksSrv,
		PortMgr:     portMgr,
		WebAdbGW:    webAdbGW,
		WirelessAdb: wirelessMgr,
		AccHub:      remote.NewAccessibilityHub(st.DB, hub),
		OtaSvc:      otaSvc,
		McmsSvc:     mcms.NewSyncService(st.DB),
		CfgCache:    cfgCache,
		HbProc:      hbProc,
		AlertEval:   worker.NewAlertEvaluator(st.DB, hub),
	})
	router := srv.Router()

	// Admin login
	rec, env := doJSON(t, router, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	adminHdr := map[string]string{"Authorization": "Bearer " + env["data"].(map[string]any)["token"].(string)}

	// Create two groups & devices for RBAC + DataScope checks
	grpA := model.DeviceGroup{Code: "wadb_grp_a", Name: "无线调试组A"}
	grpB := model.DeviceGroup{Code: "wadb_grp_b", Name: "无线调试组B"}
	st.DB.Create(&grpA)
	st.DB.Create(&grpB)

	secretPlain := "pms_test_secret_123456"
	secretHash, _ := auth.HashPassword(secretPlain)
	devA := model.Device{
		DeviceUUID:       "wadb-api-dev-a",
		DeviceSecretHash: secretHash,
		Name:             "HyperOS-A",
		GroupID:          grpA.ID,
		Status:           1,
		AdbdPort:         5555,
	}
	devB := model.Device{
		DeviceUUID:       "wadb-api-dev-b",
		DeviceSecretHash: secretHash,
		Name:             "HyperOS-B",
		GroupID:          grpB.ID,
		Status:           1,
		AdbdPort:         5555,
	}
	st.DB.Create(&devA)
	st.DB.Create(&devB)

	userAHdr := createWebAdbTestUser(t, router, adminHdr, "wadb_op_a", []string{"device:webadb:remote"}, []uint{grpA.ID})
	viewerAHdr := createWebAdbTestUser(t, router, adminHdr, "wadb_view_a", []string{"device:list"}, []uint{grpA.ID})

	// 1. Missing RBAC permission -> 403 on all endpoints
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session", devA.ID), map[string]any{}},
		{http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session/fake", devA.ID), nil},
		{http.MethodDelete, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session/fake", devA.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-code", devA.ID), map[string]any{"pairingPort": 37111, "pairingCode": "123456"}},
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/auto-setup", devA.ID), map[string]any{}},
	} {
		rec, _ := doJSON(t, router, tc.method, tc.path, tc.body, viewerAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for viewer on %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Cross-group DataScope -> 403 on devB for userA
	rec, _ = doJSON(t, router, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session", devB.ID), map[string]any{}, userAHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-group pair-session, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Offline device -> 409 Conflict
	rec, _ = doJSON(t, router, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session", devA.ID), map[string]any{}, userAHdr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for offline device pair-session, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Bring mock Agent devA online over real WS Smux v2 tunnel!
	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") +
		fmt.Sprintf("/api/v1/agent/tunnel?uuid=%s&secret=%s", devA.DeviceUUID, secretPlain)

	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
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
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	ctrlCmds := make(chan string, 8)
	go func() {
		for {
			msg, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			if msg.Type == tunnel.MsgCommand {
				var body struct {
					CommandType string `json:"commandType"`
				}
				_ = json.Unmarshal(msg.Payload, &body)
				ctrlCmds <- body.CommandType
			}
		}
	}()

	phoneKM := remote.NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()
	serverPriv, _ := keyMgr.PrivateKey()

	// Serve mock pairing port 37888 and mock STLS port 42345 on Agent LOCAL_ADB
	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				switch port {
				case 37888:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_, _ = remote.HandlePairingServerOverConn(ctx, s, "246810", phoneCert, "api-test-guid")
					cancel()
					_ = s.Close()
				case 42345:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					serveMockSTLSAdbdForAPI(s, phoneCert, &serverPriv.PublicKey)
				default:
					_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
					_ = s.Close()
				}
			}(stream)
		}
	}()

	// Wait for tunnel registration
	deadline := time.Now().Add(3 * time.Second)
	for !hub.IsOnline(devA.DeviceUUID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !hub.IsOnline(devA.DeviceUUID) {
		t.Fatalf("mock agent did not register online")
	}

	// 5. Create QR pair-session -> GET status -> DELETE cancel
	rec, env = doJSON(t, router, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session", devA.ID), map[string]any{
		"autoGrantPermissions": true,
		"autoSwitchTcpip5555":  true,
		"openSettings":         false,
	}, userAHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("create pair-session failed: %d %s", rec.Code, rec.Body.String())
	}
	sessData := env["data"].(map[string]any)
	sessionID := sessData["sessionId"].(string)
	if sessData["status"] != "waiting_scan" || !strings.HasPrefix(sessData["qrContent"].(string), "WIFI:T:ADB;S:") {
		t.Fatalf("unexpected pair-session data: %+v", sessData)
	}

	// GET session
	rec, env = doJSON(t, router, http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session/%s", devA.ID, sessionID), nil, userAHdr)
	if rec.Code != http.StatusOK || env["data"].(map[string]any)["sessionId"] != sessionID {
		t.Fatalf("get pair-session failed: %d %s", rec.Code, rec.Body.String())
	}

	// DELETE cancel session
	rec, env = doJSON(t, router, http.MethodDelete, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-session/%s", devA.ID, sessionID), nil, userAHdr)
	if rec.Code != http.StatusOK || env["data"].(map[string]any)["cancelled"] != true {
		t.Fatalf("delete pair-session failed: %d %s", rec.Code, rec.Body.String())
	}

	// 6. POST pair-code -> full SPAKE2+ pairing + STLS auto-setup (with HyperOS SecurityException detection) + tcpip:5555!
	rec, env = doJSON(t, router, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/pair-code", devA.ID), map[string]any{
		"pairingPort":          37888,
		"pairingCode":          "246810",
		"connectPort":          42345,
		"autoGrantPermissions": true,
		"autoSwitchTcpip5555":  true,
	}, userAHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("pair-code failed: %d %s", rec.Code, rec.Body.String())
	}
	pairData := env["data"].(map[string]any)
	if pairData["status"] != "ready" {
		t.Fatalf("expected pair-code status=ready, got %+v", pairData)
	}
	if int(pairData["finalAdbPort"].(float64)) != 5555 {
		t.Fatalf("expected finalAdbPort=5555, got %+v", pairData)
	}
	if pairData["securitySettingsBlocked"] != true {
		t.Fatalf("expected securitySettingsBlocked=true from mock HyperOS, got %+v", pairData)
	}

	// 7. POST auto-setup standalone on port 42345
	rec, env = doJSON(t, router, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/webadb/auto-setup", devA.ID), map[string]any{
		"port":             42345,
		"grantPermissions": true,
		"switchTcpip5555":  false,
	}, userAHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("auto-setup failed: %d %s", rec.Code, rec.Body.String())
	}
	setupData := env["data"].(map[string]any)
	if setupData["ok"] != true || setupData["adbdMode"] != "tls" || setupData["securitySettingsBlocked"] != true {
		t.Fatalf("unexpected auto-setup result: %+v", setupData)
	}
}

func serveMockSTLSAdbdForAPI(conn *smux.Stream, serverCert tls.Certificate, expectedPub *rsa.PublicKey) {
	defer conn.Close()
	readPkt := func(r io.Reader) (uint32, uint32, uint32, []byte, error) {
		var hdr [24]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0, 0, 0, nil, err
		}
		cmd := binary.LittleEndian.Uint32(hdr[0:4])
		arg0 := binary.LittleEndian.Uint32(hdr[4:8])
		arg1 := binary.LittleEndian.Uint32(hdr[8:12])
		dlen := binary.LittleEndian.Uint32(hdr[12:16])
		var payload []byte
		if dlen > 0 {
			payload = make([]byte, dlen)
			if _, err := io.ReadFull(r, payload); err != nil {
				return 0, 0, 0, nil, err
			}
		}
		return cmd, arg0, arg1, payload, nil
	}
	writePkt := func(w io.Writer, cmd, arg0, arg1 uint32, payload []byte) error {
		buf := make([]byte, 24+len(payload))
		binary.LittleEndian.PutUint32(buf[0:4], cmd)
		binary.LittleEndian.PutUint32(buf[4:8], arg0)
		binary.LittleEndian.PutUint32(buf[8:12], arg1)
		binary.LittleEndian.PutUint32(buf[12:16], uint32(len(payload)))
		var sum uint32
		for _, b := range payload {
			sum += uint32(b)
		}
		binary.LittleEndian.PutUint32(buf[16:20], sum)
		binary.LittleEndian.PutUint32(buf[20:24], cmd^0xffffffff)
		copy(buf[24:], payload)
		_, err := w.Write(buf)
		return err
	}

	cmd, _, _, _, err := readPkt(conn)
	if err != nil || cmd != remote.AdbCmdCNXN {
		return
	}
	_ = writePkt(conn, remote.AdbCmdSTLS, remote.AdbSTLSVersion, 0, nil)
	cmd, _, _, _, err = readPkt(conn)
	if err != nil || cmd != remote.AdbCmdSTLS {
		return
	}

	tlsConn := tls.Server(conn, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAnyClientCert,
	})
	if err := tlsConn.Handshake(); err != nil {
		return
	}
	if len(tlsConn.ConnectionState().PeerCertificates) == 0 {
		return
	}
	if pub, ok := tlsConn.ConnectionState().PeerCertificates[0].PublicKey.(*rsa.PublicKey); !ok || pub.N.Cmp(expectedPub.N) != 0 {
		return
	}

	_ = writePkt(tlsConn, remote.AdbCmdCNXN, remote.AdbProtocolVersion, remote.AdbMaxPayload, []byte("device::hyperos;\x00"))
	var rid uint32 = 10
	for {
		c, a0, _, p, err := readPkt(tlsConn)
		if err != nil {
			return
		}
		if c != remote.AdbCmdOPEN {
			continue
		}
		rid++
		svc := strings.TrimRight(string(p), "\x00")
		_ = writePkt(tlsConn, remote.AdbCmdOKAY, rid, a0, nil)
		reply := ""
		if strings.Contains(svc, "pm grant") {
			reply = "SecurityException: USB debugging (Security settings) required"
		} else if strings.HasPrefix(svc, "tcpip:") {
			reply = "restarting in TCP mode port: 5555\n"
		}
		if reply != "" {
			_ = writePkt(tlsConn, remote.AdbCmdWRTE, rid, a0, []byte(reply))
			_, _, _, _, _ = readPkt(tlsConn)
		}
		_ = writePkt(tlsConn, remote.AdbCmdCLSE, rid, a0, nil)
	}
}
