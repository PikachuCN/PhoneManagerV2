package api

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

// SetupServerDeps configures the lightweight HTTP server used before first-run initialization completes.
type SetupServerDeps struct {
	Cfg           *config.Config
	BuildInfo     config.BuildInfo
	BoundHTTPAddr string
	QuickSummary  netdiag.NetworkSummary
	OnComplete    func(nextCfg *config.Config, st *store.Store) error
}

// SetupServer exposes only first-run wizard endpoints, health probes, and SPA assets.
// Every other /api/* request is blocked with HTTP 503 until setup completes.
type SetupServer struct {
	cfg           *config.Config
	buildInfo     config.BuildInfo
	boundHTTPAddr string
	quickSummary  netdiag.NetworkSummary
	startedAt     time.Time
	onComplete    func(nextCfg *config.Config, st *store.Store) error

	mu        sync.Mutex
	completed bool
}

// SetupAdminInput holds superadmin account parameters submitted by the setup wizard.
type SetupAdminInput struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
}

// SetupSiteInput holds initial site, enrollment token, WebAuthn, and SOCKS5 parameters.
type SetupSiteInput struct {
	ExternalURL       string `json:"externalUrl"`
	EnrollmentToken   string `json:"enrollmentToken"`
	RPID              string `json:"rpId"`
	RPOrigin          string `json:"rpOrigin"`
	RPDisplayName     string `json:"rpDisplayName"`
	Socks5Enabled     *bool  `json:"socks5Enabled"`
	Socks5UnifiedAddr string `json:"socks5UnifiedAddr"`
	Socks5PublicHost  string `json:"socks5PublicHost"`
}

// SetupTestDBRequest is the request payload for POST /api/v1/setup/test-db.
type SetupTestDBRequest struct {
	SetupToken string                  `json:"setupToken"`
	Database   store.DBConnectionInput `json:"database"`
}

// SetupCompleteRequest is the request payload for POST /api/v1/setup/complete.
type SetupCompleteRequest struct {
	SetupToken         string                  `json:"setupToken"`
	Database           store.DBConnectionInput `json:"database"`
	AdoptExistingUsers bool                    `json:"adoptExistingUsers"`
	Admin              *SetupAdminInput        `json:"admin"`
	Site               *SetupSiteInput         `json:"site"`
}

func NewSetupServer(deps SetupServerDeps) *SetupServer {
	cfg := deps.Cfg
	if cfg == nil {
		cfg = config.Default()
	}
	return &SetupServer{
		cfg:           cfg,
		buildInfo:     deps.BuildInfo,
		boundHTTPAddr: deps.BoundHTTPAddr,
		quickSummary:  deps.QuickSummary,
		startedAt:     time.Now().UTC(),
		onComplete:    deps.OnComplete,
	}
}

// Router builds the Setup Mode Gin engine.
func (s *SetupServer) Router() *gin.Engine {
	if strings.EqualFold(s.cfg.Server.GinMode, "release") {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(CORSMiddleware())

	v1 := r.Group("/api/v1")
	{
		v1.GET("/system/version", s.handleSystemVersion)
		v1.GET("/system/ping", s.handleSystemPing)
		v1.GET("/auth/bootstrap-status", s.handleBootstrapStatus)
		v1.GET("/setup/status", s.handleSetupStatus)
		v1.POST("/setup/test-db", s.handleSetupTestDB)
		v1.POST("/setup/complete", s.handleSetupComplete)
	}

	registerSPAWithAPIHandler(r, func(c *gin.Context) {
		c.JSON(http.StatusServiceUnavailable, Envelope{
			Code:    503,
			Message: "系统尚未完成初始化配置，请先访问 /setup 完成引导",
			Data:    gin.H{"setupRequired": true},
		})
	})

	return r
}

func (s *SetupServer) isCompleted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.completed
}

func (s *SetupServer) setupTokenRequired() bool {
	return strings.TrimSpace(s.cfg.Setup.SetupToken) != ""
}

func (s *SetupServer) verifySetupToken(reqToken string, c *gin.Context) bool {
	expected := strings.TrimSpace(s.cfg.Setup.SetupToken)
	if expected == "" {
		return true
	}
	provided := strings.TrimSpace(reqToken)
	if provided == "" && c != nil {
		provided = strings.TrimSpace(c.GetHeader("X-Setup-Token"))
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func (s *SetupServer) defaultSQLitePath() string {
	dataDir := strings.TrimSpace(s.cfg.Server.DataDir)
	if dataDir == "" {
		dataDir = "./data"
	}
	return filepath.Join(dataDir, "phonemanager.db")
}

func (s *SetupServer) handleSystemVersion(c *gin.Context) {
	setupReq := !s.isCompleted()
	OK(c, gin.H{
		"name":          "PhoneManager v2",
		"version":       s.buildInfo.Version,
		"commit":        s.buildInfo.Commit,
		"buildTime":     s.buildInfo.BuildTime,
		"goVersion":     runtime.Version(),
		"dbDriver":      "",
		"uptimeSec":     int64(time.Since(s.startedAt).Seconds()),
		"setupRequired": setupReq,
	})
}

func (s *SetupServer) handleSystemPing(c *gin.Context) {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(c.Request.Host)
	}
	viaProxy := c.GetHeader("X-Forwarded-For") != "" ||
		c.GetHeader("X-Real-IP") != "" ||
		c.GetHeader("X-Forwarded-Proto") != "" ||
		c.GetHeader("X-Forwarded-Host") != "" ||
		c.GetHeader("Forwarded") != "" ||
		c.GetHeader("CF-Connecting-IP") != ""

	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{
		"pong":            true,
		"service":         "PhoneManager v2",
		"version":         s.buildInfo.Version,
		"serverTime":      time.Now().UTC().Format(time.RFC3339),
		"clientIp":        c.ClientIP(),
		"host":            host,
		"scheme":          scheme,
		"viaReverseProxy": viaProxy,
	})
}

func (s *SetupServer) handleBootstrapStatus(c *gin.Context) {
	if s.isCompleted() {
		OK(c, gin.H{
			"initialized":          true,
			"setupRequired":        false,
			"setupTokenRequired":   false,
			"passkeyEnabled":       false,
			"hasAgentApk":          false,
			"latestApkVersion":     "",
			"latestApkDownloadUrl": "/api/v1/agent/download-latest",
		})
		return
	}
	OK(c, gin.H{
		"initialized":          false,
		"setupRequired":        true,
		"setupTokenRequired":   s.setupTokenRequired(),
		"passkeyEnabled":       false,
		"hasAgentApk":          false,
		"latestApkVersion":     "",
		"latestApkDownloadUrl": "/api/v1/agent/download-latest",
	})
}

func (s *SetupServer) handleSetupStatus(c *gin.Context) {
	if s.isCompleted() {
		OK(c, gin.H{
			"initialized":   true,
			"setupRequired": false,
		})
		return
	}

	recommendedURL := strings.TrimRight(strings.TrimSpace(s.cfg.Server.ExternalURL), "/")
	if recommendedURL == "" || netdiag.IsLoopbackHost(recommendedURL) {
		if u := strings.TrimRight(strings.TrimSpace(s.quickSummary.RecommendedURL), "/"); u != "" {
			recommendedURL = u
		} else {
			recommendedURL = externalBaseURL(c, s.cfg.Server.ExternalURL)
		}
	}

	recommendedSocks5Host := strings.TrimSpace(s.cfg.Socks5.PublicHost)
	if recommendedSocks5Host == "" || netdiag.IsLoopbackHost(recommendedSocks5Host) {
		switch {
		case strings.TrimSpace(s.quickSummary.Socks5.EffectiveHost) != "":
			recommendedSocks5Host = strings.TrimSpace(s.quickSummary.Socks5.EffectiveHost)
		case strings.TrimSpace(s.quickSummary.RecommendedHost) != "":
			recommendedSocks5Host = strings.TrimSpace(s.quickSummary.RecommendedHost)
		case recommendedURL != "":
			recommendedSocks5Host = netdiag.ExtractHost(recommendedURL)
		}
	}

	suggestedToken := strings.TrimSpace(s.cfg.Setup.InitEnrollmentToken)
	if suggestedToken == "" {
		suggestedToken = store.GenerateRandomEnrollmentToken()
	}

	preconfigured := gin.H{
		"configured":  false,
		"source":      "",
		"driver":      s.cfg.Database.Driver,
		"dsnMasked":   "",
		"hasPassword": false,
	}
	if s.cfg.Meta.DBConfiguredExplicit {
		masked, hasPwd := store.MaskDSN(s.cfg.Database.Driver, s.cfg.Database.DSN)
		preconfigured = gin.H{
			"configured":  true,
			"source":      s.cfg.Meta.DBSource,
			"driver":      s.cfg.Database.Driver,
			"dsnMasked":   masked,
			"hasPassword": hasPwd,
		}
	}

	defaultExternalURL := strings.TrimRight(strings.TrimSpace(s.cfg.Server.ExternalURL), "/")
	if defaultExternalURL == "" {
		defaultExternalURL = recommendedURL
	}
	defaultRPID := strings.TrimSpace(s.cfg.Auth.RPID)
	defaultRPOrigin := strings.TrimRight(strings.TrimSpace(s.cfg.Auth.RPOrigin), "/")
	if defaultExternalURL != "" {
		derivedID, derivedOrigin := config.DeriveWebAuthnFromURL(defaultExternalURL)
		if (defaultRPID == "" || strings.EqualFold(defaultRPID, "localhost")) && derivedID != "" {
			defaultRPID = derivedID
		}
		if (defaultRPOrigin == "" || isDefaultLocalhostOrigin(defaultRPOrigin)) && derivedOrigin != "" {
			defaultRPOrigin = derivedOrigin
		}
	}
	defaultRPDisplayName := strings.TrimSpace(s.cfg.Auth.RPDisplayName)
	if defaultRPDisplayName == "" {
		defaultRPDisplayName = "PhoneManager v2"
	}
	defaultSocks5Host := strings.TrimSpace(s.cfg.Socks5.PublicHost)
	if defaultSocks5Host == "" {
		defaultSocks5Host = recommendedSocks5Host
	}

	OK(c, gin.H{
		"initialized":              false,
		"setupRequired":            true,
		"setupTokenRequired":       s.setupTokenRequired(),
		"dataDir":                  s.cfg.Server.DataDir,
		"defaultSqlitePath":        s.defaultSQLitePath(),
		"recommendedExternalUrl":   recommendedURL,
		"recommendedSocks5Host":    recommendedSocks5Host,
		"suggestedEnrollmentToken": suggestedToken,
		"preconfiguredDb":          preconfigured,
		"defaults": gin.H{
			"externalUrl":       defaultExternalURL,
			"rpId":              defaultRPID,
			"rpOrigin":          defaultRPOrigin,
			"rpDisplayName":     defaultRPDisplayName,
			"socks5Enabled":     s.cfg.Socks5.Enabled,
			"socks5UnifiedAddr": s.cfg.Socks5.UnifiedAddr,
			"socks5PublicHost":  defaultSocks5Host,
		},
	})
}

func (s *SetupServer) resolveDBConfig(input store.DBConnectionInput) (config.DatabaseConfig, error) {
	if input.UsePreconfigured {
		if !s.cfg.Meta.DBConfiguredExplicit {
			return config.DatabaseConfig{}, errors.New("未检测到预配置的数据库连接，请手动填写数据库配置")
		}
		return config.DatabaseConfig{
			Driver:       s.cfg.Database.Driver,
			DSN:          s.cfg.Database.DSN,
			MaxOpenConns: s.cfg.Database.MaxOpenConns,
			MaxIdleConns: s.cfg.Database.MaxIdleConns,
		}, nil
	}

	driver, dsn, err := store.BuildDSN(input, s.defaultSQLitePath())
	if err != nil {
		return config.DatabaseConfig{}, err
	}
	return config.DatabaseConfig{
		Driver:       driver,
		DSN:          dsn,
		MaxOpenConns: s.cfg.Database.MaxOpenConns,
		MaxIdleConns: s.cfg.Database.MaxIdleConns,
	}, nil
}

func (s *SetupServer) handleSetupTestDB(c *gin.Context) {
	if s.isCompleted() {
		Forbidden(c, "系统已完成初始化，初始化接口已永久锁定")
		return
	}

	var req SetupTestDBRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请求参数格式错误")
		return
	}
	if !s.verifySetupToken(req.SetupToken, c) {
		Forbidden(c, "初始化口令不正确，请核对 PM_SETUP_TOKEN 环境变量")
		return
	}

	dbCfg, err := s.resolveDBConfig(req.Database)
	if err != nil {
		drv, _ := store.NormalizeDriver(req.Database.Driver)
		OK(c, store.DatabaseProbeResult{
			Connected: false,
			Driver:    drv,
			Error:     err.Error(),
		})
		return
	}

	res := store.ProbeDatabase(c.Request.Context(), dbCfg, store.ProbeOptions{
		AllowCreateSQLiteDir: true,
		Timeout:              8 * time.Second,
	})
	OK(c, res)
}

func (s *SetupServer) handleSetupComplete(c *gin.Context) {
	var req SetupCompleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请求参数格式错误")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.completed {
		Forbidden(c, "系统已完成初始化，初始化接口已永久锁定")
		return
	}
	if !s.verifySetupToken(req.SetupToken, c) {
		Forbidden(c, "初始化口令不正确，请核对 PM_SETUP_TOKEN 环境变量")
		return
	}

	dbCfg, err := s.resolveDBConfig(req.Database)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}

	probe := store.ProbeDatabase(c.Request.Context(), dbCfg, store.ProbeOptions{
		AllowCreateSQLiteDir: true,
		Timeout:              8 * time.Second,
	})
	if !probe.Connected {
		BadRequest(c, "数据库连接测试失败: "+probe.Error)
		return
	}
	if !probe.Writable {
		BadRequest(c, "目标数据库当前不可写，请检查目录权限或数据库用户写权限")
		return
	}

	if req.AdoptExistingUsers {
		if !probe.HasExistingSchema || probe.ExistingUsersCount == 0 {
			BadRequest(c, "目标数据库中未检测到已有用户数据，无法启用接管模式，请创建新管理员")
			return
		}
	} else {
		if req.Admin == nil {
			BadRequest(c, "请填写超级管理员账号信息")
			return
		}
		if !store.ValidateAdminUsername(req.Admin.Username) {
			BadRequest(c, "管理员用户名需为 3~32 位字母、数字、下划线或短横线")
			return
		}
		if len(req.Admin.Password) < 8 {
			BadRequest(c, "管理员密码长度至少 8 位")
			return
		}
	}

	// Validate and merge site settings
	externalURL := strings.TrimRight(strings.TrimSpace(s.cfg.Server.ExternalURL), "/")
	enrollmentToken := strings.TrimSpace(s.cfg.Setup.InitEnrollmentToken)
	rpID := strings.TrimSpace(s.cfg.Auth.RPID)
	rpOrigin := strings.TrimRight(strings.TrimSpace(s.cfg.Auth.RPOrigin), "/")
	rpDisplayName := strings.TrimSpace(s.cfg.Auth.RPDisplayName)
	socks5Enabled := s.cfg.Socks5.Enabled
	socks5UnifiedAddr := s.cfg.Socks5.UnifiedAddr
	socks5PublicHost := strings.TrimSpace(s.cfg.Socks5.PublicHost)

	if req.Site != nil {
		if ext := strings.TrimRight(strings.TrimSpace(req.Site.ExternalURL), "/"); ext != "" {
			if err := validateHTTPURL(ext); err != nil {
				BadRequest(c, "外部访问地址格式无效，需以 http:// 或 https:// 开头并包含有效主机名")
				return
			}
			externalURL = ext
		}
		if tok := strings.TrimSpace(req.Site.EnrollmentToken); tok != "" {
			enrollmentToken = tok
		}
		if v := strings.TrimSpace(req.Site.RPID); v != "" {
			rpID = v
		}
		if v := strings.TrimRight(strings.TrimSpace(req.Site.RPOrigin), "/"); v != "" {
			rpOrigin = v
		}
		if v := strings.TrimSpace(req.Site.RPDisplayName); v != "" {
			rpDisplayName = v
		}
		if req.Site.Socks5Enabled != nil {
			socks5Enabled = *req.Site.Socks5Enabled
		}
		if addr := strings.TrimSpace(req.Site.Socks5UnifiedAddr); addr != "" {
			normAddr, err := validateListenAddr(addr)
			if err != nil {
				BadRequest(c, "SOCKS5 监听地址格式无效: "+err.Error())
				return
			}
			socks5UnifiedAddr = normAddr
		}
		if host := strings.TrimSpace(req.Site.Socks5PublicHost); host != "" {
			socks5PublicHost = host
		}
	}

	// Auto-derive RPID & RPOrigin from externalURL when blank or default localhost
	if externalURL != "" {
		derivedID, derivedOrigin := config.DeriveWebAuthnFromURL(externalURL)
		if (rpID == "" || strings.EqualFold(rpID, "localhost")) && derivedID != "" {
			rpID = derivedID
		}
		if (rpOrigin == "" || isDefaultLocalhostOrigin(rpOrigin)) && derivedOrigin != "" {
			rpOrigin = derivedOrigin
		}
	}
	if rpOrigin != "" {
		if err := validateHTTPURL(rpOrigin); err != nil {
			BadRequest(c, "Passkey RP Origin 格式无效，需以 http:// 或 https:// 开头")
			return
		}
	}
	if rpDisplayName == "" {
		rpDisplayName = "PhoneManager v2"
	}

	// Open target DB, run AutoMigrate and SeedInitialSetup
	st, err := store.Open(dbCfg)
	if err != nil {
		BadRequest(c, "打开并迁移目标数据库失败: "+err.Error())
		return
	}
	handOffStore := false
	defer func() {
		if !handOffStore {
			_ = st.Close()
		}
	}()

	seedOpts := store.SetupSeedOptions{
		AdoptExistingUsers: req.AdoptExistingUsers,
		EnrollmentToken:    enrollmentToken,
	}
	if !req.AdoptExistingUsers && req.Admin != nil {
		seedOpts.AdminUsername = strings.TrimSpace(req.Admin.Username)
		seedOpts.AdminPassword = req.Admin.Password
		seedOpts.AdminDisplayName = strings.TrimSpace(req.Admin.DisplayName)
		seedOpts.AdminEmail = strings.TrimSpace(req.Admin.Email)
		seedOpts.AdminPhone = strings.TrimSpace(req.Admin.Phone)
	}

	createdAdmin, err := st.SeedInitialSetup(seedOpts)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}

	socks5EnabledCopy := socks5Enabled
	ps := &config.PersistedSetup{
		Initialized:   true,
		InitializedAt: time.Now().UTC().Format(time.RFC3339),
		Database: config.PersistedDatabase{
			Driver:       dbCfg.Driver,
			DSN:          dbCfg.DSN,
			MaxOpenConns: dbCfg.MaxOpenConns,
			MaxIdleConns: dbCfg.MaxIdleConns,
		},
		Server: config.PersistedServer{
			ExternalURL: externalURL,
		},
		Auth: config.PersistedAuth{
			RPID:          rpID,
			RPOrigin:      rpOrigin,
			RPDisplayName: rpDisplayName,
		},
		Socks5: config.PersistedSocks5{
			Enabled:     &socks5EnabledCopy,
			UnifiedAddr: socks5UnifiedAddr,
			PublicHost:  socks5PublicHost,
		},
	}

	if err := config.SavePersistedSetup(s.cfg.Server.DataDir, ps); err != nil {
		ServerError(c, "保存初始化配置文件失败: "+err.Error())
		return
	}

	nextCfg := *s.cfg
	config.ApplyPersistedSetup(&nextCfg, ps)
	nextCfg.Meta.SetupFileLoaded = true
	nextCfg.Meta.SetupFilePath = config.SetupFilePath(nextCfg.Server.DataDir)
	nextCfg.Meta.DBSource = "setup.yaml"

	// Trigger in-process hot-boot and atomic router swap
	if s.onComplete != nil {
		if err := s.onComplete(&nextCfg, st); err != nil {
			_ = os.Remove(config.SetupFilePath(s.cfg.Server.DataDir))
			ServerError(c, "初始化已完成但热启动业务服务失败: "+err.Error())
			return
		}
		handOffStore = true
	}
	s.completed = true

	if req.AdoptExistingUsers || createdAdmin == nil {
		OK(c, gin.H{
			"initialized": true,
			"dbDriver":    st.Driver,
			"autoLogin":   false,
		})
		return
	}

	// Issue immediate JWT for the newly created superadmin
	now := time.Now().UTC()
	_ = st.DB.Model(&model.SysUser{}).Where("id = ?", createdAdmin.ID).Updates(map[string]any{
		"last_login_at": now,
		"last_login_ip": c.ClientIP(),
	}).Error

	jwtMgr := auth.NewJWTManager(nextCfg.Auth.JWTSecret, nextCfg.Auth.TokenExpireHours)
	token, exp, err := jwtMgr.Generate(createdAdmin.ID, createdAdmin.Username, createdAdmin.IsSuperAdmin)
	if err != nil {
		OK(c, gin.H{
			"initialized": true,
			"dbDriver":    st.Driver,
			"autoLogin":   false,
		})
		return
	}
	access, err := auth.LoadUserAccess(st.DB, createdAdmin.ID)
	if err != nil {
		OK(c, gin.H{
			"initialized": true,
			"dbDriver":    st.Driver,
			"autoLogin":   false,
		})
		return
	}

	OK(c, gin.H{
		"initialized": true,
		"dbDriver":    st.Driver,
		"autoLogin":   true,
		"token":       token,
		"expiresAt":   exp,
		"user":        buildUserProfile(access),
	})
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return errors.New("scheme must be http or https")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return errors.New("missing hostname")
	}
	return nil
}

func validateListenAddr(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("地址不能为空")
	}
	if port, err := strconv.Atoi(s); err == nil {
		if port < 1 || port > 65535 {
			return "", fmt.Errorf("端口号必须在 1~65535 之间: %d", port)
		}
		return ":" + strconv.Itoa(port), nil
	}
	_, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", errors.New("需使用 :端口 或 主机:端口 格式")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("端口号无效: %s", portStr)
	}
	return s, nil
}

func isDefaultLocalhostOrigin(origin string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
	if trimmed == "" || trimmed == "http://localhost:5000" || trimmed == "http://127.0.0.1:5000" {
		return true
	}
	return netdiag.IsLoopbackHost(trimmed)
}
