package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func loginAdminToken(t *testing.T, h http.Handler) string {
	t.Helper()
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("admin login failed: %s", rec.Body.String())
	}
	return env["data"].(map[string]any)["token"].(string)
}

func TestOpsPasswordRemoteConfigHashingAndCatalog(t *testing.T) {
	h, st := setupTestRouter(t)
	token := loginAdminToken(t, h)
	authHdr := map[string]string{"Authorization": "Bearer " + token}

	// 1. Catalog and default seed include all 11 new keys & updated notification descriptions
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/remote-configs/catalog", nil, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("catalog failed: %s", rec.Body.String())
	}
	catalogRaw, _ := json.Marshal(env["data"])
	catalogStr := string(catalogRaw)
	requiredKeys := []string{
		"security.opsPasswordRequired",
		"security.opsPasswordHash",
		"keepalive.mode",
		"keepalive.tunnelCellularFailover",
		"traffic.dailyQuotaMb",
		"traffic.monthlyQuotaMb",
		"traffic.autoCircuitBreak",
		"traffic.quotaMetric",
		"ui.showPublicIp",
		"ui.showProxyPort",
		"ui.showHardwareIds",
		"{ownerName}",
		"{wechatAccount}",
		"{todayTraffic}",
	}
	for _, k := range requiredKeys {
		if !strings.Contains(catalogStr, k) {
			t.Fatalf("expected catalog to contain %q", k)
		}
	}

	// 2. Submitting plaintext via cfgKey="security.opsPassword" MUST force-store as security.opsPasswordHash with sha256$<16hex>$<64hex>
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId": 0,
		"cfgKey":  "security.opsPassword",
		"value":   "886699",
	}, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("upsert opsPassword failed: %s", rec.Body.String())
	}
	data := env["data"].(map[string]any)
	if data["cfgKey"].(string) != "security.opsPasswordHash" {
		t.Fatalf("expected cfgKey normalized to security.opsPasswordHash, got %v", data["cfgKey"])
	}
	storedHash := data["value"].(string)
	if strings.Contains(storedHash, "886699") {
		t.Fatalf("plaintext password leaked in stored value: %q", storedHash)
	}
	parts := strings.Split(storedHash, "$")
	if len(parts) != 3 || parts[0] != "sha256" || len(parts[1]) != 16 || len(parts[2]) != 64 {
		t.Fatalf("unexpected hash format: %q", storedHash)
	}
	expectedDigest := sha256.Sum256([]byte(parts[1] + ":886699"))
	if hex.EncodeToString(expectedDigest[:]) != parts[2] {
		t.Fatalf("SHA-256(salt + \":\" + plain) mismatch: got %s want %s", parts[2], hex.EncodeToString(expectedDigest[:]))
	}

	// Ensure zero security.opsPassword plaintext row exists in DB
	var legacyCnt int64
	st.DB.Model(&model.AgentRemoteConfig{}).Where("cfg_key = ?", "security.opsPassword").Count(&legacyCnt)
	if legacyCnt != 0 {
		t.Fatalf("expected 0 security.opsPassword rows in DB, got %d", legacyCnt)
	}

	// 3. Re-submitting an existing sha256$ hash preserves it verbatim without double-hashing
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId": 0,
		"cfgKey":  "security.opsPasswordHash",
		"value":   storedHash,
	}, authHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["value"].(string) != storedHash {
		t.Fatalf("expected existing sha256$ hash preserved verbatim, got %s", rec.Body.String())
	}

	// 4. PUT /api/v1/remote-configs/:id with new plaintext re-hashes with fresh salt; empty string clears it
	cfgID := uint(data["id"].(float64))
	rec, env = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/remote-configs/%d", cfgID), map[string]any{
		"value": "NewPass!2026",
	}, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("update opsPasswordHash failed: %s", rec.Body.String())
	}
	hash2 := env["data"].(map[string]any)["value"].(string)
	parts2 := strings.Split(hash2, "$")
	if len(parts2) != 3 || parts2[0] != "sha256" || len(parts2[1]) != 16 || parts2[1] == parts[1] {
		t.Fatalf("expected new random salt hash, got %q", hash2)
	}
	expectedDigest2 := sha256.Sum256([]byte(parts2[1] + ":NewPass!2026"))
	if hex.EncodeToString(expectedDigest2[:]) != parts2[2] {
		t.Fatalf("second password digest mismatch")
	}

	rec, env = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/remote-configs/%d", cfgID), map[string]any{
		"value": "",
	}, authHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["value"].(string) != "" {
		t.Fatalf("expected empty value to clear opsPasswordHash, got %s", rec.Body.String())
	}
}

func TestDeviceProfileEnrollSearchTrafficAndQuotaBypassAPI(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "stage5_api.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789abcdef"
	cfg.Socks5.Enabled = false

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	otaSvc := ota.NewService(st.DB, hub, filepath.Join(dir, "apks"))
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	hbProc.SetQuotaGuard(quotaGuard)

	srv := api.NewServer(api.Dependencies{
		Cfg:        cfg,
		BuildInfo:  config.BuildInfo{Version: "2.3.0-test", Commit: "abc", BuildTime: "2026-12-28"},
		Store:      st,
		JWT:        auth.NewJWTManager(cfg.Auth.JWTSecret, 24),
		Hub:        hub,
		SocksSrv:   socksSrv,
		PortMgr:    portMgr,
		WebAdbGW:   remote.NewWebAdbGateway(st.DB, hub),
		AccHub:     remote.NewAccessibilityHub(st.DB, hub),
		OtaSvc:     otaSvc,
		McmsSvc:    mcms.NewSyncService(st.DB),
		CfgCache:   cfgCache,
		QuotaGuard: quotaGuard,
		HbProc:     hbProc,
		AlertEval:  worker.NewAlertEvaluator(st.DB, hub),
	})
	h := srv.Router()
	token := loginAdminToken(t, h)
	authHdr := map[string]string{"Authorization": "Bearer " + token}

	// 1. Enroll a new device and verify deviceProfile + trafficQuota + remoteConfig are returned immediately
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
		"deviceUuid":      "enroll-prof-001",
		"name":            "业务手机A",
		"model":           "23116PN5BC",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("enroll failed: %s", rec.Body.String())
	}
	enrollData := env["data"].(map[string]any)
	devID := uint(enrollData["deviceId"].(float64))
	if enrollData["deviceProfile"] == nil || enrollData["trafficQuota"] == nil || enrollData["remoteConfig"] == nil {
		t.Fatalf("expected deviceProfile, trafficQuota, remoteConfig in enroll response: %s", rec.Body.String())
	}
	rcObj := enrollData["remoteConfig"].(map[string]any)
	rcVals := rcObj["values"].(map[string]any)
	if rcVals["keepalive.mode"] != "smart" || rcVals["security.opsPasswordRequired"] != "false" {
		t.Fatalf("expected seeded remoteConfig values in enroll response, got %+v", rcVals)
	}
	profObj := enrollData["deviceProfile"].(map[string]any)
	if profObj["marketName"] != "小米 14" || profObj["deviceName"] != "业务手机A" {
		t.Fatalf("unexpected enroll deviceProfile: %+v", profObj)
	}

	// 2. Update device with ownerName, wechatAccount, customFields (array + validation), dailyQuotaMb
	tooManyFields := make([]map[string]string, 13)
	for i := range tooManyFields {
		tooManyFields[i] = map[string]string{"label": fmt.Sprintf("字段%d", i), "value": "v"}
	}
	rec, _ = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/devices/%d", devID), map[string]any{
		"customFields": tooManyFields,
	}, authHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 when customFields > 12 items, got %d: %s", rec.Code, rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/devices/%d", devID), map[string]any{
		"assetCode":      "SJ-2026-088",
		"ownerName":      "王五",
		"wechatAccount":  "wx_wangwu_888",
		"customFields":   []map[string]string{{"label": "抖音号", "value": "dy_vip_88"}, {"label": "业务线", "value": "华南直播"}},
		"dailyQuotaMb":   5,
		"monthlyQuotaMb": 100,
	}, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("update device failed: %s", rec.Body.String())
	}
	updatedDev := env["data"].(map[string]any)
	if updatedDev["ownerName"] != "王五" || updatedDev["wechatAccount"] != "wx_wangwu_888" || updatedDev["dailyQuotaMb"].(float64) != 5 {
		t.Fatalf("unexpected updated device: %+v", updatedDev)
	}

	// Also verify customFields accepts JSON string form
	rec, env = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/devices/%d", devID), map[string]any{
		"customFields": `[{"label":"抖音号","value":"dy_vip_88"},{"label":"工位","value":"B-09"}]`,
	}, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("update device customFields string failed: %s", rec.Body.String())
	}

	// 3. Seed 6 MB traffic today -> device list & wall search find by ownerName/wechatAccount/customFields AND show quotaExceeded=true
	const mb int64 = 1024 * 1024
	today := time.Now().Format("2006-01-02")
	st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           devID,
		Date:               today,
		ProxyTxBytes:       2 * mb,
		ProxyRxBytes:       3 * mb,
		AgentTxBytes:       3 * mb,
		AgentRxBytes:       4 * mb,
		AgentCellularBytes: 6 * mb,
	})
	quotaGuard.InvalidateDevice(devID)

	for _, kw := range []string{"王五", "wx_wangwu_888", "dy_vip_88"} {
		rec, env = doJSON(t, h, http.MethodGet, "/api/v1/devices?keyword="+kw, nil, authHdr)
		if rec.Code != 200 || env["data"].(map[string]any)["total"].(float64) != 1 {
			t.Fatalf("list search by %q failed: %s", kw, rec.Body.String())
		}
		item := env["data"].(map[string]any)["list"].([]any)[0].(map[string]any)
		if !item["quotaExceeded"].(bool) || item["todayAgentBytes"].(float64) != float64(7*mb) || item["todayCellularBytes"].(float64) != float64(6*mb) {
			t.Fatalf("expected enriched quota/traffic fields on list item, got %+v", item)
		}

		rec, env = doJSON(t, h, http.MethodGet, "/api/v1/devices/wall?keyword="+kw, nil, authHdr)
		if rec.Code != 200 || len(env["data"].(map[string]any)["list"].([]any)) != 1 {
			t.Fatalf("wall search by %q failed: %s", kw, rec.Body.String())
		}
	}

	// 4. Device traffic summary includes agentBytes, agentCellularBytes, today*, month*, and quota status
	rec, env = doJSON(t, h, http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/traffic?days=30", devID), nil, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("device traffic failed: %s", rec.Body.String())
	}
	summary := env["data"].(map[string]any)["summary"].(map[string]any)
	if summary["agentBytes"].(float64) != float64(7*mb) ||
		summary["agentCellularBytes"].(float64) != float64(6*mb) ||
		summary["todayProxyBytes"].(float64) != float64(5*mb) ||
		summary["effectiveDailyQuotaMb"].(float64) != 5 ||
		!summary["quotaExceeded"].(bool) {
		t.Fatalf("unexpected traffic summary: %+v", summary)
	}

	// 5. Connect an online Smux tunnel session and verify POST /api/v1/devices/:id/quota-bypass pushes a "heartbeat" command immediately!
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, devID, "enroll-prof-001")
	}))
	defer wsSrv.Close()
	wsConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(wsSrv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial mock ws: %v", err)
	}
	defer wsConn.Close()
	clientSess, err := smux.Client(tunnel.NewWSNetConn(wsConn), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer clientSess.Close()
	ctrlStream, err := clientSess.OpenStream()
	if err != nil {
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	// Wait until server registers the control stream
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hub.IsOnline("enroll-prof-001") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)

	cmdCh := make(chan *tunnel.ControlMessage, 4)
	go func() {
		for {
			msg, rErr := tunnel.ReadControlFrame(ctrlStream)
			if rErr != nil {
				return
			}
			cmdCh <- msg
		}
	}()

	// Call quota-bypass mode=today
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/quota-bypass", devID), map[string]string{
		"mode": "today",
	}, authHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("quota-bypass today failed: %s", rec.Body.String())
	}
	bpData := env["data"].(map[string]any)
	if bpData["quotaBypassPeriod"].(string) != today || bpData["quotaExceeded"].(bool) || !bpData["syncedNow"].(bool) {
		t.Fatalf("unexpected quota-bypass today response: %+v", bpData)
	}
	if blocked, _ := quotaGuard.IsBlocked(devID); blocked {
		t.Fatalf("expected QuotaGuard unblocked after quota-bypass today")
	}

	// Verify phone received immediate "heartbeat" trigger command over CONTROL_RPC
	select {
	case msg := <-cmdCh:
		if msg.Type != tunnel.MsgCommand {
			t.Fatalf("expected MsgCommand, got %q", msg.Type)
		}
		var payload map[string]any
		_ = json.Unmarshal(msg.Payload, &payload)
		if payload["commandType"] != "heartbeat" {
			t.Fatalf("expected heartbeat trigger command, got %+v", payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for immediate heartbeat trigger command over tunnel")
	}

	// Call quota-bypass mode=month -> period=YYYY-MM
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/quota-bypass", devID), map[string]string{
		"mode": "month",
	}, authHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["quotaBypassPeriod"].(string) != time.Now().Format("2006-01") {
		t.Fatalf("quota-bypass month failed: %s", rec.Body.String())
	}

	// Call quota-bypass mode=clear -> resumes blocking immediately
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/quota-bypass", devID), map[string]string{
		"mode": "clear",
	}, authHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["quotaBypassPeriod"].(string) != "" || !env["data"].(map[string]any)["quotaExceeded"].(bool) {
		t.Fatalf("quota-bypass clear failed: %s", rec.Body.String())
	}
	if blocked, _ := quotaGuard.IsBlocked(devID); !blocked {
		t.Fatalf("expected QuotaGuard blocked again after mode=clear")
	}
}
