package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/app"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func newTestSetupHarness(t *testing.T, mutateCfg func(cfg *config.Config)) (*app.SwitchableHandler, *config.Config, func() *app.Runtime) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "phonemanager.db")
	cfg.Auth.JWTSecret = "setup-test-jwt-secret-0123456789abcdef0123456789"
	cfg.Socks5.Enabled = false
	if mutateCfg != nil {
		mutateCfg(cfg)
	}

	var (
		mu sync.Mutex
		rt *app.Runtime
	)
	switcher := app.NewSwitchableHandler(nil)

	setupSrv := api.NewSetupServer(api.SetupServerDeps{
		Cfg:           cfg,
		BuildInfo:     config.BuildInfo{Version: "2.1.0-test", Commit: "deadbeef", BuildTime: "2026-12-27"},
		BoundHTTPAddr: "0.0.0.0:5000",
		QuickSummary: netdiag.NetworkSummary{
			RecommendedURL:  "http://192.168.10.20:5000",
			RecommendedHost: "192.168.10.20",
			Socks5:          netdiag.Socks5NetworkInfo{EffectiveHost: "192.168.10.20"},
		},
		OnComplete: func(nextCfg *config.Config, st *store.Store) error {
			booted, err := app.Boot(app.BootOptions{
				Cfg:                 nextCfg,
				BuildInfo:           config.BuildInfo{Version: "2.1.0-test", Commit: "deadbeef", BuildTime: "2026-12-27"},
				BoundHTTPAddr:       "0.0.0.0:5000",
				ExistingStore:       st,
				SkipNetworkSummary:  true,
				SkipBackgroundSched: true,
			})
			if err != nil {
				return err
			}
			mu.Lock()
			rt = booted
			mu.Unlock()
			switcher.Swap(booted.Router)
			return nil
		},
	})
	switcher.Swap(setupSrv.Router())

	t.Cleanup(func() {
		mu.Lock()
		active := rt
		mu.Unlock()
		if active != nil {
			active.Shutdown()
		}
	})

	getRT := func() *app.Runtime {
		mu.Lock()
		defer mu.Unlock()
		return rt
	}
	return switcher, cfg, getRT
}

func TestSetupModeEndToEndHotBootAndLockout(t *testing.T) {
	switcher, cfg, getRT := newTestSetupHarness(t, nil)

	// 1. Setup Mode public endpoints
	rec, env := doJSON(t, switcher, http.MethodGet, "/api/v1/system/version", nil, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("version failed in setup mode: %d %s", rec.Code, rec.Body.String())
	}
	ver := env["data"].(map[string]any)
	if ver["setupRequired"] != true || ver["dbDriver"] != "" {
		t.Fatalf("expected setupRequired=true and empty dbDriver in setup mode, got %+v", ver)
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/system/ping", nil, nil)
	if rec.Code != 200 || env["data"].(map[string]any)["pong"] != true {
		t.Fatalf("ping failed in setup mode: %d %s", rec.Code, rec.Body.String())
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/auth/bootstrap-status", nil, nil)
	bs := env["data"].(map[string]any)
	if bs["initialized"] != false || bs["setupRequired"] != true || bs["setupTokenRequired"] != false {
		t.Fatalf("unexpected setup bootstrap-status: %+v", bs)
	}
	if _, leaked := bs["defaultPassword"]; leaked {
		t.Fatalf("defaultPassword leaked in setup mode")
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/setup/status", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("setup/status failed: %d %s", rec.Code, rec.Body.String())
	}
	stData := env["data"].(map[string]any)
	if stData["initialized"] != false || stData["setupRequired"] != true {
		t.Fatalf("unexpected setup/status: %+v", stData)
	}
	if !strings.HasPrefix(stData["suggestedEnrollmentToken"].(string), "PM-") {
		t.Fatalf("expected suggestedEnrollmentToken starting with PM-, got %+v", stData["suggestedEnrollmentToken"])
	}
	if stData["recommendedExternalUrl"] != "http://192.168.10.20:5000" {
		t.Fatalf("unexpected recommendedExternalUrl: %+v", stData["recommendedExternalUrl"])
	}

	// 2. Other /api/* routes return HTTP 503 with setupRequired=true
	for _, path := range []string{"/api/v1/devices", "/api/v1/auth/login", "/api/v1/agent/enroll", "/api/open/v1/devices"} {
		rec, env = doJSON(t, switcher, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusServiceUnavailable || env["code"].(float64) != 503 {
			t.Fatalf("expected 503 for %s in setup mode, got %d %s", path, rec.Code, rec.Body.String())
		}
		d, _ := env["data"].(map[string]any)
		if d == nil || d["setupRequired"] != true {
			t.Fatalf("expected data.setupRequired=true on 503 for %s, got %+v", path, env)
		}
	}

	// Non-/api/ SPA route returns 200 HTML
	spaReq := httptest.NewRequest(http.MethodGet, "/setup", nil)
	spaRec := httptest.NewRecorder()
	switcher.ServeHTTP(spaRec, spaReq)
	if spaRec.Code != 200 || !strings.Contains(spaRec.Body.String(), "PhoneManager") {
		t.Fatalf("expected SPA HTML on /setup, got %d", spaRec.Code)
	}

	// 3. POST /api/v1/setup/test-db on fresh SQLite leaves NO stray .db file
	customSQLite := filepath.Join(cfg.Server.DataDir, "wizard", "pm.db")
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/test-db", map[string]any{
		"database": map[string]any{
			"driver":     "sqlite",
			"sqlitePath": customSQLite,
		},
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("test-db failed: %d %s", rec.Code, rec.Body.String())
	}
	probeData := env["data"].(map[string]any)
	if probeData["connected"] != true || probeData["writable"] != true || probeData["hasExistingSchema"] != false {
		t.Fatalf("unexpected test-db probe result: %+v", probeData)
	}
	if _, err := os.Stat(customSQLite); !os.IsNotExist(err) {
		t.Fatalf("test-db created stray sqlite file: %s", customSQLite)
	}

	// 4. Validation failures on /setup/complete
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"database": map[string]any{"driver": "sqlite", "sqlitePath": customSQLite},
		"admin":    map[string]any{"username": "ab", "password": "StrongPassword123"},
	}, nil)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for 2-char username, got %d", rec.Code)
	}
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"database": map[string]any{"driver": "sqlite", "sqlitePath": customSQLite},
		"admin":    map[string]any{"username": "boss_admin", "password": "short"},
	}, nil)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for short password, got %d", rec.Code)
	}

	// 5. Complete setup -> hot-boot Runtime + atomic swap SwitchableHandler
	socksOff := false
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"database": map[string]any{
			"driver":     "sqlite",
			"sqlitePath": customSQLite,
		},
		"admin": map[string]any{
			"username":    "boss_admin",
			"displayName": "企业超管",
			"password":    "Enterprise#2026!",
			"email":       "boss@corp.example.com",
		},
		"site": map[string]any{
			"externalUrl":     "https://pm.corp.example.com",
			"enrollmentToken": "PM-CORP-INIT-2026",
			"socks5Enabled":   socksOff,
		},
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("setup/complete failed: %d %s", rec.Code, rec.Body.String())
	}
	comp := env["data"].(map[string]any)
	if comp["initialized"] != true || comp["dbDriver"] != "sqlite" || comp["autoLogin"] != true {
		t.Fatalf("unexpected setup/complete response: %+v", comp)
	}
	token, _ := comp["token"].(string)
	if token == "" {
		t.Fatalf("expected auto-login JWT token")
	}
	userObj := comp["user"].(map[string]any)
	if userObj["username"] != "boss_admin" || userObj["isSuperAdmin"] != true || userObj["mustChangePassword"] != false {
		t.Fatalf("unexpected created user profile: %+v", userObj)
	}

	// Verify setup.yaml persisted with auto-derived WebAuthn RPID & RPOrigin
	ps, err := config.LoadPersistedSetup(cfg.Server.DataDir)
	if err != nil || ps == nil || !ps.Initialized {
		t.Fatalf("expected setup.yaml persisted, got (%+v, %v)", ps, err)
	}
	if ps.Auth.RPID != "pm.corp.example.com" || ps.Auth.RPOrigin != "https://pm.corp.example.com" {
		t.Fatalf("expected auto-derived WebAuthn RPID/RPOrigin, got %+v", ps.Auth)
	}
	if ps.Socks5.Enabled == nil || *ps.Socks5.Enabled != false {
		t.Fatalf("expected socks5Enabled=false persisted, got %+v", ps.Socks5)
	}

	// 6. IMMEDIATELY through the EXACT SAME SwitchableHandler, production routes are live!
	hdr := map[string]string{"Authorization": "Bearer " + token}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/system/version", nil, nil)
	verAfter := env["data"].(map[string]any)
	if verAfter["setupRequired"] != false || verAfter["dbDriver"] != "sqlite" {
		t.Fatalf("expected normal mode version after hot-swap, got %+v", verAfter)
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/auth/bootstrap-status", nil, nil)
	bsAfter := env["data"].(map[string]any)
	if bsAfter["initialized"] != true || bsAfter["setupRequired"] != false {
		t.Fatalf("expected normal mode bootstrap-status after hot-swap, got %+v", bsAfter)
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/auth/me", nil, hdr)
	if rec.Code != 200 || env["data"].(map[string]any)["username"] != "boss_admin" {
		t.Fatalf("auth/me with auto-login token failed: %d %s", rec.Code, rec.Body.String())
	}

	rec, _ = doJSON(t, switcher, http.MethodGet, "/api/v1/devices", nil, hdr)
	if rec.Code != 200 {
		t.Fatalf("GET /api/v1/devices after hot-swap failed: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Setup write endpoints are PERMANENTLY LOCKED (403) and status reports initialized=true
	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/setup/status", nil, nil)
	if rec.Code != 200 || env["data"].(map[string]any)["initialized"] != true || env["data"].(map[string]any)["setupRequired"] != false {
		t.Fatalf("unexpected locked setup/status: %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/test-db", map[string]any{}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on locked test-db, got %d", rec.Code)
	}
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on locked complete, got %d", rec.Code)
	}

	// Confirm default admin/admin123 was NEVER created
	rt := getRT()
	var legacyAdminCnt int64
	rt.Store.DB.Model(&model.SysUser{}).Where("username = ?", "admin").Count(&legacyAdminCnt)
	if legacyAdminCnt != 0 {
		t.Fatalf("legacy admin user should not exist after wizard setup")
	}
}

func TestSetupTokenProtectionAndPreconfiguredDB(t *testing.T) {
	switcher, cfg, _ := newTestSetupHarness(t, func(c *config.Config) {
		c.Setup.SetupToken = "TOP-SECRET-SETUP-TOKEN"
		c.Meta.DBConfiguredExplicit = true
		c.Meta.DBSource = "env"
	})

	rec, env := doJSON(t, switcher, http.MethodGet, "/api/v1/auth/bootstrap-status", nil, nil)
	if env["data"].(map[string]any)["setupTokenRequired"] != true {
		t.Fatalf("expected setupTokenRequired=true")
	}

	rec, env = doJSON(t, switcher, http.MethodGet, "/api/v1/setup/status", nil, nil)
	pre := env["data"].(map[string]any)["preconfiguredDb"].(map[string]any)
	if pre["configured"] != true || pre["source"] != "env" || pre["driver"] != "sqlite" {
		t.Fatalf("unexpected preconfiguredDb: %+v", pre)
	}

	// Wrong token -> 403
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/test-db", map[string]any{
		"setupToken": "WRONG-TOKEN",
		"database":   map[string]any{"usePreconfigured": true},
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong setupToken on test-db, got %d", rec.Code)
	}

	// Correct token + usePreconfigured -> 200 connected
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/test-db", map[string]any{
		"setupToken": "TOP-SECRET-SETUP-TOKEN",
		"database":   map[string]any{"usePreconfigured": true},
	}, nil)
	if rec.Code != 200 || env["data"].(map[string]any)["connected"] != true {
		t.Fatalf("expected test-db success with valid token & usePreconfigured, got %d %s", rec.Code, rec.Body.String())
	}

	// Wrong token on complete -> 403
	rec, _ = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"setupToken": "WRONG-TOKEN",
		"database":   map[string]any{"usePreconfigured": true},
		"admin":      map[string]any{"username": "sec_admin", "password": "StrongPassword!2026"},
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong setupToken on complete, got %d", rec.Code)
	}

	// Correct token completes setup using preconfigured DB path
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"setupToken": "TOP-SECRET-SETUP-TOKEN",
		"database":   map[string]any{"usePreconfigured": true},
		"admin":      map[string]any{"username": "sec_admin", "password": "StrongPassword!2026"},
	}, nil)
	if rec.Code != 200 || env["data"].(map[string]any)["autoLogin"] != true {
		t.Fatalf("complete with valid token failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(cfg.Database.DSN); err != nil {
		t.Fatalf("expected preconfigured sqlite file created after complete: %v", err)
	}
}

func TestSetupAdoptExistingUsersMode(t *testing.T) {
	switcher, cfg, _ := newTestSetupHarness(t, nil)

	// Prepare an existing legacy SQLite database with a custom superadmin and a device
	legacyPath := filepath.Join(cfg.Server.DataDir, "legacy_import.db")
	legacyStore, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: legacyPath})
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := legacyStore.SeedInitialSetup(store.SetupSeedOptions{
		AdminUsername:   "legacy_root",
		AdminPassword:   "LegacyPass#2026",
		EnrollmentToken: "PM-LEGACY-TOK-01",
	}); err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}
	legacyStore.DB.Create(&model.Device{DeviceUUID: "legacy-dev-1", Name: "老机1号", GroupID: 1, Status: 1})
	_ = legacyStore.Close()

	// Probe detects existing users & devices
	rec, env := doJSON(t, switcher, http.MethodPost, "/api/v1/setup/test-db", map[string]any{
		"database": map[string]any{"driver": "sqlite", "sqlitePath": legacyPath},
	}, nil)
	probe := env["data"].(map[string]any)
	if probe["hasExistingSchema"] != true || int(probe["existingUsersCount"].(float64)) != 1 || int(probe["existingDevices"].(float64)) != 1 {
		t.Fatalf("expected existing schema detection (1 user, 1 device), got %+v", probe)
	}

	// Complete setup in AdoptExistingUsers mode -> autoLogin MUST be false, no token/user returned
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
		"database":           map[string]any{"driver": "sqlite", "sqlitePath": legacyPath},
		"adoptExistingUsers": true,
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("adopt setup/complete failed: %d %s", rec.Code, rec.Body.String())
	}
	data := env["data"].(map[string]any)
	if data["initialized"] != true || data["autoLogin"] != false {
		t.Fatalf("expected autoLogin=false in adopt mode, got %+v", data)
	}
	if _, hasTok := data["token"]; hasTok {
		t.Fatalf("adopt mode must NOT issue auto-login token, got %+v", data)
	}

	// Original superadmin logs in cleanly through the hot-swapped router
	rec, env = doJSON(t, switcher, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "legacy_root",
		"password": "LegacyPass#2026",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("legacy_root login failed after adopt: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSetupConcurrentDoubleSubmitProtected(t *testing.T) {
	switcher, cfg, _ := newTestSetupHarness(t, nil)
	dbPath := filepath.Join(cfg.Server.DataDir, "race.db")

	const workers = 5
	codes := make(chan int, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			rec, _ := doJSON(t, switcher, http.MethodPost, "/api/v1/setup/complete", map[string]any{
				"database": map[string]any{"driver": "sqlite", "sqlitePath": dbPath},
				"admin":    map[string]any{"username": "race_admin", "password": "RacePassword#2026"},
			}, nil)
			codes <- rec.Code
		}()
	}
	wg.Wait()
	close(codes)

	okCount := 0
	forbiddenCount := 0
	for code := range codes {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusForbidden:
			forbiddenCount++
		default:
			t.Fatalf("unexpected HTTP status in concurrent setup: %d", code)
		}
	}
	if okCount != 1 || forbiddenCount != workers-1 {
		t.Fatalf("expected exactly 1 OK and %d Forbidden, got ok=%d forbidden=%d", workers-1, okCount, forbiddenCount)
	}
}

func TestStartupDetectionHeadlessAndLegacyUpgrade(t *testing.T) {
	// 1. Fresh empty dir -> NeedsSetup=true and zero .db file created
	freshDir := t.TempDir()
	freshCfg := config.Default()
	freshCfg.Server.DataDir = freshDir
	freshCfg.Database.Driver = "sqlite"
	freshCfg.Database.DSN = filepath.Join(freshDir, "phonemanager.db")

	res, err := app.PrepareStartup(context.Background(), freshCfg)
	if err != nil || !res.NeedsSetup || res.Reason != "fresh_deploy" {
		t.Fatalf("expected fresh_deploy needing setup, got (%+v, %v)", res, err)
	}
	if _, err := os.Stat(freshCfg.Database.DSN); !os.IsNotExist(err) {
		t.Fatalf("PrepareStartup created sqlite file in fresh deploy!")
	}

	// 2. Headless auto-init via PM_INIT_ADMIN_USER / PM_INIT_ADMIN_PASSWORD
	headlessDir := t.TempDir()
	hCfg := config.Default()
	hCfg.Server.DataDir = headlessDir
	hCfg.Server.ExternalURL = "https://auto.example.com"
	hCfg.Database.Driver = "sqlite"
	hCfg.Database.DSN = filepath.Join(headlessDir, "headless.db")
	hCfg.Setup.InitAdminUser = "ci_admin"
	hCfg.Setup.InitAdminPassword = "short"

	if _, err := app.PrepareStartup(context.Background(), hCfg); err == nil {
		t.Fatalf("expected error for short headless password")
	}

	hCfg.Setup.InitAdminPassword = "HeadlessStrong#2026"
	hCfg.Setup.InitEnrollmentToken = "PM-HEADLESS-2026"
	res, err = app.PrepareStartup(context.Background(), hCfg)
	if err != nil || res.NeedsSetup || res.Reason != "headless_init" || res.ExistingStore == nil {
		t.Fatalf("expected headless_init success, got (%+v, %v)", res, err)
	}
	_ = res.ExistingStore.Close()

	// Verify setup.yaml written and restart detects setup_file directly
	ps, err := config.LoadPersistedSetup(headlessDir)
	if err != nil || ps == nil || !ps.Initialized || ps.Auth.RPID != "auto.example.com" {
		t.Fatalf("unexpected persisted setup after headless init: (%+v, %v)", ps, err)
	}
	hCfgRestart := config.Default()
	hCfgRestart.Server.DataDir = headlessDir
	hCfgRestart.Database.Driver = "sqlite"
	hCfgRestart.Database.DSN = filepath.Join(headlessDir, "headless.db")
	hCfgRestart.Setup.InitAdminUser = "ci_admin"
	hCfgRestart.Setup.InitAdminPassword = "HeadlessStrong#2026"
	res2, err := app.PrepareStartup(context.Background(), hCfgRestart)
	if err != nil || res2.NeedsSetup || res2.Reason != "setup_file" {
		t.Fatalf("expected setup_file on restart after headless init, got (%+v, %v)", res2, err)
	}

	// 3. Smooth legacy upgrade (existing DB with sys_users > 0 and NO setup.yaml) -> Normal Mode!
	legacyDir := t.TempDir()
	legacyDB := filepath.Join(legacyDir, "phonemanager.db")
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: legacyDB})
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("seed legacy sqlite: %v", err)
	}
	_ = st.Close()

	legacyCfg := config.Default()
	legacyCfg.Server.DataDir = legacyDir
	legacyCfg.Database.Driver = "sqlite"
	legacyCfg.Database.DSN = legacyDB
	res3, err := app.PrepareStartup(context.Background(), legacyCfg)
	if err != nil || res3.NeedsSetup || res3.Reason != "existing_db" {
		t.Fatalf("expected existing_db smooth upgrade, got (%+v, %v)", res3, err)
	}
}
