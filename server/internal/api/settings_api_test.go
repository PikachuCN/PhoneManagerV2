package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/app"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func bootTestRuntimeForSettings(t *testing.T, mutateCfg func(*config.Config)) (*app.Runtime, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "runtime_settings.db")
	cfg.Auth.JWTSecret = "settings-test-jwt-secret-0123456789abcdef0123456789"
	cfg.Socks5.Enabled = false
	if mutateCfg != nil {
		mutateCfg(cfg)
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := st.Seed(); err != nil {
		_ = st.Close()
		t.Fatalf("seed db: %v", err)
	}

	rt, err := app.Boot(app.BootOptions{
		Cfg:                 cfg,
		BuildInfo:           config.BuildInfo{Version: "2.1.0-test", Commit: "deadbeef", BuildTime: "2026-12-28"},
		ExistingStore:       st,
		SkipNetworkSummary:  true,
		SkipBackgroundSched: true,
	})
	if err != nil {
		_ = st.Close()
		t.Fatalf("app.Boot: %v", err)
	}
	t.Cleanup(func() { rt.Shutdown() })
	return rt, dir
}

func loginAsUser(t *testing.T, h http.Handler, username, password string) string {
	t.Helper()
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("login %s failed: status=%d body=%s", username, rec.Code, rec.Body.String())
	}
	return env["data"].(map[string]any)["token"].(string)
}

func createUserWithPerms(t *testing.T, st *store.Store, username, password, roleCode string, permCodes []string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	role := model.SysRole{
		Code:      roleCode,
		Name:      roleCode,
		DataScope: "all",
		Status:    1,
	}
	if err := st.DB.Create(&role).Error; err != nil {
		t.Fatalf("create role: %v", err)
	}
	for _, code := range permCodes {
		if err := st.DB.Create(&model.SysRolePermission{RoleID: role.ID, PermissionCode: code}).Error; err != nil {
			t.Fatalf("create role perm: %v", err)
		}
	}
	user := model.SysUser{
		Username:     username,
		PasswordHash: hash,
		DisplayName:  username,
		Status:       1,
		IsSuperAdmin: false,
	}
	if err := st.DB.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.DB.Create(&model.SysUserRole{UserID: user.ID, RoleID: role.ID}).Error; err != nil {
		t.Fatalf("bind user role: %v", err)
	}
}

func TestSystemSettingsRBACAndDesensitization(t *testing.T) {
	rt, _ := bootTestRuntimeForSettings(t, func(c *config.Config) {
		c.AMap.WebJSKey = "base-web-js-key"
		c.AMap.SecurityJSCode = "SUPER_SECRET_BASE_JSCODE"
		c.AMap.Key = "SUPER_SECRET_BASE_RESTKEY"
		c.Meta.SetFieldSource("map.amapWebJsKey", "env:PM_AMAP_WEB_JS_KEY")
		c.Meta.SetFieldSource("map.amapSecurityJsCode", "env:PM_AMAP_SECURITY_JS_CODE")
		c.Meta.SetFieldSource("map.amapRestKey", "env:PM_AMAP_KEY")
	})
	h := rt.Router

	// 1. Seed non-admin users: device viewer (only device:list) and backup manager (only backup:manage)
	createUserWithPerms(t, rt.Store, "mapviewer", "viewer12345", "role_map_viewer", []string{"device:list"})
	createUserWithPerms(t, rt.Store, "backupops", "backup12345", "role_backup_ops", []string{"backup:manage"})

	adminToken := loginAsUser(t, h, "admin", "admin123")
	viewerToken := loginAsUser(t, h, "mapviewer", "viewer12345")
	backupToken := loginAsUser(t, h, "backupops", "backup12345")

	adminAuth := map[string]string{"Authorization": "Bearer " + adminToken}
	viewerAuth := map[string]string{"Authorization": "Bearer " + viewerToken}
	backupAuth := map[string]string{"Authorization": "Bearer " + backupToken}

	// 2. Device viewer CANNOT access /system/settings* endpoints (403)
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/system/settings", nil},
		{http.MethodPut, "/api/v1/system/settings", map[string]any{"site": map[string]any{"siteName": "Hack"}}},
		{http.MethodPost, "/api/v1/system/settings/reset", map[string]any{"section": "site"}},
		{http.MethodPost, "/api/v1/system/settings/test-amap", map[string]any{}},
		{http.MethodPost, "/api/v1/system/settings/run-retention", map[string]any{}},
	} {
		rec, _ := doJSON(t, h, tc.method, tc.path, tc.body, viewerAuth)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s expected 403, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Device viewer CAN read /system/map-config and MUST NOT receive any plaintext secret
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/system/map-config", nil, viewerAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("viewer map-config failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	if strings.Contains(rawBody, "SUPER_SECRET_BASE_JSCODE") || strings.Contains(rawBody, "SUPER_SECRET_BASE_RESTKEY") {
		t.Fatalf("map-config leaked plaintext secrets: %s", rawBody)
	}
	mc := env["data"].(map[string]any)
	if mc["amapWebJsKey"] != "base-web-js-key" || mc["securityProxyEnabled"] != true || mc["securityServiceHostPath"] != "/api/v1/amap/_AMapService" || mc["hasRestGeocodeKey"] != true {
		t.Fatalf("unexpected map-config payload: %+v", mc)
	}

	// 4. Backup manager CAN run retention cleanup but CANNOT read system settings
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/system/settings", nil, backupAuth)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("backupops GET settings expected 403, got %d", rec.Code)
	}
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/run-retention", map[string]any{}, backupAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("backupops run-retention expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Superadmin GET /api/v1/system/settings must desensitize secrets & baselines
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/system/settings", nil, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("admin GET settings failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	adminRaw := rec.Body.String()
	if strings.Contains(adminRaw, "SUPER_SECRET_BASE_JSCODE") || strings.Contains(adminRaw, "SUPER_SECRET_BASE_RESTKEY") {
		t.Fatalf("GET settings leaked plaintext secrets: %s", adminRaw)
	}
	data := env["data"].(map[string]any)
	mapSec := data["map"].(map[string]any)
	if mapSec["hasAmapSecurityJsCode"] != true || mapSec["hasAmapRestKey"] != true {
		t.Fatalf("expected secret presence flags true, got %+v", mapSec)
	}
	fields := data["meta"].(map[string]any)["fields"].(map[string]any)
	secMeta := fields["map.amapSecurityJsCode"].(map[string]any)
	if secMeta["baseline"] != "已配置(已脱敏)" || secMeta["source"] != "env:PM_AMAP_SECURITY_JS_CODE" {
		t.Fatalf("unexpected securityJsCode field meta: %+v", secMeta)
	}

	// 6. Verify blank / masked secret update preserves secrets, and explicit clear wipes them
	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"map": map[string]any{
			"amapSecurityJsCode": "",
			"amapRestKey":        "********",
			"defaultZoom":        12,
		},
	}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings failed: %d %s", rec.Code, rec.Body.String())
	}
	mapSec = env["data"].(map[string]any)["map"].(map[string]any)
	if mapSec["hasAmapSecurityJsCode"] != true || mapSec["hasAmapRestKey"] != true || mapSec["defaultZoom"].(float64) != 12 {
		t.Fatalf("expected secrets preserved and zoom=12, got %+v", mapSec)
	}

	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"map": map[string]any{
			"clearAmapSecurityJsCode": true,
		},
	}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear securityJsCode failed: %d %s", rec.Code, rec.Body.String())
	}
	mapSec = env["data"].(map[string]any)["map"].(map[string]any)
	if mapSec["hasAmapSecurityJsCode"] != false || mapSec["hasAmapRestKey"] != true {
		t.Fatalf("expected securityJsCode cleared and restKey intact, got %+v", mapSec)
	}

	// 7. Reset map section restores env baselines
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/reset", map[string]any{
		"section": "map",
	}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset map failed: %d %s", rec.Code, rec.Body.String())
	}
	mapSec = env["data"].(map[string]any)["map"].(map[string]any)
	if mapSec["hasAmapSecurityJsCode"] != true || mapSec["defaultZoom"].(float64) != 5 {
		t.Fatalf("expected map restored to baseline, got %+v", mapSec)
	}
}

func TestSystemSettingsHotReloadAndRetentionAndGeocode(t *testing.T) {
	rt, _ := bootTestRuntimeForSettings(t, nil)
	h := rt.Router
	adminToken := loginAsUser(t, h, "admin", "admin123")
	adminAuth := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Hot-update Site + Auth settings
	rec, env := doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"site": map[string]any{
			"siteName":               "企业手机运维中枢",
			"siteSubtitle":           "自定义副标题",
			"siteFooter":             "Acme Corp Mobile Ops",
			"loginShowApkDownload":   false,
			"externalUrl":            "https://ops.acme.example.com/",
			"socks5PublicHost":       "socks.acme.example.com",
			"socks5StickyTtlSeconds": 3600,
		},
		"auth": map[string]any{
			"jwtExpireHours": 120,
			"rpId":           "ops.acme.example.com",
			"rpOrigin":       "https://ops.acme.example.com",
			"rpDisplayName":  "Acme Passkey Hub",
		},
	}, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("PUT settings failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify bootstrap-status & version expose updated branding immediately
	for _, ep := range []string{"/api/v1/auth/bootstrap-status", "/api/v1/system/version"} {
		r2, e2 := doJSON(t, h, http.MethodGet, ep, nil, nil)
		if r2.Code != http.StatusOK {
			t.Fatalf("%s failed: %d", ep, r2.Code)
		}
		d := e2["data"].(map[string]any)
		if d["siteName"] != "企业手机运维中枢" || d["siteSubtitle"] != "自定义副标题" || d["siteFooter"] != "Acme Corp Mobile Ops" || d["loginShowApkDownload"] != false {
			t.Fatalf("%s did not reflect branding updates: %+v", ep, d)
		}
	}

	// Verify JWT expire hours hot-reloaded
	if rt.JWT.ExpireHours() != 120 {
		t.Fatalf("expected jwt ExpireHours=120, got %d", rt.JWT.ExpireHours())
	}
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-login failed: %d", rec.Code)
	}
	expStr := env["data"].(map[string]any)["expiresAt"].(string)
	expTime, err := time.Parse(time.RFC3339Nano, expStr)
	if err != nil {
		t.Fatalf("parse expiresAt %q: %v", expStr, err)
	}
	if hours := time.Until(expTime).Hours(); hours < 118 || hours > 121 {
		t.Fatalf("expected hot-reloaded JWT expiry ~120h, got %.2fh", hours)
	}

	// Verify Passkey service hot-reloaded with new RPID & RPDisplayName
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/passkeys/register/begin", nil, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("passkey register begin failed: %d %s", rec.Code, rec.Body.String())
	}
	rpObj := env["data"].(map[string]any)["options"].(map[string]any)["publicKey"].(map[string]any)["rp"].(map[string]any)
	if rpObj["id"] != "ops.acme.example.com" || rpObj["name"] != "Acme Passkey Hub" {
		t.Fatalf("expected hot-reloaded passkey RP, got %+v", rpObj)
	}

	// Verify SOCKS5 sticky TTL and public host hot-reloaded
	if rt.SocksSrv.DefaultStickyTTL() != 3600*time.Second {
		t.Fatalf("expected socks5 sticky TTL 3600s, got %v", rt.SocksSrv.DefaultStickyTTL())
	}
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/proxy/overview", nil, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy overview failed: %d", rec.Code)
	}
	if env["data"].(map[string]any)["publicHost"] != "socks.acme.example.com" {
		t.Fatalf("expected hot-reloaded socks5 publicHost, got %+v", env["data"].(map[string]any)["publicHost"])
	}

	// Verify ExternalURL hot-reloaded into Enterprise QR generation
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
	}, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("enterprise-qr failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "https://ops.acme.example.com") {
		t.Fatalf("expected enterprise-qr to reflect hot-reloaded externalUrl, got %s", rec.Body.String())
	}

	// 2. Verify Retention cleanup now deletes old rows (including AlertHistory & DeviceAppEvent) while keeping recent ones
	oldTime := time.Now().UTC().AddDate(0, 0, -120)
	recentTime := time.Now().UTC().AddDate(0, 0, -2)
	rt.Store.DB.Create(&model.AlertHistory{RuleName: "old", RuleType: "DeviceOffline", Level: "warning", Message: "old", CreatedAt: oldTime})
	rt.Store.DB.Create(&model.AlertHistory{RuleName: "new", RuleType: "DeviceOffline", Level: "warning", Message: "new", CreatedAt: recentTime})
	rt.Store.DB.Create(&model.DeviceAppEvent{DeviceID: 1, PackageName: "com.old", EventType: "installed", EventTime: oldTime})
	rt.Store.DB.Create(&model.DeviceAppEvent{DeviceID: 1, PackageName: "com.new", EventType: "installed", EventTime: recentTime})
	rt.Store.DB.Create(&model.DeviceStatusSnapshot{DeviceID: 1, BatteryLevel: 50, ReportTime: oldTime})
	rt.Store.DB.Create(&model.DeviceStatusSnapshot{DeviceID: 1, BatteryLevel: 80, ReportTime: recentTime})

	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"retention": map[string]any{
			"statusHistoryDays": 30,
			"alertHistoryDays":  30,
			"appEventDays":      30,
		},
	}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("update retention settings failed: %d", rec.Code)
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/run-retention", map[string]any{}, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("run-retention failed: %d %s", rec.Code, rec.Body.String())
	}
	stats := env["data"].(map[string]any)
	if stats["alertHistories"].(float64) != 1 || stats["appEvents"].(float64) != 1 || stats["statusSnapshots"].(float64) != 1 {
		t.Fatalf("expected 1 deleted row each for alertHistories/appEvents/statusSnapshots, got %+v", stats)
	}
	var remAlerts, remEvents int64
	rt.Store.DB.Model(&model.AlertHistory{}).Count(&remAlerts)
	rt.Store.DB.Model(&model.DeviceAppEvent{}).Count(&remEvents)
	if remAlerts != 1 || remEvents != 1 {
		t.Fatalf("expected 1 recent alert and 1 recent app event preserved, got alerts=%d events=%d", remAlerts, remEvents)
	}

	// 3. Verify AMap reverse geocode test endpoint with mocked upstream (including Beijing city=[] edge case)
	mockAMap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/geocode/regeo" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("key") == "GOOD_REST_KEY" {
			_, _ = w.Write([]byte(`{"status":"1","info":"OK","infocode":"10000","regeocode":{"formatted_address":"北京市东城区东华门街道天安门","addressComponent":{"province":"北京市","city":[],"district":"东城区"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"0","info":"INVALID_USER_KEY","infocode":"10001"}`))
	}))
	t.Cleanup(mockAMap.Close)
	rt.Geocoder.SetAPIBase(mockAMap.URL)

	// Without key -> 400
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/test-amap", map[string]any{}, adminAuth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when no rest key configured, got %d", rec.Code)
	}

	// With valid override key -> ok=true & structured address
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/test-amap", map[string]any{
		"amapRestKey": "GOOD_REST_KEY",
		"lng":         116.397428,
		"lat":         39.90923,
	}, adminAuth)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("test-amap valid key failed: %d %s", rec.Code, rec.Body.String())
	}
	res := env["data"].(map[string]any)
	if res["ok"] != true || res["province"] != "北京市" || res["city"] != "" || res["district"] != "东城区" || !strings.Contains(res["formattedAddress"].(string), "天安门") {
		t.Fatalf("unexpected test-amap result: %+v", res)
	}

	// With invalid override key -> ok=false with INVALID_USER_KEY details
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/test-amap", map[string]any{
		"amapRestKey": "BAD_REST_KEY",
	}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("test-amap invalid key expected 200 envelope with ok=false, got %d %s", rec.Code, rec.Body.String())
	}
	res = env["data"].(map[string]any)
	if res["ok"] != false || !strings.Contains(res["error"].(string), "INVALID_USER_KEY") {
		t.Fatalf("expected ok=false with INVALID_USER_KEY error, got %+v", res)
	}

	// Regression: upstream transport failure MUST NOT leak saved amapRestKey in response error
	const savedSecretRestKey = "SAVED_SECRET_AMAP_REST_KEY_998877"
	putKeyRec, _ := doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"map": map[string]any{
			"amapRestKey": savedSecretRestKey,
		},
	}, adminAuth)
	if putKeyRec.Code != http.StatusOK {
		t.Fatalf("save amapRestKey failed: %d %s", putKeyRec.Code, putKeyRec.Body.String())
	}
	rt.Geocoder.SetAPIBase("http://127.0.0.1:1")
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/settings/test-amap", map[string]any{}, adminAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("test-amap dead upstream expected 200 envelope with ok=false, got %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), savedSecretRestKey) {
		t.Fatalf("test-amap error response leaked saved amapRestKey: %s", rec.Body.String())
	}
	res = env["data"].(map[string]any)
	if res["ok"] != false || strings.TrimSpace(res["error"].(string)) == "" {
		t.Fatalf("expected ok=false with sanitized error message, got %+v", res)
	}
}

func TestAMapSecurityProxyRoutingAndHardening(t *testing.T) {
	rt, _ := bootTestRuntimeForSettings(t, nil)
	h := rt.Router
	adminToken := loginAsUser(t, h, "admin", "admin123")
	adminAuth := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Before configuration, proxy returns 503 Service Unavailable
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/amap/_AMapService/v3/geocode/regeo?key=any", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when proxy unconfigured, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Configure WebJSKey and SecurityJSCode via settings API
	const webKey = "WEB_JS_KEY_PROD_001"
	const secCode = "TOP_SECRET_JSCODE_987654"
	putRec, _ := doJSON(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"map": map[string]any{
			"amapWebJsKey":       webKey,
			"amapSecurityJsCode": secCode,
		},
	}, adminAuth)
	if putRec.Code != http.StatusOK {
		t.Fatalf("configure amap keys failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// 3. Spin up 3 mock upstreams matching webapi / fmap01 / restapi tiers
	var upstreamHits atomic.Int64
	makeUpstream := func(tier string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Mock-Tier", tier)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tier":    tier,
				"path":    r.URL.Path,
				"key":     r.URL.Query().Get("key"),
				"jscode":  r.URL.Query().Get("jscode"),
				"jscores": r.URL.Query()["jscode"],
				"extra":   r.URL.Query().Get("location"),
			})
		}))
	}
	webapiSrv := makeUpstream("webapi")
	fmapSrv := makeUpstream("fmap01")
	restSrv := makeUpstream("restapi")
	t.Cleanup(func() {
		webapiSrv.Close()
		fmapSrv.Close()
		restSrv.Close()
	})

	rt.Server.SetAMapProxyUpstreamResolver(func(proxyPath string) (string, bool) {
		switch {
		case strings.HasPrefix(proxyPath, "/v4/map/styles"):
			return webapiSrv.URL, true
		case strings.HasPrefix(proxyPath, "/v3/vectormap"):
			return fmapSrv.URL, true
		case strings.HasPrefix(proxyPath, "/v3/"),
			strings.HasPrefix(proxyPath, "/v4/"),
			strings.HasPrefix(proxyPath, "/v5/"):
			return restSrv.URL, true
		default:
			return "", false
		}
	})

	// 4. Verify routing across all 3 tiers + stripping attacker jscode + alias /_AMapService/*
	cases := []struct {
		urlPath      string
		expectedTier string
	}{
		{"/api/v1/amap/_AMapService/v4/map/styles?key=" + webKey + "&jscode=ATTACKER_CODE&JSCODE=EVIL2", "webapi"},
		{"/_AMapService/v3/vectormap?key=" + webKey + "&jscode=SPOOFED", "fmap01"},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo?key=" + webKey + "&location=116.39,39.90", "restapi"},
		{"/api/v1/amap/_AMapService/v5/direction/driving?key=" + webKey, "restapi"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.urlPath, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("proxy %s expected 200, got %d body=%s", tc.urlPath, rec.Code, rec.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode proxy response: %v", err)
		}
		if payload["tier"] != tc.expectedTier {
			t.Fatalf("proxy %s routed to %v, want %s", tc.urlPath, payload["tier"], tc.expectedTier)
		}
		if payload["jscode"] != secCode {
			t.Fatalf("proxy %s injected jscode=%v, want %q", tc.urlPath, payload["jscode"], secCode)
		}
		if list, ok := payload["jscores"].([]any); !ok || len(list) != 1 {
			t.Fatalf("proxy %s expected single jscode param (client jscode stripped), got %v", tc.urlPath, payload["jscores"])
		}
	}

	// 5. Reject mismatched key, polluted duplicate key, case-smuggled KEY, disallowed paths, and %3f/%23/%2f path smuggling
	hitsBeforeBad := upstreamHits.Load()
	for _, bad := range []struct {
		urlPath    string
		wantStatus int
	}{
		{"/api/v1/amap/_AMapService/v3/geocode/regeo?key=WRONG_KEY", http.StatusForbidden},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo?key=" + webKey + "&key=WRONG_KEY", http.StatusForbidden},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo?KEY=WRONG_KEY", http.StatusForbidden},
		{"/api/v1/amap/_AMapService/v1/unknown/path?key=" + webKey, http.StatusForbidden},
		{"/api/v1/amap/_AMapService/admin/secret?key=" + webKey, http.StatusForbidden},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo%3fkey=ATTACKER_KEY%26jscode=EVIL%23", http.StatusBadRequest},
		{"/_AMapService/v3/geocode/regeo%3fkey=ATTACKER_KEY%26jscode=EVIL%23", http.StatusBadRequest},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo%23frag?key=" + webKey, http.StatusBadRequest},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo%253fkey=EVIL?key=" + webKey, http.StatusBadRequest},
		{"/api/v1/amap/_AMapService/v3/geocode/regeo%2f..%2fadmin?key=" + webKey, http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, bad.urlPath, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != bad.wantStatus {
			t.Fatalf("bad proxy req %s expected %d, got %d body=%s", bad.urlPath, bad.wantStatus, rec.Code, rec.Body.String())
		}
	}
	if upstreamHits.Load() != hitsBeforeBad {
		t.Fatalf("rejected malicious proxy requests unexpectedly hit upstream: before=%d after=%d", hitsBeforeBad, upstreamHits.Load())
	}

	// 6. Verify upstream transport failure returns 502 and NEVER leaks secCode in error body
	rt.Server.SetAMapProxyUpstreamResolver(func(proxyPath string) (string, bool) {
		return "http://127.0.0.1:1", true
	})
	failRec := httptest.NewRecorder()
	failReq := httptest.NewRequest(http.MethodGet, "/api/v1/amap/_AMapService/v3/geocode/regeo?key="+webKey, nil)
	h.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on dead upstream, got %d body=%s", failRec.Code, failRec.Body.String())
	}
	if strings.Contains(failRec.Body.String(), secCode) {
		t.Fatalf("502 error body leaked securityJsCode: %s", failRec.Body.String())
	}
}

// Keep reference to api package explicit so compiler validates exported test helpers.
var _ *api.Server
