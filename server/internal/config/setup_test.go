package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/config"
)

func TestPersistedSetupSaveLoadAndOverwrite(t *testing.T) {
	dir := t.TempDir()

	// Missing setup.yaml -> (nil, nil)
	loaded, err := config.LoadPersistedSetup(dir)
	if err != nil || loaded != nil {
		t.Fatalf("expected (nil, nil) for missing setup.yaml, got (%+v, %v)", loaded, err)
	}

	socksDisabled := false
	ps := &config.PersistedSetup{
		Initialized: true,
		Database: config.PersistedDatabase{
			Driver:       "postgres",
			DSN:          "postgres://pm:secret@pg:5432/pm?sslmode=disable",
			MaxOpenConns: 40,
			MaxIdleConns: 10,
		},
		Server: config.PersistedServer{
			ExternalURL: "https://pm.example.com/",
		},
		Auth: config.PersistedAuth{
			RPID:          "pm.example.com",
			RPOrigin:      "https://pm.example.com/",
			RPDisplayName: "Acme PhoneManager",
		},
		Socks5: config.PersistedSocks5{
			Enabled:     &socksDisabled,
			UnifiedAddr: ":1088",
			PublicHost:  "203.0.113.10",
		},
	}

	if err := config.SavePersistedSetup(dir, ps); err != nil {
		t.Fatalf("SavePersistedSetup failed: %v", err)
	}

	got, err := config.LoadPersistedSetup(dir)
	if err != nil || got == nil {
		t.Fatalf("LoadPersistedSetup failed: got=%+v err=%v", got, err)
	}
	if !got.Initialized || got.InitializedAt == "" {
		t.Fatalf("expected initialized=true with timestamp, got %+v", got)
	}
	if got.Database.Driver != "postgres" || got.Database.MaxOpenConns != 40 {
		t.Fatalf("unexpected database section: %+v", got.Database)
	}
	if got.Server.ExternalURL != "https://pm.example.com" {
		t.Fatalf("expected trimmed externalUrl, got %q", got.Server.ExternalURL)
	}
	if got.Auth.RPOrigin != "https://pm.example.com" || got.Auth.RPDisplayName != "Acme PhoneManager" {
		t.Fatalf("unexpected auth section: %+v", got.Auth)
	}
	if got.Socks5.Enabled == nil || *got.Socks5.Enabled != false || got.Socks5.UnifiedAddr != ":1088" {
		t.Fatalf("expected socks5.enabled=false preserved, got %+v", got.Socks5)
	}

	// Overwrite atomically and confirm no temp files remain
	socksEnabled := true
	ps.Socks5.Enabled = &socksEnabled
	if err := config.SavePersistedSetup(dir, ps); err != nil {
		t.Fatalf("overwrite SavePersistedSetup failed: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("found leftover temp file: %s", e.Name())
		}
	}
}

func TestConfigLoadPrecedenceAndEmptyEnvPreservation(t *testing.T) {
	dir := t.TempDir()

	// Write a config.yaml with base settings
	cfgFile := filepath.Join(dir, "config.yaml")
	yamlBody := `
server:
  httpAddr: ":5001"
  externalUrl: "http://from-config-yaml:5001"
  dataDir: "` + filepath.ToSlash(dir) + `"
database:
  driver: "sqlite"
  dsn: "` + filepath.ToSlash(filepath.Join(dir, "from-config.db")) + `"
auth:
  rpId: "config.local"
  rpOrigin: "http://config.local:5001"
socks5:
  enabled: true
  unifiedAddr: ":1081"
`
	if err := os.WriteFile(cfgFile, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	// Write setup.yaml overriding config.yaml
	socksFalse := false
	err := config.SavePersistedSetup(dir, &config.PersistedSetup{
		Initialized: true,
		Database: config.PersistedDatabase{
			Driver: "postgres",
			DSN:    "postgres://pm:pass@db:5432/pm?sslmode=disable",
		},
		Server: config.PersistedServer{
			ExternalURL: "https://from-setup.example.com",
		},
		Auth: config.PersistedAuth{
			RPID:     "from-setup.example.com",
			RPOrigin: "https://from-setup.example.com",
		},
		Socks5: config.PersistedSocks5{
			Enabled:     &socksFalse,
			UnifiedAddr: ":1082",
		},
	})
	if err != nil {
		t.Fatalf("SavePersistedSetup: %v", err)
	}

	// Empty PM_* env vars (like docker-compose `${VAR:-}`) MUST NOT overwrite setup.yaml
	t.Setenv("PM_DATA_DIR", dir)
	t.Setenv("PM_DB_DRIVER", "")
	t.Setenv("PM_DB_DSN", "")
	t.Setenv("PM_EXTERNAL_URL", "")
	t.Setenv("PM_WEBAUTHN_RPID", "")
	t.Setenv("PM_WEBAUTHN_ORIGIN", "")
	t.Setenv("PM_SOCKS5_ENABLED", "")
	t.Setenv("PM_SOCKS5_ADDR", "")
	t.Setenv("PM_SETUP_TOKEN", "secret-token-123")
	t.Setenv("PM_INIT_ADMIN_USER", "opsadmin")
	t.Setenv("PM_INIT_ADMIN_PASSWORD", "SuperSecret123!")

	cfg, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}

	if !cfg.Meta.SetupFileLoaded {
		t.Fatalf("expected SetupFileLoaded=true")
	}
	if cfg.Database.Driver != "postgres" || cfg.Database.DSN != "postgres://pm:pass@db:5432/pm?sslmode=disable" {
		t.Fatalf("setup.yaml database was unexpectedly overwritten: %+v", cfg.Database)
	}
	if cfg.Server.ExternalURL != "https://from-setup.example.com" {
		t.Fatalf("expected externalUrl from setup.yaml, got %q", cfg.Server.ExternalURL)
	}
	if cfg.Auth.RPID != "from-setup.example.com" || cfg.Auth.RPOrigin != "https://from-setup.example.com" {
		t.Fatalf("expected WebAuthn from setup.yaml, got %+v", cfg.Auth)
	}
	if cfg.Socks5.Enabled != false || cfg.Socks5.UnifiedAddr != ":1082" {
		t.Fatalf("expected socks5 from setup.yaml, got %+v", cfg.Socks5)
	}
	if cfg.Setup.SetupToken != "secret-token-123" || cfg.Setup.InitAdminUser != "opsadmin" || cfg.Setup.InitAdminPassword != "SuperSecret123!" {
		t.Fatalf("expected setup env vars populated, got %+v", cfg.Setup)
	}

	// Non-empty PM_* env vars MUST override setup.yaml
	t.Setenv("PM_DB_DRIVER", "mysql")
	t.Setenv("PM_DB_DSN", "pm:pw@tcp(mysql:3306)/pm?charset=utf8mb4&parseTime=True&loc=Local")
	t.Setenv("PM_SOCKS5_ENABLED", "true")

	cfg2, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("config.Load with env overrides failed: %v", err)
	}
	if cfg2.Database.Driver != "mysql" || !cfg2.Meta.DBFromEnv || !cfg2.Meta.DBConfiguredExplicit || cfg2.Meta.DBSource != "env" {
		t.Fatalf("expected env override for DB, got db=%+v meta=%+v", cfg2.Database, cfg2.Meta)
	}
	if !cfg2.Socks5.Enabled {
		t.Fatalf("expected PM_SOCKS5_ENABLED=true override")
	}
}

func TestDeriveWebAuthnFromURL(t *testing.T) {
	cases := []struct {
		in     string
		rpID   string
		origin string
	}{
		{"https://pm.example.com", "pm.example.com", "https://pm.example.com"},
		{"https://pm.example.com:443/dashboard", "pm.example.com", "https://pm.example.com"},
		{"https://pm.example.com:8443/", "pm.example.com", "https://pm.example.com:8443"},
		{"http://192.168.1.20:5000", "192.168.1.20", "http://192.168.1.20:5000"},
		{"http://pm.local:80", "pm.local", "http://pm.local"},
		{"not-a-url", "", ""},
		{"ftp://example.com", "", ""},
	}
	for _, tc := range cases {
		gotID, gotOrigin := config.DeriveWebAuthnFromURL(tc.in)
		if gotID != tc.rpID || gotOrigin != tc.origin {
			t.Errorf("DeriveWebAuthnFromURL(%q) = (%q, %q), want (%q, %q)", tc.in, gotID, gotOrigin, tc.rpID, tc.origin)
		}
	}
}

func TestConfigRecordingRetentionAndDirectoryCreation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PM_DATA_DIR", dir)
	t.Setenv("PM_RETENTION_RECORDING_DAYS", "14")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if cfg.Retention.RecordingDays != 14 {
		t.Fatalf("expected RecordingDays=14 from PM_RETENTION_RECORDING_DAYS, got %d", cfg.Retention.RecordingDays)
	}
	recDir := filepath.Join(dir, "recordings")
	fi, err := os.Stat(recDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("expected recordings directory created at %s, err=%v", recDir, err)
	}
}
