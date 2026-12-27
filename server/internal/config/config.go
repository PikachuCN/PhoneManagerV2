package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// BuildInfo holds version metadata injected via -ldflags at compile time.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
}

// Config is the root configuration structure for PhoneManager v2 server.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Auth      AuthConfig      `yaml:"auth"`
	Socks5    Socks5Config    `yaml:"socks5"`
	GitHub    GitHubConfig    `yaml:"github"`
	AMap      AMapConfig      `yaml:"amap"`
	Retention RetentionConfig `yaml:"retention"`
}

type ServerConfig struct {
	HttpAddr      string `yaml:"httpAddr"`
	ExternalURL   string `yaml:"externalUrl"`
	TunnelTLSAddr string `yaml:"tunnelTlsAddr"`
	TunnelTLSCert string `yaml:"tunnelTlsCert"`
	TunnelTLSKey  string `yaml:"tunnelTlsKey"`
	GinMode       string `yaml:"ginMode"`
	DataDir       string `yaml:"dataDir"`
}

type DatabaseConfig struct {
	Driver       string `yaml:"driver"` // sqlite, postgres, mysql
	DSN          string `yaml:"dsn"`
	MaxOpenConns int    `yaml:"maxOpenConns"`
	MaxIdleConns int    `yaml:"maxIdleConns"`
}

type AuthConfig struct {
	JWTSecret        string `yaml:"jwtSecret"`
	TokenExpireHours int    `yaml:"tokenExpireHours"`
	RPID             string `yaml:"rpId"`
	RPOrigin         string `yaml:"rpOrigin"`
	RPDisplayName    string `yaml:"rpDisplayName"`
}

type Socks5Config struct {
	Enabled          bool   `yaml:"enabled"`
	UnifiedAddr      string `yaml:"unifiedAddr"`
	PublicHost       string `yaml:"publicHost"`
	PortPoolMin      int    `yaml:"portPoolMin"`
	PortPoolMax      int    `yaml:"portPoolMax"`
	StickyTTLSeconds int    `yaml:"stickyTtlSeconds"`
}

type GitHubConfig struct {
	Repo    string `yaml:"repo"`
	Token   string `yaml:"token"`
	APIBase string `yaml:"apiBase"`
}

type AMapConfig struct {
	Key string `yaml:"key"`
}

type RetentionConfig struct {
	StatusHistoryDays int `yaml:"statusHistoryDays"`
	DeviceLogDays     int `yaml:"deviceLogDays"`
	AuditLogDays      int `yaml:"auditLogDays"`
	OpenApiLogDays    int `yaml:"openApiLogDays"`
	ProxyLogDays      int `yaml:"proxyLogDays"`
}

// Default returns a Config populated with sensible production defaults.
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			HttpAddr: ":5000",
			GinMode:  "release",
			DataDir:  "./data",
		},
		Database: DatabaseConfig{
			Driver:       "sqlite",
			DSN:          "./data/phonemanager.db",
			MaxOpenConns: 25,
			MaxIdleConns: 5,
		},
		Auth: AuthConfig{
			TokenExpireHours: 72,
			RPID:             "localhost",
			RPOrigin:         "http://localhost:5000",
			RPDisplayName:    "PhoneManager v2",
		},
		Socks5: Socks5Config{
			Enabled:          true,
			UnifiedAddr:      ":1080",
			PublicHost:       "",
			PortPoolMin:      10000,
			PortPoolMax:      19999,
			StickyTTLSeconds: 1800,
		},
		GitHub: GitHubConfig{
			Repo:    "PikachuCN/PhoneManagerV2",
			APIBase: "https://api.github.com",
		},
		Retention: RetentionConfig{
			StatusHistoryDays: 30,
			DeviceLogDays:     14,
			AuditLogDays:      90,
			OpenApiLogDays:    30,
			ProxyLogDays:      14,
		},
	}
}

// Load reads config from an optional YAML file and applies PM_* environment variable overrides.
func Load(configPath string) (*Config, error) {
	cfg := Default()

	if configPath == "" {
		configPath = os.Getenv("PM_CONFIG")
	}
	if configPath == "" {
		if _, err := os.Stat("config.yaml"); err == nil {
			configPath = "config.yaml"
		}
	}
	if configPath != "" {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", configPath, err)
		}
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", configPath, err)
		}
	}

	applyEnvOverrides(cfg)

	cfg.Server.HttpAddr = normalizeListenAddr(cfg.Server.HttpAddr, ":5000")
	cfg.Server.ExternalURL = strings.TrimRight(strings.TrimSpace(cfg.Server.ExternalURL), "/")
	cfg.Socks5.UnifiedAddr = normalizeListenAddr(cfg.Socks5.UnifiedAddr, ":1080")
	cfg.Socks5.PublicHost = strings.TrimSpace(cfg.Socks5.PublicHost)

	// Normalize data directories
	if cfg.Server.DataDir == "" {
		cfg.Server.DataDir = "./data"
	}
	for _, sub := range []string{"", "apks", "wallpapers", "backups"} {
		dir := filepath.Join(cfg.Server.DataDir, sub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir %s: %w", dir, err)
		}
	}

	// Default SQLite DSN inside DataDir if DSN was not explicitly set
	cfg.Database.Driver = strings.ToLower(strings.TrimSpace(cfg.Database.Driver))
	if cfg.Database.Driver == "" {
		cfg.Database.Driver = "sqlite"
	}
	if cfg.Database.Driver == "sqlite" && cfg.Database.DSN == "./data/phonemanager.db" && cfg.Server.DataDir != "./data" {
		cfg.Database.DSN = filepath.Join(cfg.Server.DataDir, "phonemanager.db")
	}

	// Ensure persistent JWT secret if not explicitly provided
	if strings.TrimSpace(cfg.Auth.JWTSecret) == "" {
		secret, err := loadOrGenerateJWTSecret(filepath.Join(cfg.Server.DataDir, ".jwt_secret"))
		if err != nil {
			return nil, err
		}
		cfg.Auth.JWTSecret = secret
	}

	if cfg.Socks5.PortPoolMin <= 0 {
		cfg.Socks5.PortPoolMin = 10000
	}
	if cfg.Socks5.PortPoolMax < cfg.Socks5.PortPoolMin {
		cfg.Socks5.PortPoolMax = 19999
	}
	if cfg.Socks5.StickyTTLSeconds <= 0 {
		cfg.Socks5.StickyTTLSeconds = 1800
	}
	if cfg.Auth.TokenExpireHours <= 0 {
		cfg.Auth.TokenExpireHours = 72
	}

	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("PM_HTTP_ADDR"); v != "" {
		cfg.Server.HttpAddr = v
	}
	if v := os.Getenv("PM_EXTERNAL_URL"); v != "" {
		cfg.Server.ExternalURL = strings.TrimRight(v, "/")
	}
	if v := os.Getenv("PM_TUNNEL_TLS_ADDR"); v != "" {
		cfg.Server.TunnelTLSAddr = v
	}
	if v := os.Getenv("PM_TUNNEL_TLS_CERT"); v != "" {
		cfg.Server.TunnelTLSCert = v
	}
	if v := os.Getenv("PM_TUNNEL_TLS_KEY"); v != "" {
		cfg.Server.TunnelTLSKey = v
	}
	if v := os.Getenv("PM_GIN_MODE"); v != "" {
		cfg.Server.GinMode = v
	}
	if v := os.Getenv("PM_DATA_DIR"); v != "" {
		cfg.Server.DataDir = v
	}

	if v := os.Getenv("PM_DB_DRIVER"); v != "" {
		cfg.Database.Driver = v
	}
	if v := os.Getenv("PM_DB_DSN"); v != "" {
		cfg.Database.DSN = v
	}
	if v := envInt("PM_DB_MAX_OPEN_CONNS"); v > 0 {
		cfg.Database.MaxOpenConns = v
	}
	if v := envInt("PM_DB_MAX_IDLE_CONNS"); v > 0 {
		cfg.Database.MaxIdleConns = v
	}

	if v := os.Getenv("PM_JWT_SECRET"); v != "" {
		cfg.Auth.JWTSecret = v
	}
	if v := envInt("PM_JWT_EXPIRE_HOURS"); v > 0 {
		cfg.Auth.TokenExpireHours = v
	}
	if v := os.Getenv("PM_WEBAUTHN_RPID"); v != "" {
		cfg.Auth.RPID = v
	}
	if v := os.Getenv("PM_WEBAUTHN_ORIGIN"); v != "" {
		cfg.Auth.RPOrigin = v
	}
	if v := os.Getenv("PM_WEBAUTHN_DISPLAY_NAME"); v != "" {
		cfg.Auth.RPDisplayName = v
	}

	if v := os.Getenv("PM_SOCKS5_ENABLED"); v != "" {
		cfg.Socks5.Enabled = strings.EqualFold(v, "true") || v == "1"
	}
	if v := os.Getenv("PM_SOCKS5_ADDR"); v != "" {
		cfg.Socks5.UnifiedAddr = v
	}
	if v := os.Getenv("PM_SOCKS5_PUBLIC_HOST"); v != "" {
		cfg.Socks5.PublicHost = v
	}
	if v := envInt("PM_SOCKS5_POOL_MIN"); v > 0 {
		cfg.Socks5.PortPoolMin = v
	}
	if v := envInt("PM_SOCKS5_POOL_MAX"); v > 0 {
		cfg.Socks5.PortPoolMax = v
	}
	if v := envInt("PM_SOCKS5_STICKY_TTL"); v > 0 {
		cfg.Socks5.StickyTTLSeconds = v
	}

	if v := os.Getenv("PM_GITHUB_REPO"); v != "" {
		cfg.GitHub.Repo = v
	}
	if v := os.Getenv("PM_GITHUB_TOKEN"); v != "" {
		cfg.GitHub.Token = v
	}
	if v := os.Getenv("PM_GITHUB_API_BASE"); v != "" {
		cfg.GitHub.APIBase = strings.TrimRight(v, "/")
	}
	if v := os.Getenv("PM_AMAP_KEY"); v != "" {
		cfg.AMap.Key = v
	}
}

func normalizeListenAddr(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if port, err := strconv.Atoi(s); err == nil && port > 0 && port <= 65535 {
		return ":" + strconv.Itoa(port)
	}
	return s
}

func envInt(key string) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}
	return n
}

func loadOrGenerateJWTSecret(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(raw)); len(s) >= 32 {
			return s, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate jwt secret: %w", err)
	}
	secret := hex.EncodeToString(buf)
	_ = os.WriteFile(path, []byte(secret), 0o600)
	return secret, nil
}
