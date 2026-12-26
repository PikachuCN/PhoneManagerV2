package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
)

func setupTestRouter(t *testing.T) (http.Handler, *store.Store) {
	h, st, _ := setupTestRouterWithDir(t)
	return h, st
}

func setupTestRouterWithDir(t *testing.T) (http.Handler, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "api_test.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789abcdef"
	cfg.Socks5.Enabled = false

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("seed: %v", err)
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

	srv := api.NewServer(api.Dependencies{
		Cfg:       cfg,
		BuildInfo: config.BuildInfo{Version: "2.0.0-test", Commit: "abc123", BuildTime: "2026-12-26"},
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
	return srv.Router(), st, dir
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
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
	h.ServeHTTP(rec, req)

	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed
}

func TestEndToEndHTTPAPIContracts(t *testing.T) {
	h, st := setupTestRouter(t)

	// 1. Public version & SPA fallback
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/system/version", nil, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("version check failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	spaReq := httptest.NewRequest(http.MethodGet, "/devices/123", nil)
	spaRec := httptest.NewRecorder()
	h.ServeHTTP(spaRec, spaReq)
	if spaRec.Code != 200 || !strings.Contains(spaRec.Body.String(), "PhoneManager") {
		t.Fatalf("expected embedded SPA fallback HTML, got status=%d", spaRec.Code)
	}

	// 2. Admin login
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("admin login failed: %s", rec.Body.String())
	}
	adminToken := env["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 3. Agent Enroll -> issues one-device-one-secret
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"deviceUuid":       "dev-uuid-100",
		"enrollmentToken":  "PM-DEFAULT-ENROLL-2026",
		"model":            "SM-S928B",
		"imei":             "860000000000100",
		"agentVersionCode": 20000,
		"agentVersionName": "2.0.0",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("agent enroll failed: %s", rec.Body.String())
	}
	enrollData := env["data"].(map[string]any)
	secret, _ := enrollData["deviceSecret"].(string)
	if !strings.HasPrefix(secret, "pms_") {
		t.Fatalf("expected pms_ deviceSecret, got %q", secret)
	}

	// 4. Enterprise QR Provisioning JSON check
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"serverUrl":         "https://pm.example.com",
		"enrollmentToken":   "PM-DEFAULT-ENROLL-2026",
		"downloadUrl":       "https://pm.example.com/api/v1/agent/apk-download/1",
		"signatureChecksum": "abc123checksum",
		"wifiSsid":          "OfficeWiFi",
		"wifiPassword":      "wifi-pass",
	}, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("enterprise qr failed: %s", rec.Body.String())
	}
	qrPayload := env["data"].(map[string]any)["payload"].(map[string]any)
	if qrPayload["android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME"] != "com.mcms.phonemanager.agent/.enterprise.EnterpriseAdminReceiver" {
		t.Fatalf("unexpected enterprise admin component: %+v", qrPayload)
	}
	extras := qrPayload["android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE"].(map[string]any)
	if extras["serverUrl"] != "https://pm.example.com" || extras["enrollmentToken"] != "PM-DEFAULT-ENROLL-2026" {
		t.Fatalf("unexpected adminExtrasBundle: %+v", extras)
	}

	// 5. RBAC + Group DataScope live HTTP check
	grp2 := model.DeviceGroup{Code: "vip", Name: "VIP组"}
	st.DB.Create(&grp2)
	st.DB.Create(&model.Device{DeviceUUID: "dev-vip-1", Name: "VIP手机", GroupID: grp2.ID, Status: 1})

	// Create role scoped only to grp2 with only device:list
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "vip_viewer",
		"name":            "VIP只读",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"device:list"},
		"groupIds":        []uint{grp2.ID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create role failed: %s", rec.Body.String())
	}
	roleID := uint(env["data"].(map[string]any)["id"].(float64))

	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "vip_user",
		"password": "password123",
		"roleIds":  []uint{roleID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create user failed: %s", rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "vip_user",
		"password": "password123",
	}, nil)
	vipToken := env["data"].(map[string]any)["token"].(string)
	vipHdr := map[string]string{"Authorization": "Bearer " + vipToken}

	// vip_user sees ONLY 1 device (dev-vip-1), NOT dev-uuid-100 in default group!
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/devices", nil, vipHdr)
	if rec.Code != 200 {
		t.Fatalf("vip list devices failed: %s", rec.Body.String())
	}
	pageData := env["data"].(map[string]any)
	if int(pageData["total"].(float64)) != 1 {
		t.Fatalf("expected vip_user sees 1 device, got %v", pageData["total"])
	}

	// vip_user attempting ota:push must get 403 Forbidden
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/push", map[string]any{"releaseId": 1}, vipHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 Forbidden for vip_user on ota/push, got %d", rec.Code)
	}

	// Verify cross-group DataScope on AlertHistory ack and EnrollmentToken get/update/delete
	var defGrp model.DeviceGroup
	st.DB.Where("code = ?", "default").First(&defGrp)
	otherAlert := model.AlertHistory{RuleName: "test", RuleType: "LowBattery", DeviceID: 1, GroupID: defGrp.ID, Level: "warning", Message: "low"}
	st.DB.Create(&otherAlert)
	otherTok := model.EnrollmentToken{Name: "default-group-tok", Token: "PM-OTHER-GROUP-TOK", GroupID: defGrp.ID, Enabled: true}
	st.DB.Create(&otherTok)

	// Grant alert:manage and device:usb:provision to vip_viewer role, still scoped ONLY to grp2
	st.DB.Create(&model.SysRolePermission{RoleID: roleID, PermissionCode: "alert:manage"})
	st.DB.Create(&model.SysRolePermission{RoleID: roleID, PermissionCode: "device:usb:provision"})

	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/alerts/history/1/ack", nil, vipHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 Forbidden for cross-group alert ack, got %d: %s", rec.Code, rec.Body.String())
	}
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/enrollment-tokens/1", nil, vipHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 Forbidden for cross-group enrollment token GET, got %d: %s", rec.Code, rec.Body.String())
	}
	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/enrollment-tokens/1", map[string]any{"name": "hijack"}, vipHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 Forbidden for cross-group enrollment token PUT, got %d: %s", rec.Code, rec.Body.String())
	}
	rec, _ = doJSON(t, h, http.MethodDelete, "/api/v1/enrollment-tokens/1", nil, vipHdr)
	if rec.Code != 403 {
		t.Fatalf("expected 403 Forbidden for cross-group enrollment token DELETE, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. OpenAPI Key issuance + /api/open/v1/devices auth check
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/openapi-keys", map[string]any{
		"name":        "MCMS-Key",
		"permissions": []string{"openapi:device:list", "openapi:proxy:list"},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create openapi key failed: %s", rec.Body.String())
	}
	ak := env["data"].(map[string]any)["accessKey"].(string)
	sk := env["data"].(map[string]any)["secretKey"].(string)

	rec, env = doJSON(t, h, http.MethodGet, "/api/open/v1/devices", nil, map[string]string{
		"X-Access-Key": ak,
		"X-Secret-Key": sk,
	})
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("openapi devices failed: %d %s", rec.Code, rec.Body.String())
	}

	// Invalid secret rejected with 401
	rec, _ = doJSON(t, h, http.MethodGet, "/api/open/v1/devices", nil, map[string]string{
		"X-Access-Key": ak,
		"X-Secret-Key": "wrong_secret",
	})
	if rec.Code != 401 {
		t.Fatalf("expected 401 on wrong openapi secret, got %d", rec.Code)
	}
}
