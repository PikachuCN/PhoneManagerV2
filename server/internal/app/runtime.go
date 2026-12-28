package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/syssettings"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"github.com/xtaci/smux"
)

// SwitchableHandler is a lock-free concurrent HTTP handler switcher backed by atomic.Pointer.
// It allows hot-swapping from SetupServer to the production Router on the exact same listener.
type SwitchableHandler struct {
	current atomic.Pointer[http.Handler]
}

func NewSwitchableHandler(initial http.Handler) *SwitchableHandler {
	h := &SwitchableHandler{}
	if initial != nil {
		h.Swap(initial)
	}
	return h
}

func (h *SwitchableHandler) Swap(next http.Handler) {
	if next == nil {
		return
	}
	h.current.Store(&next)
}

func (h *SwitchableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ptr := h.current.Load()
	if ptr == nil || *ptr == nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	(*ptr).ServeHTTP(w, r)
}

// StartupResult describes the outcome of startup initialization detection.
type StartupResult struct {
	NeedsSetup    bool
	Reason        string // "setup_file" | "existing_db" | "headless_init" | "fresh_deploy"
	ExistingStore *store.Store
	HeadlessAdmin string
}

// CheckNeedsSetup inspects setup.yaml and the configured database (without creating any SQLite file)
// to determine whether first-run initialization is still required.
func CheckNeedsSetup(ctx context.Context, cfg *config.Config) (bool, string, error) {
	if cfg == nil {
		return true, "fresh_deploy", errors.New("nil config")
	}

	// (a) {DataDir}/setup.yaml exists with initialized=true -> Normal Mode
	if cfg.Meta.SetupFileLoaded {
		return false, "setup_file", nil
	}
	if ps, err := config.LoadPersistedSetup(cfg.Server.DataDir); err != nil {
		return true, "", err
	} else if ps != nil && ps.Initialized {
		config.ApplyPersistedSetup(cfg, ps)
		cfg.Meta.SetupFileLoaded = true
		cfg.Meta.SetupFilePath = config.SetupFilePath(cfg.Server.DataDir)
		return false, "setup_file", nil
	}

	// (b) Existing DB already has sys_users > 0 -> Normal Mode (smooth legacy upgrade!)
	// AllowCreateSQLiteDir=false guarantees a missing SQLite file is NEVER created here.
	probe := store.ProbeDatabase(ctx, cfg.Database, store.ProbeOptions{
		AllowCreateSQLiteDir: false,
		Timeout:              8 * time.Second,
	})
	if probe.Connected && probe.HasExistingSchema && probe.ExistingUsersCount > 0 {
		return false, "existing_db", nil
	}

	return true, "fresh_deploy", nil
}

// RunHeadlessSetupIfConfigured executes unattended initialization when PM_INIT_ADMIN_USER
// and PM_INIT_ADMIN_PASSWORD are provided. Returns (store, ranHeadless, err).
func RunHeadlessSetupIfConfigured(ctx context.Context, cfg *config.Config) (*store.Store, bool, error) {
	if cfg == nil {
		return nil, false, errors.New("nil config")
	}
	user := strings.TrimSpace(cfg.Setup.InitAdminUser)
	pwd := cfg.Setup.InitAdminPassword
	if user == "" && pwd == "" {
		return nil, false, nil
	}
	if user == "" || pwd == "" {
		return nil, false, errors.New("无人值守初始化需同时设置 PM_INIT_ADMIN_USER 与 PM_INIT_ADMIN_PASSWORD")
	}
	if !store.ValidateAdminUsername(user) {
		return nil, false, fmt.Errorf("PM_INIT_ADMIN_USER (%q) 无效：需为 3~32 位字母、数字、下划线或短横线", user)
	}
	if len(pwd) < 8 {
		return nil, false, errors.New("PM_INIT_ADMIN_PASSWORD 长度至少为 8 位")
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		return nil, false, fmt.Errorf("无人值守初始化打开数据库失败: %w", err)
	}
	if _, err := st.SeedInitialSetup(store.SetupSeedOptions{
		AdminUsername:    user,
		AdminPassword:    pwd,
		AdminDisplayName: strings.TrimSpace(cfg.Setup.InitAdminDisplayName),
		EnrollmentToken:  strings.TrimSpace(cfg.Setup.InitEnrollmentToken),
	}); err != nil {
		_ = st.Close()
		return nil, false, fmt.Errorf("无人值守初始化写入管理员失败: %w", err)
	}

	rpID := strings.TrimSpace(cfg.Auth.RPID)
	rpOrigin := strings.TrimRight(strings.TrimSpace(cfg.Auth.RPOrigin), "/")
	if ext := strings.TrimRight(strings.TrimSpace(cfg.Server.ExternalURL), "/"); ext != "" {
		derivedID, derivedOrigin := config.DeriveWebAuthnFromURL(ext)
		if (rpID == "" || strings.EqualFold(rpID, "localhost")) && derivedID != "" {
			rpID = derivedID
		}
		if (rpOrigin == "" || strings.EqualFold(rpOrigin, "http://localhost:5000") || netdiag.IsLoopbackHost(rpOrigin)) && derivedOrigin != "" {
			rpOrigin = derivedOrigin
		}
	}
	rpDisplayName := strings.TrimSpace(cfg.Auth.RPDisplayName)
	if rpDisplayName == "" {
		rpDisplayName = "PhoneManager v2"
	}

	socksEnabled := cfg.Socks5.Enabled
	ps := &config.PersistedSetup{
		Initialized:   true,
		InitializedAt: time.Now().UTC().Format(time.RFC3339),
		Database: config.PersistedDatabase{
			Driver:       cfg.Database.Driver,
			DSN:          cfg.Database.DSN,
			MaxOpenConns: cfg.Database.MaxOpenConns,
			MaxIdleConns: cfg.Database.MaxIdleConns,
		},
		Server: config.PersistedServer{
			ExternalURL: cfg.Server.ExternalURL,
		},
		Auth: config.PersistedAuth{
			RPID:          rpID,
			RPOrigin:      rpOrigin,
			RPDisplayName: rpDisplayName,
		},
		Socks5: config.PersistedSocks5{
			Enabled:     &socksEnabled,
			UnifiedAddr: cfg.Socks5.UnifiedAddr,
			PublicHost:  cfg.Socks5.PublicHost,
		},
	}
	if err := config.SavePersistedSetup(cfg.Server.DataDir, ps); err != nil {
		_ = st.Close()
		return nil, false, fmt.Errorf("无人值守初始化写入 setup.yaml 失败: %w", err)
	}

	config.ApplyPersistedSetup(cfg, ps)
	cfg.Meta.SetupFileLoaded = true
	cfg.Meta.SetupFilePath = config.SetupFilePath(cfg.Server.DataDir)
	return st, true, nil
}

// PrepareStartup executes the full startup detection order:
// (a) setup.yaml -> (b) existing DB with sys_users > 0 -> (c) PM_INIT_ADMIN_* headless init -> (d) Setup Mode.
func PrepareStartup(ctx context.Context, cfg *config.Config) (*StartupResult, error) {
	needsSetup, reason, err := CheckNeedsSetup(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if !needsSetup {
		return &StartupResult{
			NeedsSetup: false,
			Reason:     reason,
		}, nil
	}

	st, ranHeadless, err := RunHeadlessSetupIfConfigured(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if ranHeadless {
		return &StartupResult{
			NeedsSetup:    false,
			Reason:        "headless_init",
			ExistingStore: st,
			HeadlessAdmin: strings.TrimSpace(cfg.Setup.InitAdminUser),
		}, nil
	}

	return &StartupResult{
		NeedsSetup: true,
		Reason:     "fresh_deploy",
	}, nil
}

// BootOptions configures Boot for constructing the full business Runtime.
type BootOptions struct {
	Cfg                 *config.Config
	BuildInfo           config.BuildInfo
	BoundHTTPAddr       string
	ExistingStore       *store.Store // Optional: reuse already-opened store from setup hot-boot
	SkipNetworkSummary  bool         // Optional: speed up unit tests
	SkipBackgroundSched bool         // Optional: avoid background goroutines in fast unit tests
}

// Runtime owns all business domain services, listeners, and the production Gin router.
type Runtime struct {
	Cfg          *config.Config
	Store        *store.Store
	JWT          *auth.JWTManager
	Passkeys     *auth.PasskeyService
	SysSettings  *syssettings.Manager
	Geocoder     *worker.Geocoder
	Geo          *netiputil.GeoResolver
	Snapshots    *remote.SnapshotStore
	Hub          *tunnel.Hub
	SocksSrv     *socks5.Server
	PortMgr      *socks5.PortManager
	WebAdbGW     *remote.WebAdbGateway
	WirelessAdb  *remote.WirelessAdbManager
	AccHub       *remote.AccessibilityHub
	OtaSvc       *ota.Service
	McmsSvc      *mcms.SyncService
	CfgCache     *worker.RemoteConfigCache
	QuotaGuard   *worker.TrafficQuotaGuard
	HbProc       *worker.HeartbeatProcessor
	AlertEval    *worker.AlertEvaluator
	PhoneProbes  *netdiag.PhoneProbeStore
	Scheduler    *worker.Scheduler
	Server       *api.Server
	Router       *gin.Engine
	QuickSummary netdiag.NetworkSummary
	EffectiveURL string

	bootstrapCleanupCancel context.CancelFunc
	shutdownOnce           sync.Once
}

// Boot initializes and starts all production PhoneManager v2 business services.
func Boot(opts BootOptions) (*Runtime, error) {
	if opts.Cfg == nil {
		return nil, errors.New("boot config cannot be nil")
	}
	cfg := opts.Cfg

	st := opts.ExistingStore
	openedHere := false
	if st == nil {
		var err error
		st, err = store.Open(cfg.Database)
		if err != nil {
			return nil, fmt.Errorf("open database (%s): %w", cfg.Database.Driver, err)
		}
		openedHere = true
	}

	// Ensure base RBAC catalog / system roles / default group / market names / remote configs exist.
	// NEVER calls Seed() so deleted/changed admin123 credentials are never resurrected.
	if err := st.SeedBase(); err != nil {
		if openedHere {
			_ = st.Close()
		}
		return nil, fmt.Errorf("seed base database: %w", err)
	}

	sysSettings, err := syssettings.NewManager(st.DB, cfg)
	if err != nil {
		if openedHere {
			_ = st.Close()
		}
		return nil, fmt.Errorf("init system settings: %w", err)
	}
	eff := sysSettings.GetEffective()

	jwtMgr := auth.NewJWTManager(cfg.Auth.JWTSecret, eff.Auth.JWTExpireHours)
	passkeySvc, err := auth.NewPasskeyService(st.DB, eff.AuthConfig(cfg.Auth.JWTSecret))
	if err != nil {
		log.Printf("[boot] webauthn passkey disabled: %v", err)
	}

	geoResolver := netiputil.NewGeoResolver(filepath.Join(cfg.Server.DataDir, "geo"))
	snapshotStore := remote.NewSnapshotStore(filepath.Join(cfg.Server.DataDir, "snapshots"))

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)

	socksCfg := cfg.Socks5
	socksCfg.PublicHost = eff.Site.Socks5PublicHost
	socksCfg.StickyTTLSeconds = eff.Site.Socks5StickyTTLSeconds

	hub := tunnel.NewHub()
	socksSrv := socks5.NewServer(st.DB, hub, socksCfg)
	socksSrv.SetQuotaChecker(quotaGuard)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, socksCfg)
	portMgr.SetGeoResolver(geoResolver)
	portMgr.SetQuotaChecker(quotaGuard)

	if err := socksSrv.Start(); err != nil {
		log.Printf("[socks5] start unified listener (%s) failed: %v", cfg.Socks5.UnifiedAddr, err)
	} else if cfg.Socks5.Enabled {
		log.Printf("[socks5] unified smart-routing server listening on %s", socksSrv.Addr())
	}
	if err := portMgr.SyncAllFromDB(); err != nil {
		log.Printf("[socks5] sync dedicated ports failed: %v", err)
	}

	var quickSummary netdiag.NetworkSummary
	if !opts.SkipNetworkSummary {
		summaryCtx, summaryCancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		quickSummary = netdiag.CollectQuickSummary(summaryCtx, netdiag.SummaryOptions{
			RawHTTPAddr:       cfg.Server.HttpAddr,
			BoundHTTPAddr:     opts.BoundHTTPAddr,
			ExternalURL:       eff.Site.ExternalURL,
			Socks5Enabled:     cfg.Socks5.Enabled,
			Socks5UnifiedAddr: cfg.Socks5.UnifiedAddr,
			Socks5BoundAddr:   socksSrv.Addr(),
			Socks5PublicHost:  eff.Site.Socks5PublicHost,
			Socks5PortPoolMin: cfg.Socks5.PortPoolMin,
			Socks5PortPoolMax: cfg.Socks5.PortPoolMax,
			TunnelTLSAddr:     cfg.Server.TunnelTLSAddr,
		})
		summaryCancel()
	}

	resolveEffectiveURL := func(configured string) string {
		u := strings.TrimRight(strings.TrimSpace(configured), "/")
		if (u == "" || netdiag.IsLoopbackHost(u)) && quickSummary.RecommendedURL != "" {
			return quickSummary.RecommendedURL
		}
		return u
	}
	effectiveExternalURL := resolveEffectiveURL(eff.Site.ExternalURL)

	adbKeyMgr := remote.NewAdbKeyManager(cfg.Server.DataDir)
	wirelessAdb := remote.NewWirelessAdbManager(st.DB, hub, adbKeyMgr)
	webAdbGW := remote.NewWebAdbGateway(st.DB, hub)
	webAdbGW.SetWirelessManager(wirelessAdb)
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	accHub.SetSnapshotStore(snapshotStore)

	otaSvc := ota.NewService(st.DB, hub, filepath.Join(cfg.Server.DataDir, "apks"))
	otaSvc.SetDataDir(cfg.Server.DataDir)
	otaSvc.SetExternalURL(effectiveExternalURL)
	otaSvc.SetGitHubDefaults(cfg.GitHub.Repo, cfg.GitHub.Token, cfg.GitHub.APIBase)
	if ksInfo, ksErr := otaSvc.EnsureEnterpriseKeystore(); ksErr != nil {
		log.Printf("[boot] ensure enterprise keystore failed: %v", ksErr)
	} else {
		log.Printf("[boot] enterprise keystore ready: alias=%s autoGenerated=%v checksum=%s", ksInfo.Alias, ksInfo.AutoGenerated, ksInfo.SignatureChecksum)
	}

	mcmsSvc := mcms.NewSyncService(st.DB)
	geocoder := worker.NewGeocoder(st.DB, eff.Map.AMapRestKey)
	geocoder.SetAPIKey(eff.Map.AMapRestKey)
	ipIntel := worker.NewIPIntelService(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, geocoder, ipIntel, effectiveExternalURL)
	hbProc.SetGeoResolver(geoResolver)
	hbProc.SetQuotaGuard(quotaGuard)
	hbProc.SetWirelessAdbReporter(wirelessAdb.UpdateHeartbeatEndpoint)
	alertEval := worker.NewAlertEvaluator(st.DB, hub)
	alertEval.SetQuotaGuard(quotaGuard)

	// Wire Tunnel Hub callbacks
	hub.OnConnect = func(sess *tunnel.AgentSession) {
		now := time.Now().UTC()
		_ = st.DB.Model(&model.Device{}).Where("id = ?", sess.DeviceID).Update("last_online_at", now).Error
		if sess.DeviceID > 0 && portMgr != nil {
			portMgr.EnsureDevicePortIfAuto(sess.DeviceID)
		}
		log.Printf("[tunnel] device connected: id=%d uuid=%s remote=%s", sess.DeviceID, sess.DeviceUUID, sess.RemoteAddr)
	}
	hub.OnDisconnect = func(sess *tunnel.AgentSession) {
		log.Printf("[tunnel] device disconnected: id=%d uuid=%s", sess.DeviceID, sess.DeviceUUID)
	}
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return hbProc.ProcessHeartbeat(sess, payload)
	}
	hub.OnCommandAck = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		hbProc.HandleCommandAck(sess.DeviceID, payload)
	}
	hub.OnLogs = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		hbProc.HandleLogs(sess, payload)
	}
	hub.OnAccMessage = func(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
		accHub.HandleAgentMessage(sess, msg)
	}
	hub.OnProjectionStream = func(sess *tunnel.AgentSession, stream *smux.Stream) {
		accHub.HandleProjectionStream(sess, stream)
	}
	hub.OnSnapshot = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		snapshotStore.HandleSnapshotResult(sess.DeviceID, payload)
	}
	hub.OnWirelessAdbDiscovered = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		wirelessAdb.HandleWirelessDiscovered(sess, payload)
	}

	phoneProbes := netdiag.NewPhoneProbeStore()

	apiSrv := api.NewServer(api.Dependencies{
		Cfg:           cfg,
		BuildInfo:     opts.BuildInfo,
		Store:         st,
		JWT:           jwtMgr,
		Passkeys:      passkeySvc,
		SysSettings:   sysSettings,
		Geocoder:      geocoder,
		Hub:           hub,
		SocksSrv:      socksSrv,
		PortMgr:       portMgr,
		WebAdbGW:      webAdbGW,
		WirelessAdb:   wirelessAdb,
		AccHub:        accHub,
		OtaSvc:        otaSvc,
		McmsSvc:       mcmsSvc,
		CfgCache:      cfgCache,
		QuotaGuard:    quotaGuard,
		HbProc:        hbProc,
		AlertEval:     alertEval,
		Geo:           geoResolver,
		Snapshots:     snapshotStore,
		PhoneProbes:   phoneProbes,
		BoundHTTPAddr: opts.BoundHTTPAddr,
	})
	hub.OnRecordStatus = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		_, _ = apiSrv.ApplyAgentRecordStatus(sess.DeviceID, sess.DeviceUUID, payload, false)
	}

	// Optional raw TCP+TLS direct tunnel listener
	if cfg.Server.TunnelTLSAddr != "" {
		if err := hub.StartTLSListener(cfg.Server.TunnelTLSAddr, cfg.Server.TunnelTLSCert, cfg.Server.TunnelTLSKey, apiSrv.AuthenticateAgent); err != nil {
			log.Printf("[tunnel] start raw TLS listener (%s) failed: %v", cfg.Server.TunnelTLSAddr, err)
		} else {
			log.Printf("[tunnel] raw TCP/TLS tunnel listening on %s", cfg.Server.TunnelTLSAddr)
		}
	}

	var sched *worker.Scheduler
	var bootstrapCleanupCancel context.CancelFunc
	if !opts.SkipBackgroundSched {
		sched = worker.NewScheduler(st.DB, cfg, alertEval, geocoder, ipIntel, mcmsSvc)
		sched.SetOtaService(otaSvc, effectiveExternalURL)
		sched.SetRetentionProvider(func() (config.RetentionConfig, bool) {
			cur := sysSettings.GetEffective()
			return cur.RetentionConfig(), cur.Retention.AutoCleanupEnabled
		})
		sched.Start()

		cleanupCtx, cancel := context.WithCancel(context.Background())
		bootstrapCleanupCancel = cancel
		go func() {
			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-cleanupCtx.Done():
					return
				case <-ticker.C:
					otaSvc.CleanupExpiredBootstrapLinks()
				}
			}
		}()
	}

	// Register zero-restart in-process hot-reload hooks across all runtime components.
	sysSettings.OnChange(func(next syssettings.EffectiveSettings) {
		jwtMgr.SetExpireHours(next.Auth.JWTExpireHours)
		if err := apiSrv.ReloadPasskeys(next.AuthConfig(cfg.Auth.JWTSecret)); err != nil {
			log.Printf("[settings] hot reload passkey service failed: %v", err)
		}
		socksSrv.SetDefaultStickyTTL(time.Duration(next.Site.Socks5StickyTTLSeconds) * time.Second)
		nextExt := resolveEffectiveURL(next.Site.ExternalURL)
		otaSvc.SetExternalURL(nextExt)
		hbProc.SetExternalURL(nextExt)
		if sched != nil {
			sched.SetExternalURL(nextExt)
		}
		geocoder.SetAPIKey(next.Map.AMapRestKey)
	})

	return &Runtime{
		Cfg:                    cfg,
		Store:                  st,
		JWT:                    jwtMgr,
		Passkeys:               passkeySvc,
		SysSettings:            sysSettings,
		Geocoder:               geocoder,
		Geo:                    geoResolver,
		Snapshots:              snapshotStore,
		Hub:                    hub,
		SocksSrv:               socksSrv,
		PortMgr:                portMgr,
		WebAdbGW:               webAdbGW,
		WirelessAdb:            wirelessAdb,
		AccHub:                 accHub,
		OtaSvc:                 otaSvc,
		McmsSvc:                mcmsSvc,
		CfgCache:               cfgCache,
		QuotaGuard:             quotaGuard,
		HbProc:                 hbProc,
		AlertEval:              alertEval,
		PhoneProbes:            phoneProbes,
		Scheduler:              sched,
		Server:                 apiSrv,
		Router:                 apiSrv.Router(),
		QuickSummary:           quickSummary,
		EffectiveURL:           effectiveExternalURL,
		bootstrapCleanupCancel: bootstrapCleanupCancel,
	}, nil
}

// Shutdown gracefully stops background workers, listeners, tunnels, geo resolver, and DB pool.
func (r *Runtime) Shutdown() {
	if r == nil {
		return
	}
	r.shutdownOnce.Do(func() {
		if r.bootstrapCleanupCancel != nil {
			r.bootstrapCleanupCancel()
		}
		if r.Scheduler != nil {
			r.Scheduler.Stop()
		}
		if r.PortMgr != nil {
			r.PortMgr.CloseAll()
		}
		if r.SocksSrv != nil {
			_ = r.SocksSrv.Close()
		}
		if r.Hub != nil {
			r.Hub.CloseAll()
		}
		if r.Geo != nil {
			_ = r.Geo.Close()
		}
		if r.Store != nil {
			_ = r.Store.Close()
		}
	})
}
