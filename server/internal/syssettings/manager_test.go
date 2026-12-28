package syssettings_test

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/syssettings"
)

func openTestDB(t *testing.T) (*store.Store, *config.Config, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "settings_test.db")

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, cfg, dir
}

func TestDefaultsAndLegacyAMapKeyMigration(t *testing.T) {
	st, cfg, _ := openTestDB(t)

	// Seed legacy amap.key before initializing Manager
	if err := st.DB.Create(&model.SystemSetting{
		Key:   syssettings.LegacyAMapKey,
		Value: "legacy-rest-key-999",
	}).Error; err != nil {
		t.Fatalf("seed legacy amap.key: %v", err)
	}

	mgr, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	eff := mgr.GetEffective()
	if eff.Site.SiteName != syssettings.DefaultSiteName {
		t.Fatalf("unexpected default siteName: %q", eff.Site.SiteName)
	}
	if eff.Retention.AlertHistoryDays != 90 || eff.Retention.AppEventDays != 90 {
		t.Fatalf("expected 90d defaults for alertHistory/appEvent, got %+v", eff.Retention)
	}
	if eff.Map.AMapRestKey != "legacy-rest-key-999" {
		t.Fatalf("expected migrated legacy amap.key, got %q", eff.Map.AMapRestKey)
	}

	// Verify system.settings.v1 was persisted
	var row model.SystemSetting
	if err := st.DB.Where("key = ?", syssettings.StorageKey).First(&row).Error; err != nil {
		t.Fatalf("expected %s to be persisted after migration: %v", syssettings.StorageKey, err)
	}

	// Verify admin view masks secret and marks overridden
	view := mgr.GetAdminView("http://192.168.1.10:5000", "192.168.1.10", false)
	if !view.Map.HasAMapRestKey || view.Map.HasAMapSecurityJSCode {
		t.Fatalf("unexpected secret flags in admin view: %+v", view.Map)
	}
	meta := view.Meta.Fields["map.amapRestKey"]
	if !meta.Overridden || meta.Source != "default" || meta.Baseline != "" {
		t.Fatalf("unexpected field meta for migrated amapRestKey: %+v", meta)
	}
}

func TestSecretsPreservedOnBlankOrMaskAndExplicitClear(t *testing.T) {
	st, cfg, _ := openTestDB(t)
	cfg.AMap.WebJSKey = "env-web-js-key"
	cfg.AMap.SecurityJSCode = "env-security-code"
	cfg.AMap.Key = "env-rest-key"
	cfg.Meta.SetFieldSource("map.amapWebJsKey", "env:PM_AMAP_WEB_JS_KEY")
	cfg.Meta.SetFieldSource("map.amapSecurityJsCode", "env:PM_AMAP_SECURITY_JS_CODE")
	cfg.Meta.SetFieldSource("map.amapRestKey", "env:PM_AMAP_KEY")

	mgr, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Baseline secret metadata must be desensitized
	initialView := mgr.GetAdminView("", "", false)
	if initialView.Meta.Fields["map.amapSecurityJsCode"].Baseline != syssettings.MaskedBaselineLabel {
		t.Fatalf("expected masked baseline for securityJsCode, got %+v", initialView.Meta.Fields["map.amapSecurityJsCode"])
	}
	if initialView.Meta.Fields["map.amapRestKey"].Baseline != syssettings.MaskedBaselineLabel {
		t.Fatalf("expected masked baseline for restKey, got %+v", initialView.Meta.Fields["map.amapRestKey"])
	}
	if initialView.Meta.Fields["map.amapRestKey"].Source != "env:PM_AMAP_KEY" {
		t.Fatalf("unexpected source: %+v", initialView.Meta.Fields["map.amapRestKey"])
	}

	// Update with blank / mask secret strings must preserve existing secrets
	blank := ""
	mask := syssettings.SecretMask
	newZoom := 11
	if _, _, err := mgr.Update(syssettings.UpdateRequest{
		Map: &syssettings.MapUpdate{
			AMapSecurityJSCode: &blank,
			AMapRestKey:        &mask,
			DefaultZoom:        &newZoom,
		},
	}); err != nil {
		t.Fatalf("update with blank/mask secrets failed: %v", err)
	}

	eff := mgr.GetEffective()
	if eff.Map.AMapSecurityJSCode != "env-security-code" || eff.Map.AMapRestKey != "env-rest-key" {
		t.Fatalf("expected secrets preserved, got sec=%q rest=%q", eff.Map.AMapSecurityJSCode, eff.Map.AMapRestKey)
	}
	if eff.Map.DefaultZoom != 11 {
		t.Fatalf("expected defaultZoom=11, got %d", eff.Map.DefaultZoom)
	}

	// Explicitly overwrite secrets
	dbSec := "db-security-code"
	dbRest := "db-rest-key"
	if _, _, err := mgr.Update(syssettings.UpdateRequest{
		Map: &syssettings.MapUpdate{
			AMapSecurityJSCode: &dbSec,
			AMapRestKey:        &dbRest,
		},
	}); err != nil {
		t.Fatalf("update secrets failed: %v", err)
	}
	eff = mgr.GetEffective()
	if eff.Map.AMapSecurityJSCode != "db-security-code" || eff.Map.AMapRestKey != "db-rest-key" {
		t.Fatalf("expected DB override secrets, got sec=%q rest=%q", eff.Map.AMapSecurityJSCode, eff.Map.AMapRestKey)
	}

	// Explicit clear sets effective value to "" (overriding env baseline!)
	if _, _, err := mgr.Update(syssettings.UpdateRequest{
		Map: &syssettings.MapUpdate{
			ClearAMapSecurityJSCode: true,
			ClearAMapRestKey:        true,
		},
	}); err != nil {
		t.Fatalf("clear secrets failed: %v", err)
	}
	eff = mgr.GetEffective()
	if eff.Map.AMapSecurityJSCode != "" || eff.Map.AMapRestKey != "" {
		t.Fatalf("expected cleared secrets, got sec=%q rest=%q", eff.Map.AMapSecurityJSCode, eff.Map.AMapRestKey)
	}
	clientView := mgr.GetMapClientView()
	if clientView.SecurityProxyEnabled || clientView.HasRestGeocodeKey {
		t.Fatalf("expected proxy & rest geocode disabled after clear: %+v", clientView)
	}

	// Reset map.amapSecurityJsCode restores env baseline
	if _, _, err := mgr.Reset("", []string{"map.amapSecurityJsCode"}); err != nil {
		t.Fatalf("reset key failed: %v", err)
	}
	eff = mgr.GetEffective()
	if eff.Map.AMapSecurityJSCode != "env-security-code" || eff.Map.AMapRestKey != "" {
		t.Fatalf("expected only securityJsCode restored, got sec=%q rest=%q", eff.Map.AMapSecurityJSCode, eff.Map.AMapRestKey)
	}
}

func TestUpdateSyncsSetupYAMLAndTriggersOnChange(t *testing.T) {
	st, cfg, dir := openTestDB(t)

	// Create an existing setup.yaml
	socksEnabled := true
	if err := config.SavePersistedSetup(dir, &config.PersistedSetup{
		Initialized: true,
		Database: config.PersistedDatabase{
			Driver: "sqlite",
			DSN:    cfg.Database.DSN,
		},
		Server: config.PersistedServer{
			ExternalURL: "http://192.168.1.5:5000",
		},
		Auth: config.PersistedAuth{
			RPID:          "192.168.1.5",
			RPOrigin:      "http://192.168.1.5:5000",
			RPDisplayName: "PhoneManager v2",
		},
		Socks5: config.PersistedSocks5{
			Enabled:     &socksEnabled,
			UnifiedAddr: ":1080",
			PublicHost:  "192.168.1.5",
		},
	}); err != nil {
		t.Fatalf("SavePersistedSetup: %v", err)
	}

	mgr, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	var hookMu sync.Mutex
	var hookCalls int
	var lastEff syssettings.EffectiveSettings
	mgr.OnChange(func(eff syssettings.EffectiveSettings) {
		hookMu.Lock()
		hookCalls++
		lastEff = eff
		hookMu.Unlock()
		// Ensure calling GetEffective inside hook never deadlocks
		_ = mgr.GetEffective()
	})

	extURL := "https://pm.corp.example.com/"
	pubHost := "proxy.corp.example.com"
	stickyTTL := 3600
	jwtHours := 168
	rpID := "pm.corp.example.com"
	rpOrigin := "https://pm.corp.example.com/"
	rpDisplay := "Acme Mobile Ops"

	eff, synced, err := mgr.Update(syssettings.UpdateRequest{
		Site: &syssettings.SiteUpdate{
			ExternalURL:            &extURL,
			Socks5PublicHost:       &pubHost,
			Socks5StickyTTLSeconds: &stickyTTL,
		},
		Auth: &syssettings.AuthUpdate{
			JWTExpireHours: &jwtHours,
			RPID:           &rpID,
			RPOrigin:       &rpOrigin,
			RPDisplayName:  &rpDisplay,
		},
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if !synced {
		t.Fatalf("expected setupFileSynced=true when setup.yaml exists")
	}
	if eff.Site.ExternalURL != "https://pm.corp.example.com" || eff.Auth.RPOrigin != "https://pm.corp.example.com" {
		t.Fatalf("expected trailing slashes trimmed: %+v", eff)
	}

	// Verify setup.yaml was atomically updated
	ps, err := config.LoadPersistedSetup(dir)
	if err != nil || ps == nil {
		t.Fatalf("reload setup.yaml: ps=%+v err=%v", ps, err)
	}
	if ps.Server.ExternalURL != "https://pm.corp.example.com" ||
		ps.Socks5.PublicHost != "proxy.corp.example.com" ||
		ps.Socks5.StickyTTLSeconds != 3600 ||
		ps.Auth.RPID != "pm.corp.example.com" ||
		ps.Auth.RPOrigin != "https://pm.corp.example.com" ||
		ps.Auth.RPDisplayName != "Acme Mobile Ops" {
		t.Fatalf("setup.yaml did not sync expected fields: %+v", ps)
	}

	hookMu.Lock()
	if hookCalls != 1 || lastEff.Auth.JWTExpireHours != 168 {
		t.Fatalf("expected OnChange fired once with jwtExpireHours=168, got calls=%d eff=%+v", hookCalls, lastEff.Auth)
	}
	hookMu.Unlock()

	// Verify reload from fresh Manager keeps DB overrides even if config differs
	mgr2, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		t.Fatalf("reload NewManager: %v", err)
	}
	if got := mgr2.GetEffective(); got.Site.ExternalURL != "https://pm.corp.example.com" || got.Auth.JWTExpireHours != 168 {
		t.Fatalf("reloaded manager lost overrides: %+v", got)
	}

	// Reset auth section
	if _, _, err := mgr2.Reset("auth", nil); err != nil {
		t.Fatalf("Reset auth failed: %v", err)
	}
	if got := mgr2.GetEffective(); got.Auth.JWTExpireHours != 72 || got.Site.ExternalURL != "https://pm.corp.example.com" {
		t.Fatalf("expected only auth reset to baseline, got %+v", got)
	}
}

func TestValidationAndConcurrentAccess(t *testing.T) {
	st, cfg, _ := openTestDB(t)
	mgr, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Validation errors must not mutate state
	badJWT := 999
	if _, _, err := mgr.Update(syssettings.UpdateRequest{
		Auth: &syssettings.AuthUpdate{JWTExpireHours: &badJWT},
	}); err == nil {
		t.Fatalf("expected validation error for jwtExpireHours=999")
	}
	badURL := "ftp://invalid"
	if _, _, err := mgr.Update(syssettings.UpdateRequest{
		Site: &syssettings.SiteUpdate{ExternalURL: &badURL},
	}); err == nil {
		t.Fatalf("expected validation error for non-http externalUrl")
	}
	if _, _, err := mgr.Reset("unknown", nil); err == nil {
		t.Fatalf("expected error for unknown reset section")
	}

	// Concurrent reads and writes under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = mgr.GetEffective()
				_ = mgr.GetBootstrapView()
				_ = mgr.GetMapClientView()
				_ = mgr.GetAdminView("", "", false)
				hours := 24 + (idx+j)%48
				_, _, _ = mgr.Update(syssettings.UpdateRequest{
					Auth: &syssettings.AuthUpdate{JWTExpireHours: &hours},
				})
			}
		}(i)
	}
	wg.Wait()
}
