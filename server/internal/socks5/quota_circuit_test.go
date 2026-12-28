package socks5_test

import (
	"bufio"
	"context"
	"encoding/base64"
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
	"github.com/phonemanager/phonemanager-server/internal/worker"
)

func TestQuotaCircuitBreakerDedicatedAndUnifiedProxy(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "quota_proxy_e2e.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	const mb int64 = 1024 * 1024

	dev1 := model.Device{
		DeviceUUID:    "quota-phone-001",
		Name:          "限流手机1号",
		AssetCode:     "QB-001",
		GroupID:       1,
		Status:        1,
		CellularReady: true,
		DailyQuotaMB:  5,
	}
	dev2 := model.Device{
		DeviceUUID:    "quota-phone-002",
		Name:          "正常手机2号",
		AssetCode:     "QB-002",
		GroupID:       1,
		Status:        1,
		CellularReady: true,
		DailyQuotaMB:  50,
	}
	st.DB.Create(&dev1)
	st.DB.Create(&dev2)

	// Mark dev1 as having exceeded its 5 MB daily quota (6 MB today)
	today := time.Now().Format("2006-01-02")
	st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           dev1.ID,
		Date:               today,
		ProxyTxBytes:       3 * mb,
		ProxyRxBytes:       3 * mb,
		AgentCellularBytes: 6 * mb,
	})

	acc := model.ProxyAccount{
		Username:      "biz",
		Password:      "bizpass",
		Enabled:       true,
		NetworkPolicy: "cellular_strict",
	}
	st.DB.Create(&acc)

	// Local TCP echo server + plain-text IP probe server
	_, echoPort, closeEcho := startEchoTCPServer(t)
	defer closeEcho()

	ipProbeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "117.136.45.88")
	}))
	defer ipProbeSrv.Close()
	probeHostPort := strings.TrimPrefix(ipProbeSrv.URL, "http://")

	domainMap := map[string]string{
		"echo.quota.test": fmt.Sprintf("127.0.0.1:%d", echoPort),
		"ip.quota.test":   probeHostPort,
	}

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return map[string]any{"serverTime": time.Now().UnixMilli()}, nil
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devUUID := r.URL.Query().Get("uuid")
		devID := dev1.ID
		if devUUID == dev2.DeviceUUID {
			devID = dev2.ID
		}
		ws, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, devID, devUUID)
	}))
	defer wsSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	var agent1ForceCode atomic.Int32
	hbAck1, closeAgent1 := startConfigurableMockAgent(t, wsBase+"?uuid="+dev1.DeviceUUID, &agent1ForceCode, domainMap, nil)
	defer closeAgent1()
	hbAck2, closeAgent2 := startConfigurableMockAgent(t, wsBase+"?uuid="+dev2.DeviceUUID, nil, domainMap, nil)
	defer closeAgent2()
	select {
	case <-hbAck1:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for agent1")
	}
	select {
	case <-hbAck2:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for agent2")
	}

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)

	poolMin, poolMax := pickFreePortPoolRange(t, 23000, 100, 6)
	s5Cfg := config.Socks5Config{
		Enabled:          true,
		UnifiedAddr:      "127.0.0.1:0",
		PublicHost:       "127.0.0.1",
		PortPoolMin:      poolMin,
		PortPoolMax:      poolMax,
		StickyTTLSeconds: 600,
	}
	socksSrv := socks5.NewServer(st.DB, hub, s5Cfg)
	socksSrv.SetQuotaChecker(quotaGuard)
	if err := socksSrv.Start(); err != nil {
		t.Fatalf("start unified server: %v", err)
	}
	defer socksSrv.Close()

	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, s5Cfg)
	portMgr.SetQuotaChecker(quotaGuard)
	portMgr.SetProbeEndpoints([]string{"http://ip.quota.test/ip"})
	portMgr.SetServerPublicIP("203.0.113.1")
	defer portMgr.CloseAll()

	p1, err := portMgr.AssignPortWithMode(dev1.ID, 0, socks5.AuthModeNoAuth, false, "", "", "", "cellular_strict", true)
	if err != nil {
		t.Fatalf("AssignPort dev1: %v", err)
	}
	dedAddr1 := fmt.Sprintf("127.0.0.1:%d", p1.Port)

	// 1. Dedicated port SOCKS5 MUST reject quota-exceeded dev1 with RepConnectionNotAllow (0x02)
	s5Conn, err := net.DialTimeout("tcp", dedAddr1, 5*time.Second)
	if err != nil {
		t.Fatalf("dial dedAddr1: %v", err)
	}
	_ = s5Conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = s5Conn.Write([]byte{0x05, 0x01, 0x00})
	var authRep [2]byte
	_, _ = io.ReadFull(s5Conn, authRep[:])
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len("echo.quota.test"))}
	req = append(req, []byte("echo.quota.test")...)
	var pBytes [2]byte
	binary.BigEndian.PutUint16(pBytes[:], echoPort)
	req = append(req, pBytes[:]...)
	_, _ = s5Conn.Write(req)
	var connRep [10]byte
	if _, err := io.ReadFull(s5Conn, connRep[:]); err != nil {
		t.Fatalf("read socks5 connect reply: %v", err)
	}
	_ = s5Conn.Close()
	if connRep[1] != socks5.RepConnectionNotAllow {
		t.Fatalf("expected dedicated SOCKS5 reply 0x02 (RepConnectionNotAllow) on quota breach, got 0x%02x", connRep[1])
	}

	// 2. Dedicated port HTTP CONNECT MUST reject quota-exceeded dev1 with HTTP 429 & X-PM-Proxy-Error: quota_exceeded
	hConn, err := net.DialTimeout("tcp", dedAddr1, 5*time.Second)
	if err != nil {
		t.Fatalf("dial http dedAddr1: %v", err)
	}
	_ = hConn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(hConn, fmt.Sprintf("CONNECT echo.quota.test:%d HTTP/1.1\r\nHost: echo.quota.test:%d\r\n\r\n", echoPort, echoPort))
	hResp, err := http.ReadResponse(bufio.NewReader(hConn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read HTTP CONNECT reply: %v", err)
	}
	_ = hResp.Body.Close()
	_ = hConn.Close()
	if hResp.StatusCode != http.StatusTooManyRequests || hResp.Header.Get("X-PM-Proxy-Error") != "quota_exceeded" {
		t.Fatalf("expected HTTP 429 quota_exceeded on dedicated HTTP CONNECT, got %d hdr=%q", hResp.StatusCode, hResp.Header.Get("X-PM-Proxy-Error"))
	}

	// 3. 4-Step Proxy Diagnostic MUST report quota_exceeded clearly
	diagRes, err := portMgr.TestDeviceProxy(context.Background(), dev1.ID, socks5.ProxyTestOptions{Protocol: "socks5"})
	if err != nil {
		t.Fatalf("TestDeviceProxy error: %v", err)
	}
	if diagRes.Success || diagRes.ErrorCode != "quota_exceeded" {
		t.Fatalf("expected 4-step diagnostic ErrorCode=quota_exceeded, got success=%v code=%q err=%q", diagRes.Success, diagRes.ErrorCode, diagRes.Error)
	}

	// 4. Unified :1080 explicit __dev-QB-001 MUST return quota_exceeded error
	uConn, err := net.DialTimeout("tcp", socksSrv.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial unified: %v", err)
	}
	_ = uConn.SetDeadline(time.Now().Add(5 * time.Second))
	tok := base64.StdEncoding.EncodeToString([]byte("biz__dev-QB-001:bizpass"))
	_, _ = io.WriteString(uConn, fmt.Sprintf("CONNECT echo.quota.test:%d HTTP/1.1\r\nHost: echo.quota.test:%d\r\nProxy-Authorization: Basic %s\r\n\r\n", echoPort, echoPort, tok))
	uResp, err := http.ReadResponse(bufio.NewReader(uConn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read unified HTTP CONNECT reply: %v", err)
	}
	_ = uResp.Body.Close()
	_ = uConn.Close()
	if uResp.StatusCode != http.StatusTooManyRequests || uResp.Header.Get("X-PM-Proxy-Error") != "quota_exceeded" {
		t.Fatalf("expected unified explicit __dev-QB-001 to return 429 quota_exceeded, got %d hdr=%q", uResp.StatusCode, uResp.Header.Get("X-PM-Proxy-Error"))
	}

	// 5. Unified :1080 pool round-robin MUST automatically skip blocked dev1 and route via healthy dev2!
	for i := 0; i < 4; i++ {
		out := dialSocks5AndEcho(t, socksSrv.Addr(), "biz", "bizpass", "echo.quota.test", echoPort, fmt.Sprintf("pool-msg-%d", i))
		if out != fmt.Sprintf("ECHO:pool-msg-%d", i) {
			t.Fatalf("expected pool routing via healthy dev2, got %q", out)
		}
	}

	// Verify ProxyAccessLog recorded quota_exceeded entries for dev1
	var qLogCount int64
	st.DB.Model(&model.ProxyAccessLog{}).Where("device_id = ? AND status = ?", dev1.ID, "quota_exceeded").Count(&qLogCount)
	if qLogCount < 3 {
		t.Fatalf("expected >= 3 quota_exceeded ProxyAccessLog rows for dev1, got %d", qLogCount)
	}

	// 6. Temporary bypass for today immediately restores dedicated port access
	st.DB.Model(&model.Device{}).Where("id = ?", dev1.ID).Update("quota_bypass_period", today)
	quotaGuard.InvalidateDevice(dev1.ID)

	outAfterBypass := dialSocks5AndEcho(t, dedAddr1, "", "", "echo.quota.test", echoPort, "bypass-ok")
	if outAfterBypass != "ECHO:bypass-ok" {
		t.Fatalf("expected dedicated port to recover after bypass, got %q", outAfterBypass)
	}

	// 7. Agent-side 0x06 (ReplyErrQuotaExceeded) is also cleanly recognized by 4-step diagnostics
	agent1ForceCode.Store(int32(tunnel.ReplyErrQuotaExceeded))
	diagAgent06, err := portMgr.TestDeviceProxy(context.Background(), dev1.ID, socks5.ProxyTestOptions{Protocol: "http"})
	if err != nil {
		t.Fatalf("TestDeviceProxy agent 0x06 error: %v", err)
	}
	if diagAgent06.Success || diagAgent06.ErrorCode != "quota_exceeded" {
		t.Fatalf("expected agent 0x06 to map to quota_exceeded, got success=%v code=%q err=%q", diagAgent06.Success, diagAgent06.ErrorCode, diagAgent06.Error)
	}

	time.Sleep(100 * time.Millisecond)
}
