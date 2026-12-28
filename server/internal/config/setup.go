package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SetupFileName is the file persisted inside DataDir once first-run setup completes.
const SetupFileName = "setup.yaml"

// SetupConfig holds optional first-run protection and headless auto-init settings.
// These values are never serialized into setup.yaml or exposed to unauthenticated clients.
type SetupConfig struct {
	SetupToken           string `yaml:"setupToken"`
	InitAdminUser        string `yaml:"initAdminUser"`
	InitAdminPassword    string `yaml:"initAdminPassword"`
	InitAdminDisplayName string `yaml:"initAdminDisplayName"`
	InitEnrollmentToken  string `yaml:"initEnrollmentToken"`
}

// ConfigMeta tracks runtime provenance of loaded configuration values.
type ConfigMeta struct {
	ConfigPath           string
	SetupFileLoaded      bool
	SetupFilePath        string
	DBConfiguredExplicit bool
	DBSource             string // "", "env", "config.yaml", "setup.yaml"
	DBFromEnv            bool
	DBFromConfigFile     bool
	ExternalURLFromEnv   bool
	ExternalURLFromFile  bool
	FieldSources         map[string]string // e.g. "site.externalUrl" -> "default" | "config.yaml" | "setup.yaml" | "env:PM_..."
}

// SetFieldSource records the startup provenance of a tracked configuration field.
func (m *ConfigMeta) SetFieldSource(key, source string) {
	if m == nil || key == "" || source == "" {
		return
	}
	if m.FieldSources == nil {
		m.FieldSources = make(map[string]string)
	}
	m.FieldSources[key] = source
}

// FieldSource returns the recorded startup provenance of key, or "default".
func (m *ConfigMeta) FieldSource(key string) string {
	if m != nil && m.FieldSources != nil {
		if src, ok := m.FieldSources[key]; ok && src != "" {
			return src
		}
	}
	return "default"
}

// PersistedSetup represents the initialization state persisted to {DataDir}/setup.yaml.
type PersistedSetup struct {
	Initialized   bool              `yaml:"initialized"`
	InitializedAt string            `yaml:"initializedAt,omitempty"`
	Database      PersistedDatabase `yaml:"database"`
	Server        PersistedServer   `yaml:"server"`
	Auth          PersistedAuth     `yaml:"auth"`
	Socks5        PersistedSocks5   `yaml:"socks5"`
}

type PersistedDatabase struct {
	Driver       string `yaml:"driver"`
	DSN          string `yaml:"dsn"`
	MaxOpenConns int    `yaml:"maxOpenConns,omitempty"`
	MaxIdleConns int    `yaml:"maxIdleConns,omitempty"`
}

type PersistedServer struct {
	ExternalURL string `yaml:"externalUrl,omitempty"`
}

type PersistedAuth struct {
	RPID          string `yaml:"rpId,omitempty"`
	RPOrigin      string `yaml:"rpOrigin,omitempty"`
	RPDisplayName string `yaml:"rpDisplayName,omitempty"`
}

type PersistedSocks5 struct {
	Enabled          *bool  `yaml:"enabled,omitempty"`
	UnifiedAddr      string `yaml:"unifiedAddr,omitempty"`
	PublicHost       string `yaml:"publicHost,omitempty"`
	StickyTTLSeconds int    `yaml:"stickyTtlSeconds,omitempty"`
}

// SetupFilePath returns the canonical path to setup.yaml inside dataDir.
func SetupFilePath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = "./data"
	}
	return filepath.Join(dir, SetupFileName)
}

// LoadPersistedSetup reads {dataDir}/setup.yaml if it exists.
// Returns (nil, nil) when the file does not exist yet.
func LoadPersistedSetup(dataDir string) (*PersistedSetup, error) {
	path := SetupFilePath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read setup file %s: %w", path, err)
	}
	var ps PersistedSetup
	if err := yaml.Unmarshal(raw, &ps); err != nil {
		return nil, fmt.Errorf("parse setup file %s: %w", path, err)
	}
	return &ps, nil
}

// SavePersistedSetup atomically persists setup.yaml inside dataDir with mode 0600.
func SavePersistedSetup(dataDir string, ps *PersistedSetup) error {
	if ps == nil {
		return errors.New("persisted setup cannot be nil")
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = "./data"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create data dir %s: %w", dir, err)
	}

	copyPS := *ps
	if copyPS.Initialized && strings.TrimSpace(copyPS.InitializedAt) == "" {
		copyPS.InitializedAt = time.Now().UTC().Format(time.RFC3339)
	}
	copyPS.Database.Driver = strings.ToLower(strings.TrimSpace(copyPS.Database.Driver))
	copyPS.Database.DSN = strings.TrimSpace(copyPS.Database.DSN)
	copyPS.Server.ExternalURL = strings.TrimRight(strings.TrimSpace(copyPS.Server.ExternalURL), "/")
	copyPS.Auth.RPID = strings.TrimSpace(copyPS.Auth.RPID)
	copyPS.Auth.RPOrigin = strings.TrimRight(strings.TrimSpace(copyPS.Auth.RPOrigin), "/")
	copyPS.Auth.RPDisplayName = strings.TrimSpace(copyPS.Auth.RPDisplayName)
	copyPS.Socks5.UnifiedAddr = strings.TrimSpace(copyPS.Socks5.UnifiedAddr)
	copyPS.Socks5.PublicHost = strings.TrimSpace(copyPS.Socks5.PublicHost)
	if copyPS.Socks5.StickyTTLSeconds < 0 {
		copyPS.Socks5.StickyTTLSeconds = 0
	}

	body, err := yaml.Marshal(&copyPS)
	if err != nil {
		return fmt.Errorf("marshal setup yaml: %w", err)
	}
	header := "# PhoneManager v2 初始化持久化配置（由首次启动向导或无人值守初始化自动生成，请妥善保管）\n"
	content := append([]byte(header), body...)

	tmp, err := os.CreateTemp(dir, ".setup-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("create temp setup file: %w", err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp setup file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp setup file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp setup file: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o600)

	target := SetupFilePath(dir)
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("atomic rename setup file: %w", err)
	}
	renamed = true
	_ = os.Chmod(target, 0o600)
	return nil
}

// ApplyPersistedSetup merges a loaded PersistedSetup onto cfg.
func ApplyPersistedSetup(cfg *Config, ps *PersistedSetup) {
	if cfg == nil || ps == nil || !ps.Initialized {
		return
	}
	if d := strings.ToLower(strings.TrimSpace(ps.Database.Driver)); d != "" {
		cfg.Database.Driver = d
	}
	if dsn := strings.TrimSpace(ps.Database.DSN); dsn != "" {
		cfg.Database.DSN = dsn
	}
	if ps.Database.MaxOpenConns > 0 {
		cfg.Database.MaxOpenConns = ps.Database.MaxOpenConns
	}
	if ps.Database.MaxIdleConns > 0 {
		cfg.Database.MaxIdleConns = ps.Database.MaxIdleConns
	}
	if ext := strings.TrimRight(strings.TrimSpace(ps.Server.ExternalURL), "/"); ext != "" {
		cfg.Server.ExternalURL = ext
		cfg.Meta.SetFieldSource("site.externalUrl", "setup.yaml")
	}
	if rpID := strings.TrimSpace(ps.Auth.RPID); rpID != "" {
		cfg.Auth.RPID = rpID
		cfg.Meta.SetFieldSource("auth.rpId", "setup.yaml")
	}
	if rpOrigin := strings.TrimRight(strings.TrimSpace(ps.Auth.RPOrigin), "/"); rpOrigin != "" {
		cfg.Auth.RPOrigin = rpOrigin
		cfg.Meta.SetFieldSource("auth.rpOrigin", "setup.yaml")
	}
	if rpName := strings.TrimSpace(ps.Auth.RPDisplayName); rpName != "" {
		cfg.Auth.RPDisplayName = rpName
		cfg.Meta.SetFieldSource("auth.rpDisplayName", "setup.yaml")
	}
	if ps.Socks5.Enabled != nil {
		cfg.Socks5.Enabled = *ps.Socks5.Enabled
	}
	if addr := strings.TrimSpace(ps.Socks5.UnifiedAddr); addr != "" {
		cfg.Socks5.UnifiedAddr = normalizeListenAddr(addr, ":1080")
	}
	if host := strings.TrimSpace(ps.Socks5.PublicHost); host != "" {
		cfg.Socks5.PublicHost = host
		cfg.Meta.SetFieldSource("site.socks5PublicHost", "setup.yaml")
	}
	if ps.Socks5.StickyTTLSeconds > 0 {
		cfg.Socks5.StickyTTLSeconds = ps.Socks5.StickyTTLSeconds
		cfg.Meta.SetFieldSource("site.socks5StickyTtlSeconds", "setup.yaml")
	}
}

// DeriveWebAuthnFromURL derives default WebAuthn RPID and RPOrigin from an http/https external URL.
func DeriveWebAuthnFromURL(externalURL string) (rpID string, rpOrigin string) {
	raw := strings.TrimRight(strings.TrimSpace(externalURL), "/")
	if raw == "" {
		return "", ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", ""
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return "", ""
	}
	port := strings.TrimSpace(u.Port())
	originHost := host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		originHost = "[" + host + "]"
	}
	if port != "" && !((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
		originHost = originHost + ":" + port
	}
	return host, fmt.Sprintf("%s://%s", scheme, originHost)
}
