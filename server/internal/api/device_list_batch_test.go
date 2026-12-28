package api_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

type batchTestEnv struct {
	handler    http.Handler
	st         *store.Store
	hub        *tunnel.Hub
	quotaGuard *worker.TrafficQuotaGuard
	snapshots  *remote.SnapshotStore
	adminHdr   map[string]string
}

func setupBatchTestEnv(t *testing.T) *batchTestEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "device_batch_test.db")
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
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	hbProc.SetQuotaGuard(quotaGuard)
	snapshots := remote.NewSnapshotStore(filepath.Join(dir, "snapshots"))

	srv := api.NewServer(api.Dependencies{
		Cfg:        cfg,
		BuildInfo:  config.BuildInfo{Version: "2.4.0-test", Commit: "def456", BuildTime: "2026-12-28"},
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
		Snapshots:  snapshots,
	})
	h := srv.Router()
	token := loginAdminToken(t, h)
	return &batchTestEnv{
		handler:    h,
		st:         st,
		hub:        hub,
		quotaGuard: quotaGuard,
		snapshots:  snapshots,
		adminHdr:   map[string]string{"Authorization": "Bearer " + token},
	}
}

func connectMockAgentTunnel(t *testing.T, hub *tunnel.Hub, deviceID uint, deviceUUID string) (<-chan *tunnel.ControlMessage, func()) {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, deviceID, deviceUUID)
	}))
	wsConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(wsSrv.URL, "http"), nil)
	if err != nil {
		wsSrv.Close()
		t.Fatalf("dial mock ws: %v", err)
	}
	clientSess, err := smux.Client(tunnel.NewWSNetConn(wsConn), tunnel.SmuxConfig())
	if err != nil {
		_ = wsConn.Close()
		wsSrv.Close()
		t.Fatalf("smux client: %v", err)
	}
	ctrlStream, err := clientSess.OpenStream()
	if err != nil {
		_ = clientSess.Close()
		_ = wsConn.Close()
		wsSrv.Close()
		t.Fatalf("open ctrl stream: %v", err)
	}
	if _, err := ctrlStream.Write([]byte{tunnel.StreamControlRPC}); err != nil {
		t.Fatalf("write stream type: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hub.IsDeviceIDOnline(deviceID) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)

	cmdCh := make(chan *tunnel.ControlMessage, 8)
	go func() {
		for {
			msg, rErr := tunnel.ReadControlFrame(ctrlStream)
			if rErr != nil {
				close(cmdCh)
				return
			}
			cmdCh <- msg
		}
	}()

	cleanup := func() {
		_ = clientSess.Close()
		_ = wsConn.Close()
		wsSrv.Close()
	}
	t.Cleanup(cleanup)
	return cmdCh, cleanup
}

func boolPtr(v bool) *bool { return &v }

func extractDeviceIDsFromList(t *testing.T, env map[string]any) ([]uint, int) {
	t.Helper()
	data := env["data"].(map[string]any)
	total := int(data["total"].(float64))
	rawList := data["list"].([]any)
	ids := make([]uint, 0, len(rawList))
	for _, item := range rawList {
		m := item.(map[string]any)
		ids = append(ids, uint(m["id"].(float64)))
	}
	return ids, total
}

func createScopedUser(t *testing.T, env *batchTestEnv, username string, perms []string, groupIDs []uint) map[string]string {
	t.Helper()
	rec, res := doJSON(t, env.handler, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "role_" + username,
		"name":            "角色_" + username,
		"dataScope":       "custom_groups",
		"permissionCodes": perms,
		"groupIds":        groupIDs,
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("create role %s failed: %s", username, rec.Body.String())
	}
	roleID := uint(res["data"].(map[string]any)["id"].(float64))

	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/users", map[string]any{
		"username": username,
		"password": "password123",
		"roleIds":  []uint{roleID},
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("create user %s failed: %s", username, rec.Body.String())
	}

	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": "password123",
	}, nil)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("login user %s failed: %s", username, rec.Body.String())
	}
	tok := res["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + tok}
}

func TestDeviceListFiltersSortingSummaryIDsExportAndDataScope(t *testing.T) {
	env := setupBatchTestEnv(t)

	grpA := model.DeviceGroup{Code: "grp-a", Name: "华东直播组"}
	grpB := model.DeviceGroup{Code: "grp-b", Name: "华南运营组"}
	env.st.DB.Create(&grpA)
	env.st.DB.Create(&grpB)

	// Seed active stable Agent release with VersionCode 20300
	env.st.DB.Create(&model.ApkRelease{
		PackageName:    ota.AgentPackageName,
		VersionCode:    20300,
		VersionName:    "2.3.0",
		Channel:        "stable",
		Abi:            "universal",
		FileName:       "agent-2.3.0.apk",
		FilePath:       "/tmp/agent-2.3.0.apk",
		IsActive:       true,
		IsAgentPackage: true,
	})

	now := time.Now().UTC()
	hb1 := now.Add(-1 * time.Minute)
	hb2 := now.Add(-10 * time.Minute)
	hb3 := now.Add(-30 * time.Minute)
	today := time.Now().Format("2006-01-02")
	prevDay := time.Now().Format("2006-01") + "-01"

	// d1: Group A, online, enterprise, cellularReady, CMCC, enabled port 10001, low battery (15%) charging,
	//     accessibility=true, outdated version 20100, quotaExceeded, RootLikely=true, has snapshot
	d1 := model.Device{
		DeviceUUID:           "dev-flt-001",
		Name:                 "=CMD|' /C calc'!A0", // also tests CSV formula injection neutralization
		AssetCode:            "A-001",
		GroupID:              grpA.ID,
		Status:               1,
		Brand:                "Xiaomi",
		Manufacturer:         "Xiaomi Inc",
		Model:                "23116PN5BC",
		MarketName:           "小米 14",
		IMEI:                 "861111000000001",
		IMEI2:                "861111000000002",
		SerialNumber:         "SN-ALPHA-01",
		PhoneNumber:          "+8613800138001",
		Carrier:              "中国移动",
		PublicIP:             "117.136.1.10",
		PublicIPLocation:     "中国 广东省 深圳市",
		PublicIPIsp:          "移动 CMNET",
		CellularReady:        true,
		BatteryLevel:         15,
		IsCharging:           true,
		BatteryTemp:          36.5,
		MemoryUsedMB:         2200,
		AccessibilityEnabled: true,
		AdbdListening:        false,
		RootLikely:           boolPtr(true),
		IsEnterpriseMode:     true,
		AgentVersionCode:     20100,
		AgentVersionName:     "2.1.0",
		AgentChannel:         "stable",
		DailyQuotaMB:         5,
		OwnerName:            "张三",
		WechatAccount:        "wx_alpha",
		Tags:                 "直播,华东,主力",
		Remark:               "VIP主播机",
		McmsPhoneID:          101,
		McmsAssetCode:        "MCMS-001",
		McmsAssetStatus:      "InUse",
		LastHeartbeatAt:      &hb1,
	}
	// d2: Group B, offline, standard mode, cellularReady, CUCC via PublicIPIsp, disabled port 10002,
	//     medium battery (35%) not charging, adb=true, latest version 20300, beta channel, quota bypassed today, VPN=true
	d2 := model.Device{
		DeviceUUID:           "dev-flt-002",
		Name:                 "Beta-测试机",
		AssetCode:            "B-002",
		GroupID:              grpB.ID,
		Status:               1,
		Brand:                "OPPO",
		Manufacturer:         "Guangdong OPPO",
		Model:                "CPH2581",
		MarketName:           "Find X7",
		Carrier:              "",
		PublicIP:             "123.125.2.20",
		PublicIPLocation:     "中国 北京市",
		PublicIPIsp:          "联通 169",
		CellularReady:        true,
		BatteryLevel:         35,
		IsCharging:           false,
		MemoryUsedMB:         4100,
		AccessibilityEnabled: false,
		AdbdListening:        true,
		VpnActive:            boolPtr(true),
		IsEnterpriseMode:     false,
		AgentVersionCode:     20300,
		AgentVersionName:     "2.3.0",
		AgentChannel:         "beta",
		DailyQuotaMB:         5,
		QuotaBypassPeriod:    today,
		OwnerName:            "李四",
		Tags:                 "华南,测试",
		Remark:               "联通卡专线",
		McmsPhoneID:          0,
		LastHeartbeatAt:      &hb2,
	}
	// d3: Ungrouped (GroupID=0), offline, cellularReady=false, CTCC, no port, high battery (88%),
	//     remote=none, manual channel, high_ip risk, normal quota
	d3 := model.Device{
		DeviceUUID:           "dev-flt-003",
		Name:                 "Charlie-未分组",
		AssetCode:            "C-003",
		GroupID:              0,
		Status:               1,
		Brand:                "Samsung",
		Manufacturer:         "Samsung Electronics",
		Model:                "SM-S928B",
		Carrier:              "中国电信",
		PublicIP:             "58.247.3.30",
		PublicIPLocation:     "中国 上海市",
		PublicIPIsp:          "电信 163",
		PublicIPRiskLevel:    "high",
		CellularReady:        false,
		BatteryLevel:         88,
		IsCharging:           false,
		MemoryUsedMB:         1500,
		AccessibilityEnabled: false,
		AdbdListening:        false,
		IsEnterpriseMode:     false,
		AgentVersionCode:     20300,
		AgentVersionName:     "2.3.0",
		AgentChannel:         "manual",
		OwnerName:            "王五",
		Tags:                 "备用",
		Remark:               "@特殊备注",
		LastHeartbeatAt:      &hb3,
	}
	// d4: Group B, disabled (status=-1), CBN
	d4 := model.Device{
		DeviceUUID:           "dev-flt-004",
		Name:                 "Delta-已停用",
		AssetCode:            "D-004",
		GroupID:              grpB.ID,
		Status:               -1,
		IsPermanentlyDeleted: true,
		Brand:                "Honor",
		Carrier:              "中国广电",
		BatteryLevel:         10,
		AgentVersionCode:     20000,
		AgentVersionName:     "2.0.0",
		AgentChannel:         "stable",
	}
	env.st.DB.Create(&d1)
	env.st.DB.Create(&d2)
	env.st.DB.Create(&d3)
	env.st.DB.Create(&d4)

	// Dedicated proxy ports: d1 enabled 10001, d2 disabled 10002, d3 unassigned
	env.st.DB.Create(&model.DeviceProxyPort{DeviceID: d1.ID, Port: 10001, Enabled: true, AuthMode: "inherit"})
	p2 := model.DeviceProxyPort{DeviceID: d2.ID, Port: 10002, Enabled: false, AuthMode: "inherit"}
	env.st.DB.Create(&p2)
	env.st.DB.Model(&p2).Update("enabled", false)

	// Save snapshot for d1
	if err := env.snapshots.SaveBytes(d1.ID, "webp", 360, 780, []byte("RIFFxxxxWEBP"), 0); err != nil {
		t.Fatalf("save snapshot: %v", err)
	}

	// Traffic rows (1 MB = 1048576):
	// d1: today=10MB (exceeded > 5MB), month=25MB (if prevDay != today, else 10MB; use distinct dates safely)
	// d2: today=20MB (bypassed today -> not exceeded), month=20MB
	// d3: today=2MB (normal), month=42MB (put 40MB on another day in same month!)
	const mb int64 = 1024 * 1024
	otherDay := prevDay
	if otherDay == today {
		otherDay = time.Now().Format("2006-01") + "-02"
	}
	env.st.DB.Create(&model.DeviceTrafficDaily{DeviceID: d1.ID, Date: today, AgentTxBytes: 6 * mb, AgentRxBytes: 4 * mb, AgentCellularBytes: 8 * mb, ProxyTxBytes: 6 * mb})
	env.st.DB.Create(&model.DeviceTrafficDaily{DeviceID: d2.ID, Date: today, AgentTxBytes: 12 * mb, AgentRxBytes: 8 * mb, AgentCellularBytes: 15 * mb, ProxyTxBytes: 10 * mb})
	env.st.DB.Create(&model.DeviceTrafficDaily{DeviceID: d3.ID, Date: today, AgentTxBytes: 1 * mb, AgentRxBytes: 1 * mb, AgentCellularBytes: 2 * mb, ProxyTxBytes: 1 * mb})
	env.st.DB.Create(&model.DeviceTrafficDaily{DeviceID: d3.ID, Date: otherDay, AgentTxBytes: 25 * mb, AgentRxBytes: 15 * mb, AgentCellularBytes: 30 * mb})
	env.quotaGuard.InvalidateAll()

	// Bring d1 online via real mock tunnel
	_, closeD1 := connectMockAgentTunnel(t, env.hub, d1.ID, d1.DeviceUUID)
	defer closeD1()

	// 1. Verify enrichDevices populates hasSnapshot & snapshotAt + /devices/wall still works
	rec, res := doJSON(t, env.handler, http.MethodGet, fmt.Sprintf("/api/v1/devices/%d", d1.ID), nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("get d1 failed: %s", rec.Body.String())
	}
	d1Data := res["data"].(map[string]any)
	if !d1Data["hasSnapshot"].(bool) || d1Data["snapshotAt"] == nil {
		t.Fatalf("expected d1 hasSnapshot=true and snapshotAt set, got %+v", d1Data)
	}
	rec, res = doJSON(t, env.handler, http.MethodGet, fmt.Sprintf("/api/v1/devices/%d", d2.ID), nil, env.adminHdr)
	d2Data := res["data"].(map[string]any)
	if d2Data["hasSnapshot"].(bool) || d2Data["snapshotAt"] != nil {
		t.Fatalf("expected d2 hasSnapshot=false and no snapshotAt, got %+v", d2Data)
	}
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/wall", nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("devices wall failed: %s", rec.Body.String())
	}

	// 2. Multi-dimensional filter matrix
	assertFilter := func(name, query string, wantIDs []uint) {
		t.Helper()
		rec, res := doJSON(t, env.handler, http.MethodGet, "/api/v1/devices?"+query, nil, env.adminHdr)
		if rec.Code != 200 || res["code"].(float64) != 0 {
			t.Fatalf("[%s] query=%q failed: status=%d body=%s", name, query, rec.Code, rec.Body.String())
		}
		gotIDs, total := extractDeviceIDsFromList(t, res)
		if total != len(wantIDs) || len(gotIDs) != len(wantIDs) {
			t.Fatalf("[%s] query=%q want=%v got=%v (total=%d)", name, query, wantIDs, gotIDs, total)
		}
		for i := range wantIDs {
			if gotIDs[i] != wantIDs[i] {
				t.Fatalf("[%s] query=%q order/id mismatch want=%v got=%v", name, query, wantIDs, gotIDs)
			}
		}
	}

	assertFilter("default active", "", []uint{d3.ID, d2.ID, d1.ID})
	assertFilter("status=disabled", "status=disabled", []uint{d4.ID})
	assertFilter("status=-1", "status=-1", []uint{d4.ID})
	assertFilter("status=all", "status=all", []uint{d4.ID, d3.ID, d2.ID, d1.ID})
	assertFilter("keyword #id", "keyword="+url.QueryEscape(fmt.Sprintf("#%d", d2.ID)), []uint{d2.ID})
	assertFilter("keyword :port", "keyword="+url.QueryEscape(":10001"), []uint{d1.ID})
	assertFilter("keyword pure digits port", "keyword=10002", []uint{d2.ID})
	assertFilter("keyword imei2", "keyword=861111000000002", []uint{d1.ID})
	assertFilter("keyword publicIp", "keyword=58.247.3.30", []uint{d3.ID})
	assertFilter("keyword remark", "keyword="+url.QueryEscape("联通卡专线"), []uint{d2.ID})
	assertFilter("deviceId", fmt.Sprintf("deviceId=%d", d3.ID), []uint{d3.ID})
	assertFilter("deviceIds", fmt.Sprintf("deviceIds=%d,%d", d1.ID, d3.ID), []uint{d3.ID, d1.ID})
	assertFilter("groupId=0 ungrouped", "groupId=0", []uint{d3.ID})
	assertFilter("groupId=ungrouped", "groupId=ungrouped", []uint{d3.ID})
	assertFilter("groupId=grpA", fmt.Sprintf("groupId=%d", grpA.ID), []uint{d1.ID})
	assertFilter("online=true", "online=true", []uint{d1.ID})
	assertFilter("online=false", "online=false", []uint{d3.ID, d2.ID})
	assertFilter("enterpriseMode=true", "enterpriseMode=true", []uint{d1.ID})
	assertFilter("mcmsStatus=unbound", "mcmsStatus=unbound", []uint{d3.ID, d2.ID})
	assertFilter("mcmsStatus=InUse", "mcmsStatus=InUse", []uint{d1.ID})
	assertFilter("cellularReady=true", "cellularReady=true", []uint{d2.ID, d1.ID})
	assertFilter("cellularReady=false", "cellularReady=false", []uint{d3.ID})
	assertFilter("carrier=cmcc", "carrier=cmcc", []uint{d1.ID})
	assertFilter("carrier=cucc via publicIpIsp", "carrier=cucc", []uint{d2.ID})
	assertFilter("carrier=ctcc", "carrier=ctcc", []uint{d3.ID})
	assertFilter("carrier=cbn with status=all", "status=all&carrier=cbn", []uint{d4.ID})
	assertFilter("publicIp location", "publicIp="+url.QueryEscape("深圳"), []uint{d1.ID})
	assertFilter("proxyState=enabled", "proxyState=enabled", []uint{d1.ID})
	assertFilter("proxyState=assigned", "proxyState=assigned", []uint{d2.ID, d1.ID})
	assertFilter("proxyState=disabled", "proxyState=disabled", []uint{d2.ID})
	assertFilter("proxyState=unassigned", "proxyState=unassigned", []uint{d3.ID})
	assertFilter("proxyPort=10002", "proxyPort=10002", []uint{d2.ID})
	assertFilter("remoteChannel=accessibility", "remoteChannel=accessibility", []uint{d1.ID})
	assertFilter("remoteChannel=adb", "remoteChannel=adb", []uint{d2.ID})
	assertFilter("remoteChannel=any", "remoteChannel=any", []uint{d2.ID, d1.ID})
	assertFilter("remoteChannel=none", "remoteChannel=none", []uint{d3.ID})
	assertFilter("batteryState=low", "batteryState=low", []uint{d1.ID})
	assertFilter("batteryState=medium", "batteryState=medium", []uint{d2.ID})
	assertFilter("batteryState=charging", "batteryState=charging", []uint{d1.ID})
	assertFilter("batteryState=not_charging", "batteryState=not_charging", []uint{d3.ID, d2.ID})
	assertFilter("agentChannel=beta", "agentChannel=beta", []uint{d2.ID})
	assertFilter("agentChannel=manual", "agentChannel=manual", []uint{d3.ID})
	assertFilter("agentVersion=outdated", "agentVersion=outdated", []uint{d1.ID})
	assertFilter("agentVersion=2.3", "agentVersion=2.3", []uint{d3.ID, d2.ID})
	assertFilter("brand=oppo", "brand=oppo", []uint{d2.ID})
	assertFilter("brand manufacturer", "brand=electronics", []uint{d3.ID})
	assertFilter("tag=直播", "tag="+url.QueryEscape("直播"), []uint{d1.ID})
	assertFilter("securityRisk=root", "securityRisk=root", []uint{d1.ID})
	assertFilter("securityRisk=vpn", "securityRisk=vpn", []uint{d2.ID})
	assertFilter("securityRisk=high_ip", "securityRisk=high_ip", []uint{d3.ID})
	assertFilter("securityRisk=any", "securityRisk=any", []uint{d3.ID, d2.ID, d1.ID})
	assertFilter("quotaState=exceeded", "quotaState=exceeded", []uint{d1.ID})
	assertFilter("quotaState=bypassed", "quotaState=bypassed", []uint{d2.ID})
	assertFilter("quotaState=normal", "quotaState=normal", []uint{d3.ID})

	// 3. Server-side sorting (DB columns + in-memory traffic + safe fallback on unknown field)
	assertFilter("sort batteryLevel ascend", "sortField=batteryLevel&sortOrder=ascend", []uint{d1.ID, d2.ID, d3.ID})
	assertFilter("sort batteryLevel descend", "sortField=batteryLevel&sortOrder=descend", []uint{d3.ID, d2.ID, d1.ID})
	assertFilter("sort memoryUsedMb descend", "sortField=memoryUsedMb&sortOrder=descend", []uint{d2.ID, d1.ID, d3.ID})
	assertFilter("sort lastHeartbeatAt descend", "sortField=lastHeartbeatAt&sortOrder=descend", []uint{d1.ID, d2.ID, d3.ID})
	assertFilter("sort todayTraffic descend", "sortField=todayTraffic&sortOrder=descend", []uint{d2.ID, d1.ID, d3.ID})
	assertFilter("sort todayTraffic ascend", "sortField=todayTraffic&sortOrder=ascend", []uint{d3.ID, d1.ID, d2.ID})
	assertFilter("sort monthTraffic descend", "sortField=monthTraffic&sortOrder=descend", []uint{d3.ID, d2.ID, d1.ID})
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices?sortField=todayTraffic&sortOrder=descend&page=2&pageSize=2", nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("paginated todayTraffic failed: %s", rec.Body.String())
	}
	page2IDs, page2Total := extractDeviceIDsFromList(t, res)
	if page2Total != 3 || len(page2IDs) != 1 || page2IDs[0] != d3.ID {
		t.Fatalf("paginated todayTraffic page2 want total=3 ids=[%d], got total=%d ids=%v", d3.ID, page2Total, page2IDs)
	}
	assertFilter("sort whitelist injection fallback", "sortField="+url.QueryEscape("id; DROP TABLE devices"), []uint{d3.ID, d2.ID, d1.ID})

	// 4. GET /api/v1/devices/summary (admin full scope)
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/summary", nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("summary failed: %s", rec.Body.String())
	}
	sum := res["data"].(map[string]any)
	expectSum := map[string]int{
		"totalActive":   3,
		"online":        1,
		"offline":       2,
		"cellularReady": 2,
		"quotaExceeded": 1,
		"lowBattery":    1,
		"remoteReady":   2,
		"ungrouped":     1,
		"disabled":      1,
	}
	for k, want := range expectSum {
		if got := int(sum[k].(float64)); got != want {
			t.Fatalf("summary[%s] = %d, want %d (full=%+v)", k, got, want, sum)
		}
	}

	// 5. GET /api/v1/devices/ids (with quotaState & sort)
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/ids?sortField=todayTraffic&sortOrder=descend", nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("ids failed: %s", rec.Body.String())
	}
	idsData := res["data"].(map[string]any)
	if int(idsData["total"].(float64)) != 3 || idsData["truncated"].(bool) {
		t.Fatalf("unexpected ids metadata: %+v", idsData)
	}
	gotIDsRaw := idsData["ids"].([]any)
	if uint(gotIDsRaw[0].(float64)) != d2.ID || uint(gotIDsRaw[1].(float64)) != d1.ID || uint(gotIDsRaw[2].(float64)) != d3.ID {
		t.Fatalf("unexpected ids order: %+v", gotIDsRaw)
	}

	// 6. GET /api/v1/devices/export (UTF-8 BOM + Content-Disposition + CSV injection sanitization)
	expReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/devices/export?deviceIds=%d,%d&sortField=id&sortOrder=ascend", d1.ID, d3.ID), nil)
	expReq.Header.Set("Authorization", env.adminHdr["Authorization"])
	expRec := httptest.NewRecorder()
	env.handler.ServeHTTP(expRec, expReq)
	if expRec.Code != 200 {
		t.Fatalf("export failed: status=%d body=%s", expRec.Code, expRec.Body.String())
	}
	if !strings.HasPrefix(expRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected text/csv content-type, got %q", expRec.Header().Get("Content-Type"))
	}
	cd := expRec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, `attachment; filename="phonemanager-devices-`) || !strings.HasSuffix(cd, `.csv"`) {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	rawCSV := expRec.Body.Bytes()
	if !bytes.HasPrefix(rawCSV, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM at start of CSV")
	}
	rows, err := csv.NewReader(bytes.NewReader(rawCSV[3:])).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) != 3 { // header + d1 + d3
		t.Fatalf("expected 3 CSV rows (header+2), got %d", len(rows))
	}
	// Check OS column header and formula injection cells were prefixed with single quote
	if rows[0][12] != "操作系统" {
		t.Fatalf("expected OS column header at index 12, got %q", rows[0][12])
	}
	if !strings.HasPrefix(rows[1][1], "'=CMD") {
		t.Fatalf("expected formula-injected device name sanitized, got %q", rows[1][1])
	}
	if !strings.HasPrefix(rows[1][10], "'+8613800138001") {
		t.Fatalf("expected leading '+' phone number sanitized, got %q", rows[1][10])
	}
	if !strings.HasPrefix(rows[2][37], "'@特殊备注") {
		t.Fatalf("expected leading '@' remark sanitized, got %q", rows[2][37])
	}

	// 7. DataScope Isolation for Group B restricted viewer
	grpBHdr := createScopedUser(t, env, "viewer_b", []string{"device:list"}, []uint{grpB.ID})

	// List only sees active d2 (not d1 in grpA, not d3 ungrouped)
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices", nil, grpBHdr)
	if rec.Code != 200 {
		t.Fatalf("scoped list failed: %s", rec.Body.String())
	}
	scopedIDs, scopedTotal := extractDeviceIDsFromList(t, res)
	if scopedTotal != 1 || len(scopedIDs) != 1 || scopedIDs[0] != d2.ID {
		t.Fatalf("expected scoped viewer sees only d2 (%d), got %v", d2.ID, scopedIDs)
	}

	// Summary only counts Group B (1 active = d2, 1 disabled = d4, 0 ungrouped, 0 online)
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/summary", nil, grpBHdr)
	sumB := res["data"].(map[string]any)
	if int(sumB["totalActive"].(float64)) != 1 || int(sumB["disabled"].(float64)) != 1 || int(sumB["ungrouped"].(float64)) != 0 || int(sumB["online"].(float64)) != 0 {
		t.Fatalf("unexpected scoped summary for grpB: %+v", sumB)
	}

	// /ids cannot enumerate d1 even if explicitly requested via deviceIds
	rec, res = doJSON(t, env.handler, http.MethodGet, fmt.Sprintf("/api/v1/devices/ids?deviceIds=%d,%d", d1.ID, d2.ID), nil, grpBHdr)
	idsB := res["data"].(map[string]any)["ids"].([]any)
	if len(idsB) != 1 || uint(idsB[0].(float64)) != d2.ID {
		t.Fatalf("scoped /ids leaked unauthorized device: %+v", idsB)
	}

	// /export cannot export d1 even if explicitly requested
	expReqB := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/devices/export?deviceIds=%d,%d", d1.ID, d2.ID), nil)
	expReqB.Header.Set("Authorization", grpBHdr["Authorization"])
	expRecB := httptest.NewRecorder()
	env.handler.ServeHTTP(expRecB, expReqB)
	rowsB, err := csv.NewReader(bytes.NewReader(expRecB.Body.Bytes()[3:])).ReadAll()
	if err != nil || len(rowsB) != 2 || rowsB[1][0] != fmt.Sprintf("%d", d2.ID) {
		t.Fatalf("scoped export leaked unauthorized device: err=%v rows=%v", err, rowsB)
	}
}

func TestBatchUpdateDevicesTagsQuotaSyncAndRBAC(t *testing.T) {
	env := setupBatchTestEnv(t)

	grpA := model.DeviceGroup{Code: "upd-a", Name: "组A"}
	grpB := model.DeviceGroup{Code: "upd-b", Name: "组B"}
	env.st.DB.Create(&grpA)
	env.st.DB.Create(&grpB)

	d1 := model.Device{
		DeviceUUID:   "dev-upd-001",
		Name:         "设备1",
		GroupID:      grpA.ID,
		Status:       1,
		OwnerName:    "原归属人1",
		AgentChannel: "stable",
		DailyQuotaMB: 5,
		AdbdPort:     5555,
		Tags:         "华东,主力",
		Remark:       "原备注1",
	}
	d2 := model.Device{
		DeviceUUID:   "dev-upd-002",
		Name:         "设备2",
		GroupID:      grpA.ID,
		Status:       1,
		OwnerName:    "原归属人2",
		AgentChannel: "beta",
		DailyQuotaMB: 5,
		AdbdPort:     5556,
		Tags:         "直播",
		Remark:       "原备注2",
	}
	d3 := model.Device{
		DeviceUUID: "dev-upd-003",
		Name:       "组B设备",
		GroupID:    grpB.ID,
		Status:     1,
		OwnerName:  "组B负责人",
		Remark:     "组B原备注",
	}
	env.st.DB.Create(&d1)
	env.st.DB.Create(&d2)
	env.st.DB.Create(&d3)

	// Trigger quota exceeded on d1 (8MB > 5MB)
	const mb int64 = 1024 * 1024
	today := time.Now().Format("2006-01-02")
	env.st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           d1.ID,
		Date:               today,
		AgentCellularBytes: 8 * mb,
	})
	env.quotaGuard.InvalidateDevice(d1.ID)
	if blocked, _ := env.quotaGuard.IsBlocked(d1.ID); !blocked {
		t.Fatalf("expected d1 initially blocked by quotaGuard")
	}

	// Connect d1 online to verify immediate heartbeat hot-sync command
	cmdCh, closeD1 := connectMockAgentTunnel(t, env.hub, d1.ID, d1.DeviceUUID)
	defer closeD1()

	// 1. Partial update: ONLY ownerName + quotaBypassMode=today + tagsMode=append; untouched fields MUST stay intact!
	rec, res := doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds":       []uint{d1.ID, d2.ID},
		"ownerName":       "统一新负责人",
		"quotaBypassMode": "today",
		"tagsMode":        "append",
		"tags":            "主力，新标签",
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-update append failed: %s", rec.Body.String())
	}
	updData := res["data"].(map[string]any)
	if int(updData["requested"].(float64)) != 2 || int(updData["updated"].(float64)) != 2 || int(updData["syncedOnline"].(float64)) != 1 {
		t.Fatalf("unexpected batch-update summary: %+v", updData)
	}

	// Verify online d1 received heartbeat command over tunnel
	select {
	case msg := <-cmdCh:
		var payload map[string]any
		_ = json.Unmarshal(msg.Payload, &payload)
		if msg.Type != tunnel.MsgCommand || payload["commandType"] != "heartbeat" {
			t.Fatalf("expected heartbeat trigger command, got type=%s payload=%+v", msg.Type, payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for heartbeat sync command on d1")
	}

	// Verify DB: ownerName & bypass updated, tags appended & deduped, remark/agentChannel/adbdPort UNTOUCHED
	var got1, got2 model.Device
	env.st.DB.First(&got1, d1.ID)
	env.st.DB.First(&got2, d2.ID)
	if got1.OwnerName != "统一新负责人" || got1.QuotaBypassPeriod != today || got1.Tags != "华东,主力,新标签" {
		t.Fatalf("unexpected d1 after append: %+v", got1)
	}
	if got1.Remark != "原备注1" || got1.AgentChannel != "stable" || got1.AdbdPort != 5555 || got1.GroupID != grpA.ID {
		t.Fatalf("untouched fields on d1 were overwritten: %+v", got1)
	}
	if got2.Tags != "直播,主力,新标签" || got2.Remark != "原备注2" || got2.AgentChannel != "beta" || got2.AdbdPort != 5556 {
		t.Fatalf("unexpected d2 after append: %+v", got2)
	}
	if blocked, _ := env.quotaGuard.IsBlocked(d1.ID); blocked {
		t.Fatalf("expected quotaGuard invalidated and unblocked after quotaBypassMode=today")
	}

	// 2. Tags remove mode + quotaBypassMode=clear + heartbeatIntervalMs clamp
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds":           []uint{d1.ID, d2.ID},
		"tagsMode":            "remove",
		"tags":                "主力",
		"quotaBypassMode":     "clear",
		"heartbeatIntervalMs": 10000, // clamped to 30000
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-update remove failed: %s", rec.Body.String())
	}
	env.st.DB.First(&got1, d1.ID)
	env.st.DB.First(&got2, d2.ID)
	if got1.Tags != "华东,新标签" || got2.Tags != "直播,新标签" || got1.HeartbeatIntervalMs != 30000 {
		t.Fatalf("unexpected tags/heartbeat after remove: d1=%q/%d d2=%q", got1.Tags, got1.HeartbeatIntervalMs, got2.Tags)
	}
	if blocked, _ := env.quotaGuard.IsBlocked(d1.ID); !blocked {
		t.Fatalf("expected quotaGuard re-blocked after quotaBypassMode=clear")
	}

	// 3. Tags replace mode + adbdPort + agentChannel
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds":    []uint{d1.ID},
		"tagsMode":     "replace",
		"tags":         "全新A, 全新B",
		"adbdPort":     5566,
		"agentChannel": "manual",
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-update replace failed: %s", rec.Body.String())
	}
	env.st.DB.First(&got1, d1.ID)
	if got1.Tags != "全新A,全新B" || got1.AdbdPort != 5566 || got1.AgentChannel != "manual" {
		t.Fatalf("unexpected d1 after replace: %+v", got1)
	}

	// 4. Validation error when no fields specified
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds": []uint{d1.ID},
	}, env.adminHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 when no fields to update, got %d", rec.Code)
	}

	// 5. DataScope & RBAC isolation: editor scoped to grpA cannot move to grpB (403) and cannot edit d3 in grpB
	editorAHdr := createScopedUser(t, env, "editor_a", []string{"device:list", "device:edit"}, []uint{grpA.ID})
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds": []uint{d1.ID},
		"groupId":   grpB.ID,
	}, editorAHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 moving device to unauthorized groupId, got %d: %s", rec.Code, rec.Body.String())
	}

	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds": []uint{d1.ID, d3.ID},
		"remark":    "组A批量修改",
	}, editorAHdr)
	if rec.Code != 200 || int(res["data"].(map[string]any)["updated"].(float64)) != 1 {
		t.Fatalf("expected only grpA device updated, got %d %s", rec.Code, rec.Body.String())
	}
	var got3 model.Device
	env.st.DB.First(&got3, d3.ID)
	if got3.Remark != "组B原备注" {
		t.Fatalf("unauthorized grpB device remark was modified: %q", got3.Remark)
	}

	// User without device:edit gets 403
	viewerAHdr := createScopedUser(t, env, "viewer_a_noedit", []string{"device:list"}, []uint{grpA.ID})
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds": []uint{d1.ID},
		"remark":    "forbidden",
	}, viewerAHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 for user without device:edit, got %d", rec.Code)
	}
}

func TestBatchLifecycleEnterprisePolicyAndProxyPorts(t *testing.T) {
	env := setupBatchTestEnv(t)

	grpA := model.DeviceGroup{Code: "life-a", Name: "生命周期A"}
	grpB := model.DeviceGroup{Code: "life-b", Name: "生命周期B"}
	env.st.DB.Create(&grpA)
	env.st.DB.Create(&grpB)

	dEntOnline := model.Device{
		DeviceUUID:       "dev-ent-online",
		Name:             "企业在线机",
		GroupID:          grpA.ID,
		Status:           1,
		IsEnterpriseMode: true,
		EnterprisePolicy: `{"disableCamera":true,"keepScreenOn":false}`,
	}
	dEntOffline := model.Device{
		DeviceUUID:       "dev-ent-offline",
		Name:             "企业离线机",
		GroupID:          grpA.ID,
		Status:           1,
		IsEnterpriseMode: true,
		EnterprisePolicy: `{"disableCamera":false}`,
	}
	dStandard := model.Device{
		DeviceUUID:       "dev-std-001",
		Name:             "标准机",
		GroupID:          grpA.ID,
		Status:           1,
		IsEnterpriseMode: false,
	}
	dOtherGroup := model.Device{
		DeviceUUID:       "dev-grp-b",
		Name:             "组B隔离机",
		GroupID:          grpB.ID,
		Status:           1,
		IsEnterpriseMode: true,
	}
	env.st.DB.Create(&dEntOnline)
	env.st.DB.Create(&dEntOffline)
	env.st.DB.Create(&dStandard)
	env.st.DB.Create(&dOtherGroup)

	// Assign proxy ports for dEntOnline, dStandard, and dOtherGroup (dEntOffline has no port)
	env.st.DB.Create(&model.DeviceProxyPort{DeviceID: dEntOnline.ID, Port: 11001, Enabled: true, AuthMode: "inherit"})
	env.st.DB.Create(&model.DeviceProxyPort{DeviceID: dStandard.ID, Port: 11002, Enabled: true, AuthMode: "inherit"})
	env.st.DB.Create(&model.DeviceProxyPort{DeviceID: dOtherGroup.ID, Port: 11003, Enabled: true, AuthMode: "inherit"})

	// Save snapshot & log on dStandard to verify permanent_delete cleanup
	_ = env.snapshots.SaveBytes(dStandard.ID, "webp", 360, 780, []byte("RIFFxxxxWEBP"), 0)
	env.st.DB.Create(&model.DeviceLog{DeviceID: dStandard.ID, Level: "INFO", Tag: "test", Message: "hello", LogTime: time.Now().UTC()})

	// Connect dEntOnline to tunnel
	cmdCh, _ := connectMockAgentTunnel(t, env.hub, dEntOnline.ID, dEntOnline.DeviceUUID)

	// ======================== 1. Batch Enterprise Policy ========================
	rec, res := doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-enterprise-policy", map[string]any{
		"deviceIds": []uint{dEntOnline.ID, dEntOffline.ID, dStandard.ID},
		"policyPatch": map[string]any{
			"disableStatusBar": true,
			"keepScreenOn":     true,
			"disableCamera":    nil, // unchanged!
		},
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-enterprise-policy failed: %s", rec.Body.String())
	}
	polRes := res["data"].(map[string]any)
	if int(polRes["requested"].(float64)) != 3 ||
		int(polRes["updated"].(float64)) != 2 ||
		int(polRes["sentNow"].(float64)) != 1 ||
		int(polRes["queued"].(float64)) != 1 ||
		int(polRes["skippedStandardMode"].(float64)) != 1 {
		t.Fatalf("unexpected batch-enterprise-policy result: %+v", polRes)
	}

	// Check tunnel received apply_enterprise_policy command with merged policy
	select {
	case msg := <-cmdCh:
		var payload map[string]any
		_ = json.Unmarshal(msg.Payload, &payload)
		if msg.Type != tunnel.MsgCommand || payload["commandType"] != "apply_enterprise_policy" {
			t.Fatalf("expected apply_enterprise_policy command, got %+v", payload)
		}
		inner := payload["payload"].(map[string]any)
		if inner["disableCamera"] != true || inner["disableStatusBar"] != true || inner["keepScreenOn"] != true {
			t.Fatalf("expected merged policy preserving disableCamera=true, got %+v", inner)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for apply_enterprise_policy command")
	}

	// Verify DB merged policy on dEntOffline & standard device untouched
	var gotOff, gotStd model.Device
	env.st.DB.First(&gotOff, dEntOffline.ID)
	env.st.DB.First(&gotStd, dStandard.ID)
	var offPol map[string]any
	_ = json.Unmarshal([]byte(gotOff.EnterprisePolicy), &offPol)
	if offPol["disableCamera"] != false || offPol["disableStatusBar"] != true || offPol["keepScreenOn"] != true {
		t.Fatalf("unexpected merged policy on dEntOffline: %+v", offPol)
	}
	if gotStd.EnterprisePolicy != "" {
		t.Fatalf("standard-mode device enterprise_policy should remain empty, got %q", gotStd.EnterprisePolicy)
	}

	// RBAC check on batch-enterprise-policy
	noPolHdr := createScopedUser(t, env, "no_policy_user", []string{"device:list", "device:edit"}, []uint{grpA.ID})
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-enterprise-policy", map[string]any{
		"deviceIds":   []uint{dEntOnline.ID},
		"policyPatch": map[string]bool{"disableStatusBar": false},
	}, noPolHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 without device:enterprise:policy, got %d", rec.Code)
	}

	// ======================== 2. Batch Proxy Ports ========================
	proxyMgrAHdr := createScopedUser(t, env, "proxy_mgr_a", []string{"proxy:manage"}, []uint{grpA.ID})

	// Disable ports across dEntOnline (ok), dEntOffline (no port -> skipped), dOtherGroup (out of scope -> skipped)
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/proxy/ports/batch", map[string]any{
		"deviceIds": []uint{dEntOnline.ID, dEntOffline.ID, dOtherGroup.ID},
		"action":    "disable",
	}, proxyMgrAHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch proxy disable failed: %s", rec.Body.String())
	}
	pRes := res["data"].(map[string]any)
	if int(pRes["requested"].(float64)) != 3 || int(pRes["succeeded"].(float64)) != 1 || int(pRes["skipped"].(float64)) != 2 {
		t.Fatalf("unexpected batch proxy disable result: %+v", pRes)
	}
	var p1, pOther model.DeviceProxyPort
	env.st.DB.Where("device_id = ?", dEntOnline.ID).First(&p1)
	env.st.DB.Where("device_id = ?", dOtherGroup.ID).First(&pOther)
	if p1.Enabled || !pOther.Enabled {
		t.Fatalf("expected p1 disabled and out-of-scope pOther still enabled: p1=%v pOther=%v", p1.Enabled, pOther.Enabled)
	}

	// Re-enable dEntOnline port
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/proxy/ports/batch", map[string]any{
		"deviceIds": []uint{dEntOnline.ID},
		"action":    "enable",
	}, proxyMgrAHdr)
	if rec.Code != 200 || int(res["data"].(map[string]any)["succeeded"].(float64)) != 1 {
		t.Fatalf("batch proxy enable failed: %s", rec.Body.String())
	}
	env.st.DB.Where("device_id = ?", dEntOnline.ID).First(&p1)
	if !p1.Enabled {
		t.Fatalf("expected p1 enabled after batch enable")
	}

	// Release dEntOnline port
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/proxy/ports/batch", map[string]any{
		"deviceIds": []uint{dEntOnline.ID},
		"action":    "release",
	}, proxyMgrAHdr)
	if rec.Code != 200 || int(res["data"].(map[string]any)["succeeded"].(float64)) != 1 {
		t.Fatalf("batch proxy release failed: %s", rec.Body.String())
	}
	var pCnt int64
	env.st.DB.Model(&model.DeviceProxyPort{}).Where("device_id = ?", dEntOnline.ID).Count(&pCnt)
	if pCnt != 0 {
		t.Fatalf("expected dEntOnline port deleted after release, count=%d", pCnt)
	}

	// ======================== 3. Batch Lifecycle ========================
	deleterAHdr := createScopedUser(t, env, "deleter_a", []string{"device:delete"}, []uint{grpA.ID})

	// Disable dEntOnline (disconnects live tunnel!) and try out-of-scope dOtherGroup (skipped!)
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-lifecycle", map[string]any{
		"deviceIds": []uint{dEntOnline.ID, dOtherGroup.ID},
		"action":    "disable",
	}, deleterAHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-lifecycle disable failed: %s", rec.Body.String())
	}
	lRes := res["data"].(map[string]any)
	if int(lRes["requested"].(float64)) != 2 || int(lRes["succeeded"].(float64)) != 1 || int(lRes["skipped"].(float64)) != 1 {
		t.Fatalf("unexpected disable result: %+v", lRes)
	}
	// Verify tunnel was disconnected
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && env.hub.IsDeviceIDOnline(dEntOnline.ID) {
		time.Sleep(20 * time.Millisecond)
	}
	if env.hub.IsDeviceIDOnline(dEntOnline.ID) {
		t.Fatalf("expected dEntOnline tunnel closed after batch disable")
	}
	var gotOn, gotOther model.Device
	env.st.DB.First(&gotOn, dEntOnline.ID)
	env.st.DB.First(&gotOther, dOtherGroup.ID)
	if gotOn.Status != -1 || !gotOn.IsPermanentlyDeleted || gotOther.Status != 1 {
		t.Fatalf("unexpected statuses after disable: gotOn=%d/%v gotOther=%d", gotOn.Status, gotOn.IsPermanentlyDeleted, gotOther.Status)
	}

	// Reactivate dEntOnline
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-lifecycle", map[string]any{
		"deviceIds": []uint{dEntOnline.ID},
		"action":    "reactivate",
	}, deleterAHdr)
	if rec.Code != 200 || int(res["data"].(map[string]any)["succeeded"].(float64)) != 1 {
		t.Fatalf("batch-lifecycle reactivate failed: %s", rec.Body.String())
	}
	env.st.DB.First(&gotOn, dEntOnline.ID)
	if gotOn.Status != 1 || gotOn.IsPermanentlyDeleted {
		t.Fatalf("expected dEntOnline reactivated, got status=%d deleted=%v", gotOn.Status, gotOn.IsPermanentlyDeleted)
	}

	// Permanent delete MUST reject missing or wrong confirmText
	for _, badConfirm := range []string{"", "delete", "YES"} {
		rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-lifecycle", map[string]any{
			"deviceIds":   []uint{dStandard.ID},
			"action":      "permanent_delete",
			"confirmText": badConfirm,
		}, deleterAHdr)
		if rec.Code != 400 {
			t.Fatalf("expected 400 for permanent_delete with confirmText=%q, got %d", badConfirm, rec.Code)
		}
	}
	// Verify dStandard still exists
	var stdCnt int64
	env.st.DB.Model(&model.Device{}).Where("id = ?", dStandard.ID).Count(&stdCnt)
	if stdCnt != 1 {
		t.Fatalf("dStandard should still exist after rejected permanent_delete")
	}

	// Permanent delete WITH confirmText == "DELETE" deletes dStandard + child tables + snapshot, skips dOtherGroup
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-lifecycle", map[string]any{
		"deviceIds":   []uint{dStandard.ID, dOtherGroup.ID},
		"action":      "permanent_delete",
		"confirmText": "DELETE",
	}, deleterAHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("batch-lifecycle permanent_delete failed: %s", rec.Body.String())
	}
	pdRes := res["data"].(map[string]any)
	if int(pdRes["succeeded"].(float64)) != 1 || int(pdRes["skipped"].(float64)) != 1 {
		t.Fatalf("unexpected permanent_delete result: %+v", pdRes)
	}
	env.st.DB.Model(&model.Device{}).Where("id = ?", dStandard.ID).Count(&stdCnt)
	var logCnt, portCnt, otherCnt int64
	env.st.DB.Model(&model.DeviceLog{}).Where("device_id = ?", dStandard.ID).Count(&logCnt)
	env.st.DB.Model(&model.DeviceProxyPort{}).Where("device_id = ?", dStandard.ID).Count(&portCnt)
	env.st.DB.Model(&model.Device{}).Where("id = ?", dOtherGroup.ID).Count(&otherCnt)
	if stdCnt != 0 || logCnt != 0 || portCnt != 0 || otherCnt != 1 {
		t.Fatalf("permanent_delete cleanup check failed: std=%d logs=%d ports=%d other=%d", stdCnt, logCnt, portCnt, otherCnt)
	}
	if _, ok := env.snapshots.GetMeta(dStandard.ID); ok {
		t.Fatalf("expected snapshot deleted on permanent_delete")
	}
}
