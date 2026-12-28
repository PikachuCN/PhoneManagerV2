package syssettings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	StorageKey                  = "system.settings.v1"
	LegacyAMapKey               = "amap.key"
	SecretMask                  = "********"
	MaskedBaselineLabel         = "已配置(已脱敏)"
	AMapSecurityServiceHostPath = "/api/v1/amap/_AMapService"

	DefaultSiteName             = "PhoneManager v2"
	DefaultSiteSubtitle         = "企业级业务手机集中管理与 4G 代理平台"
	DefaultSiteFooter           = "PhoneManager v2 企业级业务手机管理平台"
	DefaultLoginShowApkDownload = true

	DefaultAMapEnabled = true
	DefaultCenterLng   = 114.3
	DefaultCenterLat   = 30.6
	DefaultZoom        = 5

	DefaultAutoCleanupEnabled = true
)

// SiteSettings holds public branding, external access URL, and SOCKS5 defaults.
type SiteSettings struct {
	SiteName               string `json:"siteName"`
	SiteSubtitle           string `json:"siteSubtitle"`
	SiteFooter             string `json:"siteFooter"`
	LoginShowApkDownload   bool   `json:"loginShowApkDownload"`
	ExternalURL            string `json:"externalUrl"`
	Socks5PublicHost       string `json:"socks5PublicHost"`
	Socks5StickyTTLSeconds int    `json:"socks5StickyTtlSeconds"`
}

// MapSettings holds effective map & geocoding configuration (secrets are excluded from JSON).
type MapSettings struct {
	AMapEnabled        bool    `json:"amapEnabled"`
	AMapWebJSKey       string  `json:"amapWebJsKey"`
	AMapSecurityJSCode string  `json:"-"`
	AMapRestKey        string  `json:"-"`
	DefaultCenterLng   float64 `json:"defaultCenterLng"`
	DefaultCenterLat   float64 `json:"defaultCenterLat"`
	DefaultZoom        int     `json:"defaultZoom"`
}

// MapView is the desensitized admin representation of MapSettings.
type MapView struct {
	AMapEnabled           bool    `json:"amapEnabled"`
	AMapWebJSKey          string  `json:"amapWebJsKey"`
	HasAMapSecurityJSCode bool    `json:"hasAmapSecurityJsCode"`
	HasAMapRestKey        bool    `json:"hasAmapRestKey"`
	DefaultCenterLng      float64 `json:"defaultCenterLng"`
	DefaultCenterLat      float64 `json:"defaultCenterLat"`
	DefaultZoom           int     `json:"defaultZoom"`
}

// AuthSettings holds JWT expiration and WebAuthn/Passkey Relying Party settings.
type AuthSettings struct {
	JWTExpireHours int    `json:"jwtExpireHours"`
	RPID           string `json:"rpId"`
	RPOrigin       string `json:"rpOrigin"`
	RPDisplayName  string `json:"rpDisplayName"`
}

// RetentionSettings controls scheduled cleanup and per-table retention days (0 = disabled).
type RetentionSettings struct {
	AutoCleanupEnabled bool `json:"autoCleanupEnabled"`
	StatusHistoryDays  int  `json:"statusHistoryDays"`
	DeviceLogDays      int  `json:"deviceLogDays"`
	ProxyLogDays       int  `json:"proxyLogDays"`
	AuditLogDays       int  `json:"auditLogDays"`
	OpenApiLogDays     int  `json:"openApiLogDays"`
	RecordingDays      int  `json:"recordingDays"`
	AlertHistoryDays   int  `json:"alertHistoryDays"`
	AppEventDays       int  `json:"appEventDays"`
}

// EffectiveSettings is the resolved runtime snapshot across all four settings sections.
type EffectiveSettings struct {
	Site      SiteSettings
	Map       MapSettings
	Auth      AuthSettings
	Retention RetentionSettings
	UpdatedAt time.Time
}

// RetentionConfig converts RetentionSettings into config.RetentionConfig for cleanup workers.
func (e EffectiveSettings) RetentionConfig() config.RetentionConfig {
	return config.RetentionConfig{
		StatusHistoryDays: e.Retention.StatusHistoryDays,
		DeviceLogDays:     e.Retention.DeviceLogDays,
		ProxyLogDays:      e.Retention.ProxyLogDays,
		AuditLogDays:      e.Retention.AuditLogDays,
		OpenApiLogDays:    e.Retention.OpenApiLogDays,
		RecordingDays:     e.Retention.RecordingDays,
		AlertHistoryDays:  e.Retention.AlertHistoryDays,
		AppEventDays:      e.Retention.AppEventDays,
	}
}

// AuthConfig builds a config.AuthConfig combining runtime auth settings with the immutable JWT secret.
func (e EffectiveSettings) AuthConfig(jwtSecret string) config.AuthConfig {
	return config.AuthConfig{
		JWTSecret:        jwtSecret,
		TokenExpireHours: e.Auth.JWTExpireHours,
		RPID:             e.Auth.RPID,
		RPOrigin:         e.Auth.RPOrigin,
		RPDisplayName:    e.Auth.RPDisplayName,
	}
}

// FieldMeta describes provenance and override status for a single setting field.
type FieldMeta struct {
	Source     string `json:"source"`
	Baseline   string `json:"baseline"`
	Overridden bool   `json:"overridden"`
}

// SettingsMeta provides runtime hints, setup.yaml sync status, and per-field provenance.
type SettingsMeta struct {
	RecommendedExternalURL string               `json:"recommendedExternalUrl"`
	RecommendedSocks5Host  string               `json:"recommendedSocks5Host"`
	SetupFileSynced        bool                 `json:"setupFileSynced"`
	UpdatedAt              string               `json:"updatedAt,omitempty"`
	Fields                 map[string]FieldMeta `json:"fields"`
}

// AdminView is the complete desensitized payload returned by GET/PUT/POST /api/v1/system/settings*.
type AdminView struct {
	Site      SiteSettings      `json:"site"`
	Map       MapView           `json:"map"`
	Auth      AuthSettings      `json:"auth"`
	Retention RetentionSettings `json:"retention"`
	Meta      SettingsMeta      `json:"meta"`
}

// BootstrapView exposes non-sensitive branding settings for unauthenticated login/layout pages.
type BootstrapView struct {
	SiteName             string `json:"siteName"`
	SiteSubtitle         string `json:"siteSubtitle"`
	SiteFooter           string `json:"siteFooter"`
	LoginShowApkDownload bool   `json:"loginShowApkDownload"`
}

// MapClientView exposes non-sensitive map rendering config for authenticated device map viewers.
type MapClientView struct {
	AMapEnabled             bool    `json:"amapEnabled"`
	AMapWebJSKey            string  `json:"amapWebJsKey"`
	SecurityProxyEnabled    bool    `json:"securityProxyEnabled"`
	SecurityServiceHostPath string  `json:"securityServiceHostPath"`
	HasRestGeocodeKey       bool    `json:"hasRestGeocodeKey"`
	DefaultCenterLng        float64 `json:"defaultCenterLng"`
	DefaultCenterLat        float64 `json:"defaultCenterLat"`
	DefaultZoom             int     `json:"defaultZoom"`
}

// UpdateRequest supports partial updates across any subset of sections and fields.
type UpdateRequest struct {
	Site      *SiteUpdate      `json:"site"`
	Map       *MapUpdate       `json:"map"`
	Auth      *AuthUpdate      `json:"auth"`
	Retention *RetentionUpdate `json:"retention"`
}

type SiteUpdate struct {
	SiteName               *string `json:"siteName"`
	SiteSubtitle           *string `json:"siteSubtitle"`
	SiteFooter             *string `json:"siteFooter"`
	LoginShowApkDownload   *bool   `json:"loginShowApkDownload"`
	ExternalURL            *string `json:"externalUrl"`
	Socks5PublicHost       *string `json:"socks5PublicHost"`
	Socks5StickyTTLSeconds *int    `json:"socks5StickyTtlSeconds"`
}

type MapUpdate struct {
	AMapEnabled             *bool    `json:"amapEnabled"`
	AMapWebJSKey            *string  `json:"amapWebJsKey"`
	AMapSecurityJSCode      *string  `json:"amapSecurityJsCode"`
	ClearAMapSecurityJSCode bool     `json:"clearAmapSecurityJsCode"`
	AMapRestKey             *string  `json:"amapRestKey"`
	ClearAMapRestKey        bool     `json:"clearAmapRestKey"`
	DefaultCenterLng        *float64 `json:"defaultCenterLng"`
	DefaultCenterLat        *float64 `json:"defaultCenterLat"`
	DefaultZoom             *int     `json:"defaultZoom"`
}

type AuthUpdate struct {
	JWTExpireHours *int    `json:"jwtExpireHours"`
	RPID           *string `json:"rpId"`
	RPOrigin       *string `json:"rpOrigin"`
	RPDisplayName  *string `json:"rpDisplayName"`
}

type RetentionUpdate struct {
	AutoCleanupEnabled *bool `json:"autoCleanupEnabled"`
	StatusHistoryDays  *int  `json:"statusHistoryDays"`
	DeviceLogDays      *int  `json:"deviceLogDays"`
	ProxyLogDays       *int  `json:"proxyLogDays"`
	AuditLogDays       *int  `json:"auditLogDays"`
	OpenApiLogDays     *int  `json:"openApiLogDays"`
	RecordingDays      *int  `json:"recordingDays"`
	AlertHistoryDays   *int  `json:"alertHistoryDays"`
	AppEventDays       *int  `json:"appEventDays"`
}

// persistedOverrides stores only administrator-overridden values in system_settings.
// Nil pointer fields transparently fall back to startup baseline values.
type persistedOverrides struct {
	Site      siteOverrides      `json:"site,omitempty"`
	Map       mapOverrides       `json:"map,omitempty"`
	Auth      authOverrides      `json:"auth,omitempty"`
	Retention retentionOverrides `json:"retention,omitempty"`
}

type siteOverrides struct {
	SiteName               *string `json:"siteName,omitempty"`
	SiteSubtitle           *string `json:"siteSubtitle,omitempty"`
	SiteFooter             *string `json:"siteFooter,omitempty"`
	LoginShowApkDownload   *bool   `json:"loginShowApkDownload,omitempty"`
	ExternalURL            *string `json:"externalUrl,omitempty"`
	Socks5PublicHost       *string `json:"socks5PublicHost,omitempty"`
	Socks5StickyTTLSeconds *int    `json:"socks5StickyTtlSeconds,omitempty"`
}

type mapOverrides struct {
	AMapEnabled        *bool    `json:"amapEnabled,omitempty"`
	AMapWebJSKey       *string  `json:"amapWebJsKey,omitempty"`
	AMapSecurityJSCode *string  `json:"amapSecurityJsCode,omitempty"`
	AMapRestKey        *string  `json:"amapRestKey,omitempty"`
	DefaultCenterLng   *float64 `json:"defaultCenterLng,omitempty"`
	DefaultCenterLat   *float64 `json:"defaultCenterLat,omitempty"`
	DefaultZoom        *int     `json:"defaultZoom,omitempty"`
}

type authOverrides struct {
	JWTExpireHours *int    `json:"jwtExpireHours,omitempty"`
	RPID           *string `json:"rpId,omitempty"`
	RPOrigin       *string `json:"rpOrigin,omitempty"`
	RPDisplayName  *string `json:"rpDisplayName,omitempty"`
}

type retentionOverrides struct {
	AutoCleanupEnabled *bool `json:"autoCleanupEnabled,omitempty"`
	StatusHistoryDays  *int  `json:"statusHistoryDays,omitempty"`
	DeviceLogDays      *int  `json:"deviceLogDays,omitempty"`
	ProxyLogDays       *int  `json:"proxyLogDays,omitempty"`
	AuditLogDays       *int  `json:"auditLogDays,omitempty"`
	OpenApiLogDays     *int  `json:"openApiLogDays,omitempty"`
	RecordingDays      *int  `json:"recordingDays,omitempty"`
	AlertHistoryDays   *int  `json:"alertHistoryDays,omitempty"`
	AppEventDays       *int  `json:"appEventDays,omitempty"`
}

// Manager provides thread-safe, DB-persisted global system settings with startup baseline provenance,
// legacy amap.key migration, atomic setup.yaml synchronization, and in-process hot-reload hooks.
type Manager struct {
	db              *gorm.DB
	dataDir         string
	baseline        EffectiveSettings
	baselineSources map[string]string

	writeMu sync.Mutex // serializes mutations, DB writes, setup.yaml sync, and callbacks
	mu      sync.RWMutex
	ov      persistedOverrides
	eff     EffectiveSettings
	updated time.Time
	hooks   []func(EffectiveSettings)
}

// NewManager initializes a Manager from startup config and loads any saved overrides from system_settings.
func NewManager(db *gorm.DB, cfg *config.Config) (*Manager, error) {
	if db == nil {
		return nil, errors.New("syssettings: db cannot be nil")
	}
	if cfg == nil {
		cfg = config.Default()
	}

	baseline := buildBaseline(cfg)
	sources := buildBaselineSources(cfg)
	dataDir := strings.TrimSpace(cfg.Server.DataDir)
	if dataDir == "" {
		dataDir = "./data"
	}

	m := &Manager{
		db:              db,
		dataDir:         dataDir,
		baseline:        baseline,
		baselineSources: sources,
	}

	if err := m.loadInitial(); err != nil {
		return nil, err
	}
	return m, nil
}

func buildBaseline(cfg *config.Config) EffectiveSettings {
	stickyTTL := cfg.Socks5.StickyTTLSeconds
	if stickyTTL <= 0 {
		stickyTTL = 1800
	}
	jwtHours := cfg.Auth.TokenExpireHours
	if jwtHours <= 0 {
		jwtHours = 72
	}
	rpID := strings.TrimSpace(cfg.Auth.RPID)
	if rpID == "" {
		rpID = "localhost"
	}
	rpOrigin := strings.TrimRight(strings.TrimSpace(cfg.Auth.RPOrigin), "/")
	if rpOrigin == "" {
		rpOrigin = "http://localhost:5000"
	}
	rpDisplay := strings.TrimSpace(cfg.Auth.RPDisplayName)
	if rpDisplay == "" {
		rpDisplay = DefaultSiteName
	}

	return EffectiveSettings{
		Site: SiteSettings{
			SiteName:               DefaultSiteName,
			SiteSubtitle:           DefaultSiteSubtitle,
			SiteFooter:             DefaultSiteFooter,
			LoginShowApkDownload:   DefaultLoginShowApkDownload,
			ExternalURL:            strings.TrimRight(strings.TrimSpace(cfg.Server.ExternalURL), "/"),
			Socks5PublicHost:       strings.TrimSpace(cfg.Socks5.PublicHost),
			Socks5StickyTTLSeconds: stickyTTL,
		},
		Map: MapSettings{
			AMapEnabled:        DefaultAMapEnabled,
			AMapWebJSKey:       strings.TrimSpace(cfg.AMap.WebJSKey),
			AMapSecurityJSCode: strings.TrimSpace(cfg.AMap.SecurityJSCode),
			AMapRestKey:        strings.TrimSpace(cfg.AMap.Key),
			DefaultCenterLng:   DefaultCenterLng,
			DefaultCenterLat:   DefaultCenterLat,
			DefaultZoom:        DefaultZoom,
		},
		Auth: AuthSettings{
			JWTExpireHours: jwtHours,
			RPID:           rpID,
			RPOrigin:       rpOrigin,
			RPDisplayName:  rpDisplay,
		},
		Retention: RetentionSettings{
			AutoCleanupEnabled: DefaultAutoCleanupEnabled,
			StatusHistoryDays:  nonNeg(cfg.Retention.StatusHistoryDays),
			DeviceLogDays:      nonNeg(cfg.Retention.DeviceLogDays),
			ProxyLogDays:       nonNeg(cfg.Retention.ProxyLogDays),
			AuditLogDays:       nonNeg(cfg.Retention.AuditLogDays),
			OpenApiLogDays:     nonNeg(cfg.Retention.OpenApiLogDays),
			RecordingDays:      nonNeg(cfg.Retention.RecordingDays),
			AlertHistoryDays:   nonNeg(cfg.Retention.AlertHistoryDays),
			AppEventDays:       nonNeg(cfg.Retention.AppEventDays),
		},
	}
}

func buildBaselineSources(cfg *config.Config) map[string]string {
	keys := []string{
		"site.siteName",
		"site.siteSubtitle",
		"site.siteFooter",
		"site.loginShowApkDownload",
		"site.externalUrl",
		"site.socks5PublicHost",
		"site.socks5StickyTtlSeconds",
		"map.amapEnabled",
		"map.amapWebJsKey",
		"map.amapSecurityJsCode",
		"map.amapRestKey",
		"map.defaultCenterLng",
		"map.defaultCenterLat",
		"map.defaultZoom",
		"auth.jwtExpireHours",
		"auth.rpId",
		"auth.rpOrigin",
		"auth.rpDisplayName",
		"retention.autoCleanupEnabled",
		"retention.statusHistoryDays",
		"retention.deviceLogDays",
		"retention.proxyLogDays",
		"retention.auditLogDays",
		"retention.openApiLogDays",
		"retention.recordingDays",
		"retention.alertHistoryDays",
		"retention.appEventDays",
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = cfg.Meta.FieldSource(k)
	}
	return out
}

func (m *Manager) loadInitial() error {
	var row model.SystemSetting
	err := m.db.Where(model.SystemSetting{Key: StorageKey}).First(&row).Error
	if err == nil {
		var ov persistedOverrides
		if strings.TrimSpace(row.Value) != "" {
			if uErr := json.Unmarshal([]byte(row.Value), &ov); uErr != nil {
				return fmt.Errorf("parse %s: %w", StorageKey, uErr)
			}
		}
		m.ov = ov
		m.updated = row.UpdatedAt
		m.eff = m.resolve(ov, row.UpdatedAt)
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("load %s: %w", StorageKey, err)
	}

	// First load: smoothly migrate legacy SystemSetting{Key: "amap.key"} if present.
	var ov persistedOverrides
	var migrated bool
	var legacy model.SystemSetting
	if legErr := m.db.Where(model.SystemSetting{Key: LegacyAMapKey}).First(&legacy).Error; legErr == nil {
		if key := strings.TrimSpace(legacy.Value); key != "" {
			if key != m.baseline.Map.AMapRestKey {
				ov.Map.AMapRestKey = strPtr(key)
			} else {
				// Even if equal to baseline, preserve explicitly stored legacy key as DB override
				// so subsequent env removals don't silently lose a previously saved DB key.
				ov.Map.AMapRestKey = strPtr(key)
			}
			migrated = true
		}
	}

	var updatedAt time.Time
	if migrated {
		updatedAt = time.Now().UTC()
		if pErr := m.persistOverridesLocked(ov, updatedAt); pErr != nil {
			return fmt.Errorf("migrate legacy %s: %w", LegacyAMapKey, pErr)
		}
	}
	m.ov = ov
	m.updated = updatedAt
	m.eff = m.resolve(ov, updatedAt)
	return nil
}

// OnChange registers a callback invoked after every Update or Reset with the new EffectiveSettings.
func (m *Manager) OnChange(fn func(EffectiveSettings)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.hooks = append(m.hooks, fn)
	m.mu.Unlock()
}

// GetEffective returns a value copy of the current effective runtime settings.
func (m *Manager) GetEffective() EffectiveSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.eff
}

// GetBootstrapView returns non-sensitive site branding settings for public login/version endpoints.
func (m *Manager) GetBootstrapView() BootstrapView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return BootstrapView{
		SiteName:             m.eff.Site.SiteName,
		SiteSubtitle:         m.eff.Site.SiteSubtitle,
		SiteFooter:           m.eff.Site.SiteFooter,
		LoginShowApkDownload: m.eff.Site.LoginShowApkDownload,
	}
}

// GetMapClientView returns non-sensitive map settings for authenticated device map viewers.
func (m *Manager) GetMapClientView() MapClientView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mp := m.eff.Map
	return MapClientView{
		AMapEnabled:             mp.AMapEnabled,
		AMapWebJSKey:            mp.AMapWebJSKey,
		SecurityProxyEnabled:    mp.AMapWebJSKey != "" && mp.AMapSecurityJSCode != "",
		SecurityServiceHostPath: AMapSecurityServiceHostPath,
		HasRestGeocodeKey:       mp.AMapRestKey != "",
		DefaultCenterLng:        mp.DefaultCenterLng,
		DefaultCenterLat:        mp.DefaultCenterLat,
		DefaultZoom:             mp.DefaultZoom,
	}
}

// GetAdminView builds the full desensitized admin view including field provenance metadata.
func (m *Manager) GetAdminView(recommendedExternalURL, recommendedSocks5Host string, setupFileSynced bool) AdminView {
	m.mu.RLock()
	eff := m.eff
	ov := m.ov
	updated := m.updated
	m.mu.RUnlock()

	updatedStr := ""
	if !updated.IsZero() {
		updatedStr = updated.UTC().Format(time.RFC3339)
	}

	return AdminView{
		Site: eff.Site,
		Map: MapView{
			AMapEnabled:           eff.Map.AMapEnabled,
			AMapWebJSKey:          eff.Map.AMapWebJSKey,
			HasAMapSecurityJSCode: eff.Map.AMapSecurityJSCode != "",
			HasAMapRestKey:        eff.Map.AMapRestKey != "",
			DefaultCenterLng:      eff.Map.DefaultCenterLng,
			DefaultCenterLat:      eff.Map.DefaultCenterLat,
			DefaultZoom:           eff.Map.DefaultZoom,
		},
		Auth:      eff.Auth,
		Retention: eff.Retention,
		Meta: SettingsMeta{
			RecommendedExternalURL: recommendedExternalURL,
			RecommendedSocks5Host:  recommendedSocks5Host,
			SetupFileSynced:        setupFileSynced,
			UpdatedAt:              updatedStr,
			Fields:                 m.buildFieldMeta(ov),
		},
	}
}

// SetupFileExists reports whether {dataDir}/setup.yaml currently exists on disk.
func (m *Manager) SetupFileExists() bool {
	_, err := os.Stat(config.SetupFilePath(m.dataDir))
	return err == nil
}

// Update validates and persists a partial or full settings update, syncs setup.yaml if present,
// and triggers registered OnChange hot-reload callbacks.
func (m *Manager) Update(req UpdateRequest) (EffectiveSettings, bool, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	m.mu.RLock()
	next := cloneOverrides(m.ov)
	m.mu.RUnlock()

	// 1. Validate & apply Site updates
	if req.Site != nil {
		if req.Site.SiteName != nil {
			v := strings.TrimSpace(*req.Site.SiteName)
			if v == "" {
				return EffectiveSettings{}, false, errors.New("平台名称不能为空")
			}
			if len([]rune(v)) > 80 {
				return EffectiveSettings{}, false, errors.New("平台名称长度不能超过 80 个字符")
			}
			setStringOverride(&next.Site.SiteName, v, m.baseline.Site.SiteName)
		}
		if req.Site.SiteSubtitle != nil {
			v := strings.TrimSpace(*req.Site.SiteSubtitle)
			if len([]rune(v)) > 200 {
				return EffectiveSettings{}, false, errors.New("登录页副标题长度不能超过 200 个字符")
			}
			setStringOverride(&next.Site.SiteSubtitle, v, m.baseline.Site.SiteSubtitle)
		}
		if req.Site.SiteFooter != nil {
			v := strings.TrimSpace(*req.Site.SiteFooter)
			if len([]rune(v)) > 200 {
				return EffectiveSettings{}, false, errors.New("页脚文案长度不能超过 200 个字符")
			}
			setStringOverride(&next.Site.SiteFooter, v, m.baseline.Site.SiteFooter)
		}
		if req.Site.LoginShowApkDownload != nil {
			setBoolOverride(&next.Site.LoginShowApkDownload, *req.Site.LoginShowApkDownload, m.baseline.Site.LoginShowApkDownload)
		}
		if req.Site.ExternalURL != nil {
			v := strings.TrimRight(strings.TrimSpace(*req.Site.ExternalURL), "/")
			if v != "" {
				if err := validateHTTPURL(v, "外部访问地址 (ExternalURL)"); err != nil {
					return EffectiveSettings{}, false, err
				}
			}
			setStringOverride(&next.Site.ExternalURL, v, m.baseline.Site.ExternalURL)
		}
		if req.Site.Socks5PublicHost != nil {
			v := strings.TrimSpace(*req.Site.Socks5PublicHost)
			if v != "" {
				if strings.Contains(v, "://") || strings.ContainsAny(v, " \t\r\n/") {
					return EffectiveSettings{}, false, errors.New("SOCKS5 对外展示主机应为纯域名或 IP，请勿包含协议前缀或路径")
				}
			}
			setStringOverride(&next.Site.Socks5PublicHost, v, m.baseline.Site.Socks5PublicHost)
		}
		if req.Site.Socks5StickyTTLSeconds != nil {
			v := *req.Site.Socks5StickyTTLSeconds
			if v < 10 || v > 604800 {
				return EffectiveSettings{}, false, errors.New("SOCKS5 粘性会话默认时长需在 10 ~ 604800 秒之间")
			}
			setIntOverride(&next.Site.Socks5StickyTTLSeconds, v, m.baseline.Site.Socks5StickyTTLSeconds)
		}
	}

	// 2. Validate & apply Map updates
	if req.Map != nil {
		if req.Map.AMapEnabled != nil {
			setBoolOverride(&next.Map.AMapEnabled, *req.Map.AMapEnabled, m.baseline.Map.AMapEnabled)
		}
		if req.Map.AMapWebJSKey != nil {
			v := strings.TrimSpace(*req.Map.AMapWebJSKey)
			if len(v) > 256 {
				return EffectiveSettings{}, false, errors.New("高德 Web 端 JS API Key 长度无效")
			}
			setStringOverride(&next.Map.AMapWebJSKey, v, m.baseline.Map.AMapWebJSKey)
		}
		if req.Map.ClearAMapSecurityJSCode {
			setStringOverride(&next.Map.AMapSecurityJSCode, "", m.baseline.Map.AMapSecurityJSCode)
		} else if req.Map.AMapSecurityJSCode != nil {
			v := strings.TrimSpace(*req.Map.AMapSecurityJSCode)
			if v != "" && v != SecretMask {
				if len(v) > 256 {
					return EffectiveSettings{}, false, errors.New("高德 JS API 安全密钥长度无效")
				}
				setStringOverride(&next.Map.AMapSecurityJSCode, v, m.baseline.Map.AMapSecurityJSCode)
			}
		}
		if req.Map.ClearAMapRestKey {
			setStringOverride(&next.Map.AMapRestKey, "", m.baseline.Map.AMapRestKey)
		} else if req.Map.AMapRestKey != nil {
			v := strings.TrimSpace(*req.Map.AMapRestKey)
			if v != "" && v != SecretMask {
				if len(v) > 256 {
					return EffectiveSettings{}, false, errors.New("高德 Web 服务逆地理编码 Key 长度无效")
				}
				setStringOverride(&next.Map.AMapRestKey, v, m.baseline.Map.AMapRestKey)
			}
		}
		if req.Map.DefaultCenterLng != nil {
			v := *req.Map.DefaultCenterLng
			if v < -180 || v > 180 {
				return EffectiveSettings{}, false, errors.New("默认地图中心经度需在 -180 ~ 180 之间")
			}
			setFloatOverride(&next.Map.DefaultCenterLng, v, m.baseline.Map.DefaultCenterLng)
		}
		if req.Map.DefaultCenterLat != nil {
			v := *req.Map.DefaultCenterLat
			if v < -90 || v > 90 {
				return EffectiveSettings{}, false, errors.New("默认地图中心纬度需在 -90 ~ 90 之间")
			}
			setFloatOverride(&next.Map.DefaultCenterLat, v, m.baseline.Map.DefaultCenterLat)
		}
		if req.Map.DefaultZoom != nil {
			v := *req.Map.DefaultZoom
			if v < 3 || v > 20 {
				return EffectiveSettings{}, false, errors.New("默认地图缩放级别需在 3 ~ 20 之间")
			}
			setIntOverride(&next.Map.DefaultZoom, v, m.baseline.Map.DefaultZoom)
		}
	}

	// 3. Validate & apply Auth updates
	if req.Auth != nil {
		if req.Auth.JWTExpireHours != nil {
			v := *req.Auth.JWTExpireHours
			if v < 1 || v > 720 {
				return EffectiveSettings{}, false, errors.New("JWT 登录令牌有效时长需在 1 ~ 720 小时之间")
			}
			setIntOverride(&next.Auth.JWTExpireHours, v, m.baseline.Auth.JWTExpireHours)
		}
		if req.Auth.RPID != nil {
			v := strings.TrimSpace(*req.Auth.RPID)
			if v == "" {
				return EffectiveSettings{}, false, errors.New("Passkey RPID 不能为空")
			}
			if strings.Contains(v, "://") || strings.ContainsAny(v, " \t\r\n/") {
				return EffectiveSettings{}, false, errors.New("Passkey RPID 应为纯域名或主机名（不含协议与端口）")
			}
			setStringOverride(&next.Auth.RPID, v, m.baseline.Auth.RPID)
		}
		if req.Auth.RPOrigin != nil {
			v := strings.TrimRight(strings.TrimSpace(*req.Auth.RPOrigin), "/")
			if v == "" {
				return EffectiveSettings{}, false, errors.New("Passkey RPOrigin 不能为空")
			}
			if err := validateHTTPURL(v, "Passkey RPOrigin"); err != nil {
				return EffectiveSettings{}, false, err
			}
			setStringOverride(&next.Auth.RPOrigin, v, m.baseline.Auth.RPOrigin)
		}
		if req.Auth.RPDisplayName != nil {
			v := strings.TrimSpace(*req.Auth.RPDisplayName)
			if v == "" {
				return EffectiveSettings{}, false, errors.New("Passkey 显示名称不能为空")
			}
			if len([]rune(v)) > 100 {
				return EffectiveSettings{}, false, errors.New("Passkey 显示名称长度不能超过 100 个字符")
			}
			setStringOverride(&next.Auth.RPDisplayName, v, m.baseline.Auth.RPDisplayName)
		}
	}

	// 4. Validate & apply Retention updates
	if req.Retention != nil {
		if req.Retention.AutoCleanupEnabled != nil {
			setBoolOverride(&next.Retention.AutoCleanupEnabled, *req.Retention.AutoCleanupEnabled, m.baseline.Retention.AutoCleanupEnabled)
		}
		if err := applyRetentionDays(&next.Retention.StatusHistoryDays, req.Retention.StatusHistoryDays, m.baseline.Retention.StatusHistoryDays, "状态快照保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.DeviceLogDays, req.Retention.DeviceLogDays, m.baseline.Retention.DeviceLogDays, "设备日志保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.ProxyLogDays, req.Retention.ProxyLogDays, m.baseline.Retention.ProxyLogDays, "代理访问日志保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.AuditLogDays, req.Retention.AuditLogDays, m.baseline.Retention.AuditLogDays, "操作审计日志保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.OpenApiLogDays, req.Retention.OpenApiLogDays, m.baseline.Retention.OpenApiLogDays, "OpenAPI 调用日志保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.RecordingDays, req.Retention.RecordingDays, m.baseline.Retention.RecordingDays, "远程录屏保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.AlertHistoryDays, req.Retention.AlertHistoryDays, m.baseline.Retention.AlertHistoryDays, "告警历史保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
		if err := applyRetentionDays(&next.Retention.AppEventDays, req.Retention.AppEventDays, m.baseline.Retention.AppEventDays, "应用变更事件保留天数"); err != nil {
			return EffectiveSettings{}, false, err
		}
	}

	return m.commitLocked(next)
}

// Reset restores specified keys or an entire section ("site"|"map"|"auth"|"retention"|"all")
// back to startup baseline defaults (clearing DB overrides).
func (m *Manager) Reset(section string, keys []string) (EffectiveSettings, bool, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	m.mu.RLock()
	next := cloneOverrides(m.ov)
	m.mu.RUnlock()

	if len(keys) > 0 {
		for _, rawKey := range keys {
			k := strings.TrimSpace(rawKey)
			if k == "" {
				continue
			}
			if !resetSingleKey(&next, k) {
				return EffectiveSettings{}, false, fmt.Errorf("不支持重置的配置项: %s", k)
			}
		}
	} else {
		sec := strings.ToLower(strings.TrimSpace(section))
		switch sec {
		case "", "all":
			next = persistedOverrides{}
		case "site":
			next.Site = siteOverrides{}
		case "map":
			next.Map = mapOverrides{}
		case "auth":
			next.Auth = authOverrides{}
		case "retention":
			next.Retention = retentionOverrides{}
		default:
			return EffectiveSettings{}, false, fmt.Errorf("不支持重置的设置板块: %s", section)
		}
	}

	return m.commitLocked(next)
}

func (m *Manager) commitLocked(next persistedOverrides) (EffectiveSettings, bool, error) {
	now := time.Now().UTC()
	if err := m.persistOverridesLocked(next, now); err != nil {
		return EffectiveSettings{}, false, err
	}

	eff := m.resolve(next, now)

	m.mu.Lock()
	m.ov = next
	m.eff = eff
	m.updated = now
	hooks := make([]func(EffectiveSettings), len(m.hooks))
	copy(hooks, m.hooks)
	m.mu.Unlock()

	setupSynced := m.syncSetupFileIfExists(eff)

	for _, fn := range hooks {
		fn(eff)
	}
	return eff, setupSynced, nil
}

func (m *Manager) persistOverridesLocked(ov persistedOverrides, updatedAt time.Time) error {
	raw, err := json.Marshal(ov)
	if err != nil {
		return fmt.Errorf("marshal system settings: %w", err)
	}
	row := model.SystemSetting{
		Key:         StorageKey,
		Value:       string(raw),
		Description: "PhoneManager v2 系统参数设置中心持久化配置",
		UpdatedAt:   updatedAt,
	}
	if err := m.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("save system settings: %w", err)
	}
	return nil
}

func (m *Manager) syncSetupFileIfExists(eff EffectiveSettings) bool {
	ps, err := config.LoadPersistedSetup(m.dataDir)
	if err != nil || ps == nil || !ps.Initialized {
		return false
	}
	ps.Server.ExternalURL = eff.Site.ExternalURL
	ps.Auth.RPID = eff.Auth.RPID
	ps.Auth.RPOrigin = eff.Auth.RPOrigin
	ps.Auth.RPDisplayName = eff.Auth.RPDisplayName
	ps.Socks5.PublicHost = eff.Site.Socks5PublicHost
	ps.Socks5.StickyTTLSeconds = eff.Site.Socks5StickyTTLSeconds

	if err := config.SavePersistedSetup(m.dataDir, ps); err != nil {
		return false
	}
	return true
}

func (m *Manager) resolve(ov persistedOverrides, updatedAt time.Time) EffectiveSettings {
	eff := m.baseline
	eff.UpdatedAt = updatedAt

	if ov.Site.SiteName != nil {
		eff.Site.SiteName = *ov.Site.SiteName
	}
	if ov.Site.SiteSubtitle != nil {
		eff.Site.SiteSubtitle = *ov.Site.SiteSubtitle
	}
	if ov.Site.SiteFooter != nil {
		eff.Site.SiteFooter = *ov.Site.SiteFooter
	}
	if ov.Site.LoginShowApkDownload != nil {
		eff.Site.LoginShowApkDownload = *ov.Site.LoginShowApkDownload
	}
	if ov.Site.ExternalURL != nil {
		eff.Site.ExternalURL = *ov.Site.ExternalURL
	}
	if ov.Site.Socks5PublicHost != nil {
		eff.Site.Socks5PublicHost = *ov.Site.Socks5PublicHost
	}
	if ov.Site.Socks5StickyTTLSeconds != nil {
		eff.Site.Socks5StickyTTLSeconds = *ov.Site.Socks5StickyTTLSeconds
	}

	if ov.Map.AMapEnabled != nil {
		eff.Map.AMapEnabled = *ov.Map.AMapEnabled
	}
	if ov.Map.AMapWebJSKey != nil {
		eff.Map.AMapWebJSKey = *ov.Map.AMapWebJSKey
	}
	if ov.Map.AMapSecurityJSCode != nil {
		eff.Map.AMapSecurityJSCode = *ov.Map.AMapSecurityJSCode
	}
	if ov.Map.AMapRestKey != nil {
		eff.Map.AMapRestKey = *ov.Map.AMapRestKey
	}
	if ov.Map.DefaultCenterLng != nil {
		eff.Map.DefaultCenterLng = *ov.Map.DefaultCenterLng
	}
	if ov.Map.DefaultCenterLat != nil {
		eff.Map.DefaultCenterLat = *ov.Map.DefaultCenterLat
	}
	if ov.Map.DefaultZoom != nil {
		eff.Map.DefaultZoom = *ov.Map.DefaultZoom
	}

	if ov.Auth.JWTExpireHours != nil {
		eff.Auth.JWTExpireHours = *ov.Auth.JWTExpireHours
	}
	if ov.Auth.RPID != nil {
		eff.Auth.RPID = *ov.Auth.RPID
	}
	if ov.Auth.RPOrigin != nil {
		eff.Auth.RPOrigin = *ov.Auth.RPOrigin
	}
	if ov.Auth.RPDisplayName != nil {
		eff.Auth.RPDisplayName = *ov.Auth.RPDisplayName
	}

	if ov.Retention.AutoCleanupEnabled != nil {
		eff.Retention.AutoCleanupEnabled = *ov.Retention.AutoCleanupEnabled
	}
	if ov.Retention.StatusHistoryDays != nil {
		eff.Retention.StatusHistoryDays = *ov.Retention.StatusHistoryDays
	}
	if ov.Retention.DeviceLogDays != nil {
		eff.Retention.DeviceLogDays = *ov.Retention.DeviceLogDays
	}
	if ov.Retention.ProxyLogDays != nil {
		eff.Retention.ProxyLogDays = *ov.Retention.ProxyLogDays
	}
	if ov.Retention.AuditLogDays != nil {
		eff.Retention.AuditLogDays = *ov.Retention.AuditLogDays
	}
	if ov.Retention.OpenApiLogDays != nil {
		eff.Retention.OpenApiLogDays = *ov.Retention.OpenApiLogDays
	}
	if ov.Retention.RecordingDays != nil {
		eff.Retention.RecordingDays = *ov.Retention.RecordingDays
	}
	if ov.Retention.AlertHistoryDays != nil {
		eff.Retention.AlertHistoryDays = *ov.Retention.AlertHistoryDays
	}
	if ov.Retention.AppEventDays != nil {
		eff.Retention.AppEventDays = *ov.Retention.AppEventDays
	}

	return eff
}

func (m *Manager) buildFieldMeta(ov persistedOverrides) map[string]FieldMeta {
	mk := func(key string, baseline string, overridden bool) FieldMeta {
		src := m.baselineSources[key]
		if src == "" {
			src = "default"
		}
		return FieldMeta{
			Source:     src,
			Baseline:   baseline,
			Overridden: overridden,
		}
	}
	maskSecret := func(s string) string {
		if strings.TrimSpace(s) != "" {
			return MaskedBaselineLabel
		}
		return ""
	}

	b := m.baseline
	return map[string]FieldMeta{
		"site.siteName":               mk("site.siteName", b.Site.SiteName, ov.Site.SiteName != nil),
		"site.siteSubtitle":           mk("site.siteSubtitle", b.Site.SiteSubtitle, ov.Site.SiteSubtitle != nil),
		"site.siteFooter":             mk("site.siteFooter", b.Site.SiteFooter, ov.Site.SiteFooter != nil),
		"site.loginShowApkDownload":   mk("site.loginShowApkDownload", strconv.FormatBool(b.Site.LoginShowApkDownload), ov.Site.LoginShowApkDownload != nil),
		"site.externalUrl":            mk("site.externalUrl", b.Site.ExternalURL, ov.Site.ExternalURL != nil),
		"site.socks5PublicHost":       mk("site.socks5PublicHost", b.Site.Socks5PublicHost, ov.Site.Socks5PublicHost != nil),
		"site.socks5StickyTtlSeconds": mk("site.socks5StickyTtlSeconds", strconv.Itoa(b.Site.Socks5StickyTTLSeconds), ov.Site.Socks5StickyTTLSeconds != nil),

		"map.amapEnabled":        mk("map.amapEnabled", strconv.FormatBool(b.Map.AMapEnabled), ov.Map.AMapEnabled != nil),
		"map.amapWebJsKey":       mk("map.amapWebJsKey", b.Map.AMapWebJSKey, ov.Map.AMapWebJSKey != nil),
		"map.amapSecurityJsCode": mk("map.amapSecurityJsCode", maskSecret(b.Map.AMapSecurityJSCode), ov.Map.AMapSecurityJSCode != nil),
		"map.amapRestKey":        mk("map.amapRestKey", maskSecret(b.Map.AMapRestKey), ov.Map.AMapRestKey != nil),
		"map.defaultCenterLng":   mk("map.defaultCenterLng", strconv.FormatFloat(b.Map.DefaultCenterLng, 'f', -1, 64), ov.Map.DefaultCenterLng != nil),
		"map.defaultCenterLat":   mk("map.defaultCenterLat", strconv.FormatFloat(b.Map.DefaultCenterLat, 'f', -1, 64), ov.Map.DefaultCenterLat != nil),
		"map.defaultZoom":        mk("map.defaultZoom", strconv.Itoa(b.Map.DefaultZoom), ov.Map.DefaultZoom != nil),

		"auth.jwtExpireHours": mk("auth.jwtExpireHours", strconv.Itoa(b.Auth.JWTExpireHours), ov.Auth.JWTExpireHours != nil),
		"auth.rpId":           mk("auth.rpId", b.Auth.RPID, ov.Auth.RPID != nil),
		"auth.rpOrigin":       mk("auth.rpOrigin", b.Auth.RPOrigin, ov.Auth.RPOrigin != nil),
		"auth.rpDisplayName":  mk("auth.rpDisplayName", b.Auth.RPDisplayName, ov.Auth.RPDisplayName != nil),

		"retention.autoCleanupEnabled": mk("retention.autoCleanupEnabled", strconv.FormatBool(b.Retention.AutoCleanupEnabled), ov.Retention.AutoCleanupEnabled != nil),
		"retention.statusHistoryDays":  mk("retention.statusHistoryDays", strconv.Itoa(b.Retention.StatusHistoryDays), ov.Retention.StatusHistoryDays != nil),
		"retention.deviceLogDays":      mk("retention.deviceLogDays", strconv.Itoa(b.Retention.DeviceLogDays), ov.Retention.DeviceLogDays != nil),
		"retention.proxyLogDays":       mk("retention.proxyLogDays", strconv.Itoa(b.Retention.ProxyLogDays), ov.Retention.ProxyLogDays != nil),
		"retention.auditLogDays":       mk("retention.auditLogDays", strconv.Itoa(b.Retention.AuditLogDays), ov.Retention.AuditLogDays != nil),
		"retention.openApiLogDays":     mk("retention.openApiLogDays", strconv.Itoa(b.Retention.OpenApiLogDays), ov.Retention.OpenApiLogDays != nil),
		"retention.recordingDays":      mk("retention.recordingDays", strconv.Itoa(b.Retention.RecordingDays), ov.Retention.RecordingDays != nil),
		"retention.alertHistoryDays":   mk("retention.alertHistoryDays", strconv.Itoa(b.Retention.AlertHistoryDays), ov.Retention.AlertHistoryDays != nil),
		"retention.appEventDays":       mk("retention.appEventDays", strconv.Itoa(b.Retention.AppEventDays), ov.Retention.AppEventDays != nil),
	}
}

func resetSingleKey(ov *persistedOverrides, key string) bool {
	switch key {
	case "site.siteName":
		ov.Site.SiteName = nil
	case "site.siteSubtitle":
		ov.Site.SiteSubtitle = nil
	case "site.siteFooter":
		ov.Site.SiteFooter = nil
	case "site.loginShowApkDownload":
		ov.Site.LoginShowApkDownload = nil
	case "site.externalUrl":
		ov.Site.ExternalURL = nil
	case "site.socks5PublicHost":
		ov.Site.Socks5PublicHost = nil
	case "site.socks5StickyTtlSeconds":
		ov.Site.Socks5StickyTTLSeconds = nil

	case "map.amapEnabled":
		ov.Map.AMapEnabled = nil
	case "map.amapWebJsKey":
		ov.Map.AMapWebJSKey = nil
	case "map.amapSecurityJsCode":
		ov.Map.AMapSecurityJSCode = nil
	case "map.amapRestKey":
		ov.Map.AMapRestKey = nil
	case "map.defaultCenterLng":
		ov.Map.DefaultCenterLng = nil
	case "map.defaultCenterLat":
		ov.Map.DefaultCenterLat = nil
	case "map.defaultZoom":
		ov.Map.DefaultZoom = nil

	case "auth.jwtExpireHours":
		ov.Auth.JWTExpireHours = nil
	case "auth.rpId":
		ov.Auth.RPID = nil
	case "auth.rpOrigin":
		ov.Auth.RPOrigin = nil
	case "auth.rpDisplayName":
		ov.Auth.RPDisplayName = nil

	case "retention.autoCleanupEnabled":
		ov.Retention.AutoCleanupEnabled = nil
	case "retention.statusHistoryDays":
		ov.Retention.StatusHistoryDays = nil
	case "retention.deviceLogDays":
		ov.Retention.DeviceLogDays = nil
	case "retention.proxyLogDays":
		ov.Retention.ProxyLogDays = nil
	case "retention.auditLogDays":
		ov.Retention.AuditLogDays = nil
	case "retention.openApiLogDays":
		ov.Retention.OpenApiLogDays = nil
	case "retention.recordingDays":
		ov.Retention.RecordingDays = nil
	case "retention.alertHistoryDays":
		ov.Retention.AlertHistoryDays = nil
	case "retention.appEventDays":
		ov.Retention.AppEventDays = nil
	default:
		return false
	}
	return true
}

func validateHTTPURL(raw, fieldLabel string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s 格式无效: %v", fieldLabel, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%s 必须以 http:// 或 https:// 开头", fieldLabel)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%s 缺少有效主机名", fieldLabel)
	}
	return nil
}

func applyRetentionDays(dst **int, incoming *int, baseline int, label string) error {
	if incoming == nil {
		return nil
	}
	v := *incoming
	if v < 0 || v > 3650 {
		return fmt.Errorf("%s 需在 0 ~ 3650 天之间（0 表示不自动清理）", label)
	}
	setIntOverride(dst, v, baseline)
	return nil
}

func setStringOverride(dst **string, val, baseline string) {
	if val == baseline {
		*dst = nil
		return
	}
	*dst = strPtr(val)
}

func setBoolOverride(dst **bool, val, baseline bool) {
	if val == baseline {
		*dst = nil
		return
	}
	v := val
	*dst = &v
}

func setIntOverride(dst **int, val, baseline int) {
	if val == baseline {
		*dst = nil
		return
	}
	v := val
	*dst = &v
}

func setFloatOverride(dst **float64, val, baseline float64) {
	if val == baseline {
		*dst = nil
		return
	}
	v := val
	*dst = &v
}

func strPtr(s string) *string {
	return &s
}

func nonNeg(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func cloneOverrides(in persistedOverrides) persistedOverrides {
	out := persistedOverrides{}
	out.Site.SiteName = cloneStrPtr(in.Site.SiteName)
	out.Site.SiteSubtitle = cloneStrPtr(in.Site.SiteSubtitle)
	out.Site.SiteFooter = cloneStrPtr(in.Site.SiteFooter)
	out.Site.LoginShowApkDownload = cloneBoolPtr(in.Site.LoginShowApkDownload)
	out.Site.ExternalURL = cloneStrPtr(in.Site.ExternalURL)
	out.Site.Socks5PublicHost = cloneStrPtr(in.Site.Socks5PublicHost)
	out.Site.Socks5StickyTTLSeconds = cloneIntPtr(in.Site.Socks5StickyTTLSeconds)

	out.Map.AMapEnabled = cloneBoolPtr(in.Map.AMapEnabled)
	out.Map.AMapWebJSKey = cloneStrPtr(in.Map.AMapWebJSKey)
	out.Map.AMapSecurityJSCode = cloneStrPtr(in.Map.AMapSecurityJSCode)
	out.Map.AMapRestKey = cloneStrPtr(in.Map.AMapRestKey)
	out.Map.DefaultCenterLng = cloneFloatPtr(in.Map.DefaultCenterLng)
	out.Map.DefaultCenterLat = cloneFloatPtr(in.Map.DefaultCenterLat)
	out.Map.DefaultZoom = cloneIntPtr(in.Map.DefaultZoom)

	out.Auth.JWTExpireHours = cloneIntPtr(in.Auth.JWTExpireHours)
	out.Auth.RPID = cloneStrPtr(in.Auth.RPID)
	out.Auth.RPOrigin = cloneStrPtr(in.Auth.RPOrigin)
	out.Auth.RPDisplayName = cloneStrPtr(in.Auth.RPDisplayName)

	out.Retention.AutoCleanupEnabled = cloneBoolPtr(in.Retention.AutoCleanupEnabled)
	out.Retention.StatusHistoryDays = cloneIntPtr(in.Retention.StatusHistoryDays)
	out.Retention.DeviceLogDays = cloneIntPtr(in.Retention.DeviceLogDays)
	out.Retention.ProxyLogDays = cloneIntPtr(in.Retention.ProxyLogDays)
	out.Retention.AuditLogDays = cloneIntPtr(in.Retention.AuditLogDays)
	out.Retention.OpenApiLogDays = cloneIntPtr(in.Retention.OpenApiLogDays)
	out.Retention.RecordingDays = cloneIntPtr(in.Retention.RecordingDays)
	out.Retention.AlertHistoryDays = cloneIntPtr(in.Retention.AlertHistoryDays)
	out.Retention.AppEventDays = cloneIntPtr(in.Retention.AppEventDays)
	return out
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
