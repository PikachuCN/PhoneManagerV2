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
	Setup     SetupConfig     `yaml:"setup"`
	Meta      ConfigMeta      `yaml:"-"`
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
	Key            string `yaml:"key"`            // Web 服务逆地理编码 REST Key (PM_AMAP_KEY)
	WebJSKey       string `yaml:"webJsKey"`       // Web 端 JS API 2.0 Key (PM_AMAP_WEB_JS_KEY)
	SecurityJSCode string `yaml:"securityJsCode"` // Web 端 JS API 2.0 安全密钥 (PM_AMAP_SECURITY_JS_CODE)
}

type RetentionConfig struct {
	StatusHistoryDays int `yaml:"statusHistoryDays"`
	DeviceLogDays     int `yaml:"deviceLogDays"`
	AuditLogDays      int `yaml:"auditLogDays"`
	OpenApiLogDays    int `yaml:"openApiLogDays"`
	ProxyLogDays      int `yaml:"proxyLogDays"`
	RecordingDays     int `yaml:"recordingDays"`
	AlertHistoryDays  int `yaml:"alertHistoryDays"`
	AppEventDays      int `yaml:"appEventDays"`
}

func defaultFieldSources() map[string]string {
	return map[string]string{
		"site.externalUrl":            "default",
		"site.socks5PublicHost":       "default",
		"site.socks5StickyTtlSeconds": "default",
		"map.amapWebJsKey":            "default",
		"map.amapSecurityJsCode":      "default",
		"map.amapRestKey":             "default",
		"auth.jwtExpireHours":         "default",
		"auth.rpId":                   "default",
		"auth.rpOrigin":               "default",
		"auth.rpDisplayName":          "default",
		"retention.statusHistoryDays": "default",
		"retention.deviceLogDays":     "default",
		"retention.proxyLogDays":      "default",
		"retention.auditLogDays":      "default",
		"retention.openApiLogDays":    "default",
		"retention.recordingDays":     "default",
		"retention.alertHistoryDays":  "default",
		"retention.appEventDays":      "default",
	}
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
			RecordingDays:     7,
			AlertHistoryDays:  90,
			AppEventDays:      90,
		},
		Meta: ConfigMeta{
			FieldSources: defaultFieldSources(),
		},
	}
}

// Load reads config with precedence:
// Default() -> config.yaml -> {DataDir}/setup.yaml -> non-empty PM_* environment variables.
func Load(configPath string) (*Config, error) {
	cfg := Default()
	defaultSQLiteDSN := cfg.Database.DSN

	if configPath == "" {
		configPath = strings.TrimSpace(os.Getenv("PM_CONFIG"))
	}
	if configPath == "" {
		if _, err := os.Stat("config.yaml"); err == nil {
			configPath = "config.yaml"
		}
	}

	var fileDBExplicit bool
	var fileExtURLExplicit bool
	if configPath != "" {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", configPath, err)
		}
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", configPath, err)
		}
		cfg.Meta.ConfigPath = configPath

		var probe struct {
			Server struct {
				ExternalURL *string `yaml:"externalUrl"`
			} `yaml:"server"`
			Database struct {
				Driver *string `yaml:"driver"`
				DSN    *string `yaml:"dsn"`
			} `yaml:"database"`
			Auth struct {
				TokenExpireHours *int    `yaml:"tokenExpireHours"`
				RPID             *string `yaml:"rpId"`
				RPOrigin         *string `yaml:"rpOrigin"`
				RPDisplayName    *string `yaml:"rpDisplayName"`
			} `yaml:"auth"`
			Socks5 struct {
				PublicHost       *string `yaml:"publicHost"`
				StickyTTLSeconds *int    `yaml:"stickyTtlSeconds"`
			} `yaml:"socks5"`
			AMap struct {
				Key            *string `yaml:"key"`
				WebJSKey       *string `yaml:"webJsKey"`
				SecurityJSCode *string `yaml:"securityJsCode"`
			} `yaml:"amap"`
			Retention struct {
				StatusHistoryDays *int `yaml:"statusHistoryDays"`
				DeviceLogDays     *int `yaml:"deviceLogDays"`
				AuditLogDays      *int `yaml:"auditLogDays"`
				OpenApiLogDays    *int `yaml:"openApiLogDays"`
				ProxyLogDays      *int `yaml:"proxyLogDays"`
				RecordingDays     *int `yaml:"recordingDays"`
				AlertHistoryDays  *int `yaml:"alertHistoryDays"`
				AppEventDays      *int `yaml:"appEventDays"`
			} `yaml:"retention"`
		}
		if yaml.Unmarshal(raw, &probe) == nil {
			if probe.Server.ExternalURL != nil && strings.TrimSpace(*probe.Server.ExternalURL) != "" {
				fileExtURLExplicit = true
				cfg.Meta.SetFieldSource("site.externalUrl", "config.yaml")
			}
			drv := ""
			if probe.Database.Driver != nil {
				drv = strings.ToLower(strings.TrimSpace(*probe.Database.Driver))
			}
			dsn := ""
			if probe.Database.DSN != nil {
				dsn = strings.TrimSpace(*probe.Database.DSN)
			}
			if (drv != "" && drv != "sqlite" && drv != "sqlite3") || (dsn != "" && dsn != defaultSQLiteDSN) {
				fileDBExplicit = true
			}
			if probe.Auth.TokenExpireHours != nil && *probe.Auth.TokenExpireHours > 0 {
				cfg.Meta.SetFieldSource("auth.jwtExpireHours", "config.yaml")
			}
			if probe.Auth.RPID != nil && strings.TrimSpace(*probe.Auth.RPID) != "" {
				cfg.Meta.SetFieldSource("auth.rpId", "config.yaml")
			}
			if probe.Auth.RPOrigin != nil && strings.TrimSpace(*probe.Auth.RPOrigin) != "" {
				cfg.Meta.SetFieldSource("auth.rpOrigin", "config.yaml")
			}
			if probe.Auth.RPDisplayName != nil && strings.TrimSpace(*probe.Auth.RPDisplayName) != "" {
				cfg.Meta.SetFieldSource("auth.rpDisplayName", "config.yaml")
			}
			if probe.Socks5.PublicHost != nil && strings.TrimSpace(*probe.Socks5.PublicHost) != "" {
				cfg.Meta.SetFieldSource("site.socks5PublicHost", "config.yaml")
			}
			if probe.Socks5.StickyTTLSeconds != nil && *probe.Socks5.StickyTTLSeconds > 0 {
				cfg.Meta.SetFieldSource("site.socks5StickyTtlSeconds", "config.yaml")
			}
			if probe.AMap.Key != nil && strings.TrimSpace(*probe.AMap.Key) != "" {
				cfg.Meta.SetFieldSource("map.amapRestKey", "config.yaml")
			}
			if probe.AMap.WebJSKey != nil && strings.TrimSpace(*probe.AMap.WebJSKey) != "" {
				cfg.Meta.SetFieldSource("map.amapWebJsKey", "config.yaml")
			}
			if probe.AMap.SecurityJSCode != nil && strings.TrimSpace(*probe.AMap.SecurityJSCode) != "" {
				cfg.Meta.SetFieldSource("map.amapSecurityJsCode", "config.yaml")
			}
			if probe.Retention.StatusHistoryDays != nil && *probe.Retention.StatusHistoryDays >= 0 {
				cfg.Meta.SetFieldSource("retention.statusHistoryDays", "config.yaml")
			}
			if probe.Retention.DeviceLogDays != nil && *probe.Retention.DeviceLogDays >= 0 {
				cfg.Meta.SetFieldSource("retention.deviceLogDays", "config.yaml")
			}
			if probe.Retention.ProxyLogDays != nil && *probe.Retention.ProxyLogDays >= 0 {
				cfg.Meta.SetFieldSource("retention.proxyLogDays", "config.yaml")
			}
			if probe.Retention.AuditLogDays != nil && *probe.Retention.AuditLogDays >= 0 {
				cfg.Meta.SetFieldSource("retention.auditLogDays", "config.yaml")
			}
			if probe.Retention.OpenApiLogDays != nil && *probe.Retention.OpenApiLogDays >= 0 {
				cfg.Meta.SetFieldSource("retention.openApiLogDays", "config.yaml")
			}
			if probe.Retention.RecordingDays != nil && *probe.Retention.RecordingDays >= 0 {
				cfg.Meta.SetFieldSource("retention.recordingDays", "config.yaml")
			}
			if probe.Retention.AlertHistoryDays != nil && *probe.Retention.AlertHistoryDays >= 0 {
				cfg.Meta.SetFieldSource("retention.alertHistoryDays", "config.yaml")
			}
			if probe.Retention.AppEventDays != nil && *probe.Retention.AppEventDays >= 0 {
				cfg.Meta.SetFieldSource("retention.appEventDays", "config.yaml")
			}
		}
	}

	// Resolve DataDir early (PM_DATA_DIR overrides config.yaml) so {DataDir}/setup.yaml can be loaded.
	if v := strings.TrimSpace(os.Getenv("PM_DATA_DIR")); v != "" {
		cfg.Server.DataDir = v
	}
	if strings.TrimSpace(cfg.Server.DataDir) == "" {
		cfg.Server.DataDir = "./data"
	}
	for _, sub := range []string{"", "apks", "wallpapers", "backups", "recordings"} {
		dir := filepath.Join(cfg.Server.DataDir, sub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir %s: %w", dir, err)
		}
	}

	// Load persisted first-run setup configuration if present.
	ps, err := LoadPersistedSetup(cfg.Server.DataDir)
	if err != nil {
		return nil, err
	}
	if ps != nil && ps.Initialized {
		ApplyPersistedSetup(cfg, ps)
		cfg.Meta.SetupFileLoaded = true
		cfg.Meta.SetupFilePath = SetupFilePath(cfg.Server.DataDir)
	}

	// Apply non-empty PM_* environment overrides (highest precedence).
	envDBDriverSet := strings.TrimSpace(os.Getenv("PM_DB_DRIVER")) != ""
	envDBDSNSet := strings.TrimSpace(os.Getenv("PM_DB_DSN")) != ""
	envDBExplicit := envDBDriverSet || envDBDSNSet
	envExtURLExplicit := strings.TrimSpace(os.Getenv("PM_EXTERNAL_URL")) != ""
	applyEnvOverrides(cfg)

	cfg.Meta.DBFromEnv = envDBExplicit
	cfg.Meta.DBFromConfigFile = fileDBExplicit
	cfg.Meta.ExternalURLFromEnv = envExtURLExplicit
	cfg.Meta.ExternalURLFromFile = fileExtURLExplicit
	switch {
	case envDBExplicit:
		cfg.Meta.DBConfiguredExplicit = true
		cfg.Meta.DBSource = "env"
	case cfg.Meta.SetupFileLoaded:
		cfg.Meta.DBSource = "setup.yaml"
	case fileDBExplicit:
		cfg.Meta.DBConfiguredExplicit = true
		cfg.Meta.DBSource = "config.yaml"
	}

	cfg.Server.HttpAddr = normalizeListenAddr(cfg.Server.HttpAddr, ":5000")
	cfg.Server.ExternalURL = strings.TrimRight(strings.TrimSpace(cfg.Server.ExternalURL), "/")
	cfg.Socks5.UnifiedAddr = normalizeListenAddr(cfg.Socks5.UnifiedAddr, ":1080")
	cfg.Socks5.PublicHost = strings.TrimSpace(cfg.Socks5.PublicHost)
	cfg.AMap.Key = strings.TrimSpace(cfg.AMap.Key)
	cfg.AMap.WebJSKey = strings.TrimSpace(cfg.AMap.WebJSKey)
	cfg.AMap.SecurityJSCode = strings.TrimSpace(cfg.AMap.SecurityJSCode)
	clampNonNegative(&cfg.Retention.StatusHistoryDays)
	clampNonNegative(&cfg.Retention.DeviceLogDays)
	clampNonNegative(&cfg.Retention.ProxyLogDays)
	clampNonNegative(&cfg.Retention.AuditLogDays)
	clampNonNegative(&cfg.Retention.OpenApiLogDays)
	clampNonNegative(&cfg.Retention.RecordingDays)
	clampNonNegative(&cfg.Retention.AlertHistoryDays)
	clampNonNegative(&cfg.Retention.AppEventDays)

	// Normalize database driver and default SQLite DSN inside DataDir.
	cfg.Database.Driver = strings.ToLower(strings.TrimSpace(cfg.Database.Driver))
	if cfg.Database.Driver == "" {
		cfg.Database.Driver = "sqlite"
	}
	cfg.Database.DSN = strings.TrimSpace(cfg.Database.DSN)
	switch cfg.Database.Driver {
	case "sqlite", "sqlite3":
		cfg.Database.Driver = "sqlite"
		if cfg.Database.DSN == "" || (cfg.Database.DSN == defaultSQLiteDSN && cfg.Server.DataDir != "./data" && !cfg.Meta.SetupFileLoaded && !envDBDSNSet && !fileDBExplicit) {
			cfg.Database.DSN = filepath.Join(cfg.Server.DataDir, "phonemanager.db")
		}
	case "postgres", "postgresql", "pg":
		cfg.Database.Driver = "postgres"
		if cfg.Database.DSN == defaultSQLiteDSN {
			cfg.Database.DSN = ""
		}
	case "mysql", "mariadb":
		cfg.Database.Driver = "mysql"
		if cfg.Database.DSN == defaultSQLiteDSN {
			cfg.Database.DSN = ""
		}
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
	if v := strings.TrimSpace(os.Getenv("PM_HTTP_ADDR")); v != "" {
		cfg.Server.HttpAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_EXTERNAL_URL")); v != "" {
		cfg.Server.ExternalURL = strings.TrimRight(v, "/")
		cfg.Meta.SetFieldSource("site.externalUrl", "env:PM_EXTERNAL_URL")
	}
	if v := strings.TrimSpace(os.Getenv("PM_TUNNEL_TLS_ADDR")); v != "" {
		cfg.Server.TunnelTLSAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_TUNNEL_TLS_CERT")); v != "" {
		cfg.Server.TunnelTLSCert = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_TUNNEL_TLS_KEY")); v != "" {
		cfg.Server.TunnelTLSKey = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_GIN_MODE")); v != "" {
		cfg.Server.GinMode = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_DATA_DIR")); v != "" {
		cfg.Server.DataDir = v
	}

	if v := strings.TrimSpace(os.Getenv("PM_DB_DRIVER")); v != "" {
		cfg.Database.Driver = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_DB_DSN")); v != "" {
		cfg.Database.DSN = v
	}
	if v := envInt("PM_DB_MAX_OPEN_CONNS"); v > 0 {
		cfg.Database.MaxOpenConns = v
	}
	if v := envInt("PM_DB_MAX_IDLE_CONNS"); v > 0 {
		cfg.Database.MaxIdleConns = v
	}

	if v := strings.TrimSpace(os.Getenv("PM_JWT_SECRET")); v != "" {
		cfg.Auth.JWTSecret = v
	}
	if v := envInt("PM_JWT_EXPIRE_HOURS"); v > 0 {
		cfg.Auth.TokenExpireHours = v
		cfg.Meta.SetFieldSource("auth.jwtExpireHours", "env:PM_JWT_EXPIRE_HOURS")
	}
	if v := strings.TrimSpace(os.Getenv("PM_WEBAUTHN_RPID")); v != "" {
		cfg.Auth.RPID = v
		cfg.Meta.SetFieldSource("auth.rpId", "env:PM_WEBAUTHN_RPID")
	}
	if v := strings.TrimSpace(os.Getenv("PM_WEBAUTHN_ORIGIN")); v != "" {
		cfg.Auth.RPOrigin = strings.TrimRight(v, "/")
		cfg.Meta.SetFieldSource("auth.rpOrigin", "env:PM_WEBAUTHN_ORIGIN")
	}
	if v := strings.TrimSpace(os.Getenv("PM_WEBAUTHN_DISPLAY_NAME")); v != "" {
		cfg.Auth.RPDisplayName = v
		cfg.Meta.SetFieldSource("auth.rpDisplayName", "env:PM_WEBAUTHN_DISPLAY_NAME")
	}

	if v := strings.TrimSpace(os.Getenv("PM_SOCKS5_ENABLED")); v != "" {
		cfg.Socks5.Enabled = strings.EqualFold(v, "true") || v == "1"
	}
	if v := strings.TrimSpace(os.Getenv("PM_SOCKS5_ADDR")); v != "" {
		cfg.Socks5.UnifiedAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_SOCKS5_PUBLIC_HOST")); v != "" {
		cfg.Socks5.PublicHost = v
		cfg.Meta.SetFieldSource("site.socks5PublicHost", "env:PM_SOCKS5_PUBLIC_HOST")
	}
	if v := envInt("PM_SOCKS5_POOL_MIN"); v > 0 {
		cfg.Socks5.PortPoolMin = v
	}
	if v := envInt("PM_SOCKS5_POOL_MAX"); v > 0 {
		cfg.Socks5.PortPoolMax = v
	}
	if v := envInt("PM_SOCKS5_STICKY_TTL"); v > 0 {
		cfg.Socks5.StickyTTLSeconds = v
		cfg.Meta.SetFieldSource("site.socks5StickyTtlSeconds", "env:PM_SOCKS5_STICKY_TTL")
	}

	if v := strings.TrimSpace(os.Getenv("PM_GITHUB_REPO")); v != "" {
		cfg.GitHub.Repo = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_GITHUB_TOKEN")); v != "" {
		cfg.GitHub.Token = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_GITHUB_API_BASE")); v != "" {
		cfg.GitHub.APIBase = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("PM_AMAP_KEY")); v != "" {
		cfg.AMap.Key = v
		cfg.Meta.SetFieldSource("map.amapRestKey", "env:PM_AMAP_KEY")
	}
	if v := strings.TrimSpace(os.Getenv("PM_AMAP_WEB_JS_KEY")); v != "" {
		cfg.AMap.WebJSKey = v
		cfg.Meta.SetFieldSource("map.amapWebJsKey", "env:PM_AMAP_WEB_JS_KEY")
	}
	if v := strings.TrimSpace(os.Getenv("PM_AMAP_SECURITY_JS_CODE")); v != "" {
		cfg.AMap.SecurityJSCode = v
		cfg.Meta.SetFieldSource("map.amapSecurityJsCode", "env:PM_AMAP_SECURITY_JS_CODE")
	}
	applyNonNegEnvInt("PM_RETENTION_STATUS_HISTORY_DAYS", &cfg.Retention.StatusHistoryDays, &cfg.Meta, "retention.statusHistoryDays")
	applyNonNegEnvInt("PM_RETENTION_DEVICE_LOG_DAYS", &cfg.Retention.DeviceLogDays, &cfg.Meta, "retention.deviceLogDays")
	applyNonNegEnvInt("PM_RETENTION_PROXY_LOG_DAYS", &cfg.Retention.ProxyLogDays, &cfg.Meta, "retention.proxyLogDays")
	applyNonNegEnvInt("PM_RETENTION_AUDIT_LOG_DAYS", &cfg.Retention.AuditLogDays, &cfg.Meta, "retention.auditLogDays")
	applyNonNegEnvInt("PM_RETENTION_OPENAPI_LOG_DAYS", &cfg.Retention.OpenApiLogDays, &cfg.Meta, "retention.openApiLogDays")
	applyNonNegEnvInt("PM_RETENTION_RECORDING_DAYS", &cfg.Retention.RecordingDays, &cfg.Meta, "retention.recordingDays")
	applyNonNegEnvInt("PM_RETENTION_ALERT_HISTORY_DAYS", &cfg.Retention.AlertHistoryDays, &cfg.Meta, "retention.alertHistoryDays")
	applyNonNegEnvInt("PM_RETENTION_APP_EVENT_DAYS", &cfg.Retention.AppEventDays, &cfg.Meta, "retention.appEventDays")

	if v := strings.TrimSpace(os.Getenv("PM_SETUP_TOKEN")); v != "" {
		cfg.Setup.SetupToken = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_INIT_ADMIN_USER")); v != "" {
		cfg.Setup.InitAdminUser = v
	}
	if v := os.Getenv("PM_INIT_ADMIN_PASSWORD"); v != "" {
		cfg.Setup.InitAdminPassword = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_INIT_ADMIN_DISPLAY_NAME")); v != "" {
		cfg.Setup.InitAdminDisplayName = v
	}
	if v := strings.TrimSpace(os.Getenv("PM_INIT_ENROLLMENT_TOKEN")); v != "" {
		cfg.Setup.InitEnrollmentToken = v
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

func applyNonNegEnvInt(envKey string, dst *int, meta *ConfigMeta, fieldKey string) {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		return
	}
	if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
		*dst = n
		meta.SetFieldSource(fieldKey, "env:"+envKey)
	}
}

func clampNonNegative(v *int) {
	if *v < 0 {
		*v = 0
	}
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
