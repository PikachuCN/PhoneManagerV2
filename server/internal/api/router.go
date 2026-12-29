package api

import (
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/syssettings"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"github.com/phonemanager/phonemanager-server/webdist"
	"github.com/xtaci/smux"
	"gorm.io/gorm"
)

var gormSession = gorm.Session{}

// Server aggregates all domain services and builds the Gin HTTP/WS router.
type Server struct {
	cfg           *config.Config
	buildInfo     config.BuildInfo
	startedAt     time.Time
	store         *store.Store
	db            *gorm.DB
	jwt           *auth.JWTManager
	passkeys      atomic.Pointer[auth.PasskeyService]
	sysSettings   *syssettings.Manager
	geocoder      *worker.Geocoder
	hub           *tunnel.Hub
	socksSrv      *socks5.Server
	portMgr       *socks5.PortManager
	webAdbGW      *remote.WebAdbGateway
	wirelessAdb   *remote.WirelessAdbManager
	accHub        *remote.AccessibilityHub
	otaSvc        *ota.Service
	mcmsSvc       *mcms.SyncService
	cfgCache      *worker.RemoteConfigCache
	quotaGuard    *worker.TrafficQuotaGuard
	hbProc        *worker.HeartbeatProcessor
	alertEval     *worker.AlertEvaluator
	geo           *netiputil.GeoResolver
	snapshots     *remote.SnapshotStore
	phoneProbes   *netdiag.PhoneProbeStore
	boundHTTPAddr string

	amapProxyClient      *http.Client
	amapUpstreamMu       sync.RWMutex
	amapUpstreamResolver func(proxyPath string) (string, bool)
}

// Dependencies bundles constructed services injected into the HTTP API layer.
type Dependencies struct {
	Cfg           *config.Config
	BuildInfo     config.BuildInfo
	Store         *store.Store
	JWT           *auth.JWTManager
	Passkeys      *auth.PasskeyService
	SysSettings   *syssettings.Manager
	Geocoder      *worker.Geocoder
	Hub           *tunnel.Hub
	SocksSrv      *socks5.Server
	PortMgr       *socks5.PortManager
	WebAdbGW      *remote.WebAdbGateway
	WirelessAdb   *remote.WirelessAdbManager
	AccHub        *remote.AccessibilityHub
	OtaSvc        *ota.Service
	McmsSvc       *mcms.SyncService
	CfgCache      *worker.RemoteConfigCache
	QuotaGuard    *worker.TrafficQuotaGuard
	HbProc        *worker.HeartbeatProcessor
	AlertEval     *worker.AlertEvaluator
	Geo           *netiputil.GeoResolver
	Snapshots     *remote.SnapshotStore
	PhoneProbes   *netdiag.PhoneProbeStore
	BoundHTTPAddr string
}

func NewServer(deps Dependencies) *Server {
	dataDir := "./data"
	if deps.Cfg != nil && deps.Cfg.Server.DataDir != "" {
		dataDir = deps.Cfg.Server.DataDir
	}
	geo := deps.Geo
	if geo == nil {
		geo = netiputil.NewGeoResolver(filepath.Join(dataDir, "geo"))
	}
	snaps := deps.Snapshots
	if snaps == nil {
		snaps = remote.NewSnapshotStore(filepath.Join(dataDir, "snapshots"))
	}
	wirelessAdb := deps.WirelessAdb
	if wirelessAdb == nil && deps.Store != nil {
		wirelessAdb = remote.NewWirelessAdbManager(deps.Store.DB, deps.Hub, remote.NewAdbKeyManager(dataDir))
	}
	if deps.WebAdbGW != nil && wirelessAdb != nil {
		deps.WebAdbGW.SetWirelessManager(wirelessAdb)
	}
	if deps.HbProc != nil && wirelessAdb != nil {
		deps.HbProc.SetWirelessAdbReporter(wirelessAdb.UpdateHeartbeatEndpoint)
	}
	quotaGuard := deps.QuotaGuard
	if quotaGuard == nil && deps.HbProc != nil {
		quotaGuard = deps.HbProc.QuotaGuard()
	}
	if quotaGuard == nil && deps.Store != nil {
		quotaGuard = worker.NewTrafficQuotaGuard(deps.Store.DB, deps.CfgCache)
	}
	if deps.AccHub != nil {
		deps.AccHub.SetSnapshotStore(snaps)
	}
	if deps.HbProc != nil {
		deps.HbProc.SetGeoResolver(geo)
		if quotaGuard != nil {
			deps.HbProc.SetQuotaGuard(quotaGuard)
		}
	}
	if deps.AlertEval != nil && quotaGuard != nil {
		deps.AlertEval.SetQuotaGuard(quotaGuard)
	}
	if deps.SocksSrv != nil && quotaGuard != nil {
		deps.SocksSrv.SetQuotaChecker(quotaGuard)
	}
	if deps.PortMgr != nil {
		deps.PortMgr.SetGeoResolver(geo)
		if quotaGuard != nil {
			deps.PortMgr.SetQuotaChecker(quotaGuard)
		}
	}

	probes := deps.PhoneProbes
	if probes == nil {
		probes = netdiag.NewPhoneProbeStore()
	}

	sysMgr := deps.SysSettings
	autoWiredSettings := false
	if sysMgr == nil && deps.Store != nil {
		if m, err := syssettings.NewManager(deps.Store.DB, deps.Cfg); err == nil {
			sysMgr = m
			autoWiredSettings = true
		} else {
			log.Printf("[api] init default syssettings manager failed: %v", err)
		}
	}

	geocoder := deps.Geocoder
	if geocoder == nil && deps.Store != nil {
		amapKey := ""
		if sysMgr != nil {
			amapKey = sysMgr.GetEffective().Map.AMapRestKey
		} else if deps.Cfg != nil {
			amapKey = deps.Cfg.AMap.Key
		}
		geocoder = worker.NewGeocoder(deps.Store.DB, amapKey)
		if sysMgr != nil {
			geocoder.SetAPIKey(amapKey)
		}
	}

	srv := &Server{
		cfg:             deps.Cfg,
		buildInfo:       deps.BuildInfo,
		startedAt:       time.Now().UTC(),
		store:           deps.Store,
		db:              deps.Store.DB,
		jwt:             deps.JWT,
		sysSettings:     sysMgr,
		geocoder:        geocoder,
		hub:             deps.Hub,
		socksSrv:        deps.SocksSrv,
		portMgr:         deps.PortMgr,
		webAdbGW:        deps.WebAdbGW,
		wirelessAdb:     wirelessAdb,
		accHub:          deps.AccHub,
		otaSvc:          deps.OtaSvc,
		mcmsSvc:         deps.McmsSvc,
		cfgCache:        deps.CfgCache,
		quotaGuard:      quotaGuard,
		hbProc:          deps.HbProc,
		alertEval:       deps.AlertEval,
		geo:             geo,
		snapshots:       snaps,
		phoneProbes:     probes,
		boundHTTPAddr:   deps.BoundHTTPAddr,
		amapProxyClient: newAMapProxyClient(),
	}
	if deps.Passkeys != nil {
		srv.passkeys.Store(deps.Passkeys)
	}

	if autoWiredSettings && sysMgr != nil {
		sysMgr.OnChange(func(next syssettings.EffectiveSettings) {
			if srv.jwt != nil {
				srv.jwt.SetExpireHours(next.Auth.JWTExpireHours)
			}
			if srv.cfg != nil {
				if err := srv.ReloadPasskeys(next.AuthConfig(srv.cfg.Auth.JWTSecret)); err != nil {
					log.Printf("[settings] reload passkey service failed: %v", err)
				}
			}
			if srv.socksSrv != nil {
				srv.socksSrv.SetDefaultStickyTTL(time.Duration(next.Site.Socks5StickyTTLSeconds) * time.Second)
			}
			if srv.otaSvc != nil {
				srv.otaSvc.SetExternalURL(next.Site.ExternalURL)
			}
			if srv.hbProc != nil {
				srv.hbProc.SetExternalURL(next.Site.ExternalURL)
			}
			if srv.geocoder != nil {
				srv.geocoder.SetAPIKey(next.Map.AMapRestKey)
			}
		})
	}

	if deps.Hub != nil {
		if deps.Hub.OnAccMessage == nil && deps.AccHub != nil {
			deps.Hub.OnAccMessage = func(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
				deps.AccHub.HandleAgentMessage(sess, msg)
			}
		}
		if deps.Hub.OnProjectionStream == nil && deps.AccHub != nil {
			deps.Hub.OnProjectionStream = func(sess *tunnel.AgentSession, stream *smux.Stream) {
				deps.AccHub.HandleProjectionStream(sess, stream)
			}
		}
		if deps.Hub.OnRecordStatus == nil {
			deps.Hub.OnRecordStatus = func(sess *tunnel.AgentSession, payload json.RawMessage) {
				_, _ = srv.ApplyAgentRecordStatus(sess.DeviceID, sess.DeviceUUID, payload, false)
			}
		}
		if deps.Hub.OnWirelessAdbDiscovered == nil && wirelessAdb != nil {
			deps.Hub.OnWirelessAdbDiscovered = func(sess *tunnel.AgentSession, payload json.RawMessage) {
				wirelessAdb.HandleWirelessDiscovered(sess, payload)
			}
		}
	}

	return srv
}

func (s *Server) getPasskeys() *auth.PasskeyService {
	return s.passkeys.Load()
}

// ReloadPasskeys atomically rebuilds and swaps the active WebAuthn PasskeyService instance.
func (s *Server) ReloadPasskeys(authCfg config.AuthConfig) error {
	svc, err := auth.NewPasskeyService(s.db, authCfg)
	if err != nil {
		return err
	}
	s.passkeys.Store(svc)
	return nil
}

// AuthenticateAgent exposes device credential verification for raw TLS TCP tunnel listeners.
func (s *Server) AuthenticateAgent(uuid, secret string) (uint, error) {
	dev, err := s.authenticateAgentDevice(uuid, secret)
	if err != nil {
		return 0, err
	}
	return dev.ID, nil
}

// Router builds the complete Gin Engine with REST APIs, WebSocket endpoints, OpenAPI, and embedded SPA.
func (s *Server) Router() *gin.Engine {
	if strings.EqualFold(s.cfg.Server.GinMode, "release") {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(CORSMiddleware())

	v1 := r.Group("/api/v1")

	// ---- Public Endpoints ----
	v1.GET("/system/version", s.handleSystemVersion)
	v1.GET("/system/ping", s.handleSystemPing)
	v1.GET("/system/ws-probe", s.handleSystemWSProbe)
	v1.GET("/auth/bootstrap-status", s.handleBootstrapStatus)
	v1.GET("/setup/status", s.handleSetupStatusLocked)
	v1.POST("/setup/test-db", s.handleSetupLocked)
	v1.POST("/setup/complete", s.handleSetupLocked)
	v1.POST("/auth/login", s.handleLogin)
	v1.POST("/auth/passkeys/login/begin", s.handlePasskeyLoginBegin)
	v1.POST("/auth/passkeys/login/finish", s.handlePasskeyLoginFinish)
	v1.POST("/webhooks/agent-source-build", s.handleWebhookAgentSourceBuild)

	// ---- AMap JS API 2.0 Security Proxy (no JWT; protected by WebJSKey match & strict upstream allowlist) ----
	v1.Any("/amap/_AMapService/*proxyPath", s.handleAMapServiceProxy)
	r.Any("/_AMapService/*proxyPath", s.handleAMapServiceProxy)

	// ---- Agent Endpoints (Enrollment + Device Secret Auth + Smux v2 WS Tunnel) ----
	agent := v1.Group("/agent")
	{
		agent.POST("/enroll", s.handleAgentEnroll)
		agent.GET("/tunnel", s.handleAgentTunnel)
		agent.POST("/heartbeat", s.handleAgentHeartbeatHTTP)
		agent.POST("/apps", s.handleAgentReportApps)
		agent.GET("/latest-apk", s.handleAgentLatestApk)
		agent.GET("/download-latest", s.handleAgentDownloadLatest)
		agent.GET("/apk-download/:id", s.handleAgentApkDownload)
		agent.GET("/bootstrap-download/:token", s.handleAgentBootstrapDownload)
		agent.GET("/wallpaper-download/:id", s.handleAgentWallpaperDownload)
		agent.POST("/command-ack", s.handleAgentCommandAck)
		agent.POST("/recordings/upload", s.handleAgentUploadRecording)
		agent.POST("/recordings/status", s.handleAgentRecordingStatus)
	}

	// ---- External OpenAPI (/api/open/v1/*, X-Access-Key + X-Secret-Key) ----
	openV1 := r.Group("/api/open/v1")
	{
		openV1.GET("/devices", auth.OpenApiAuthMiddleware(s.db, "openapi:device:list"), s.handleOpenApiDevices)
		openV1.GET("/devices/:id", auth.OpenApiAuthMiddleware(s.db, "openapi:device:detail"), s.handleOpenApiDeviceDetail)
		openV1.GET("/proxies", auth.OpenApiAuthMiddleware(s.db, "openapi:proxy:list"), s.handleOpenApiProxies)
	}

	// ---- Authenticated Management Console APIs ----
	authed := v1.Group("")
	authed.Use(s.JWTAuthMiddleware(), s.AuditMiddleware())
	{
		// Current user & Passkey management
		authed.GET("/auth/me", s.handleMe)
		authed.POST("/auth/change-password", s.handleChangePassword)
		authed.GET("/auth/passkeys", s.handleListMyPasskeys)
		authed.DELETE("/auth/passkeys/:id", s.handleDeleteMyPasskey)
		authed.POST("/auth/passkeys/register/begin", s.handlePasskeyRegisterBegin)
		authed.POST("/auth/passkeys/register/finish", s.handlePasskeyRegisterFinish)

		// Dashboard & System Info
		authed.GET("/dashboard/overview", s.handleDashboardOverview)
		authed.GET("/system/server-info", s.RequirePerm("server:view"), s.handleServerInfo)
		authed.GET("/system/network-summary", s.RequirePerm("server:view", "device:usb:provision"), s.handleNetworkSummary)
		authed.POST("/system/network-diagnostics", s.RequirePerm("server:view", "device:usb:provision"), s.handleNetworkDiagnostics)
		authed.POST("/system/firewall/allow", s.RequirePerm("config:manage"), s.handleFirewallAllow)
		authed.POST("/system/phone-probe", s.RequirePerm("server:view", "device:usb:provision"), s.handleCreatePhoneProbe)
		authed.GET("/system/phone-probe/:probeId", s.RequirePerm("server:view", "device:usb:provision"), s.handleGetPhoneProbe)
		authed.GET("/system/geo-status", s.RequirePerm("server:view", "config:manage"), s.handleGeoStatus)
		authed.POST("/system/geo-download", s.RequirePerm("config:manage"), s.handleGeoDownload)
		authed.POST("/system/geo-upload", s.RequirePerm("config:manage"), s.handleGeoUpload)
		authed.POST("/system/purge", s.RequirePerm("backup:manage"), s.handleGlobalPurge)

		// System Settings & Map Client Config
		authed.GET("/system/map-config", s.RequirePerm("device:list", "system:settings"), s.handleGetMapConfig)
		authed.GET("/system/settings", s.RequirePerm("system:settings"), s.handleGetSystemSettings)
		authed.PUT("/system/settings", s.RequirePerm("system:settings"), s.handleUpdateSystemSettings)
		authed.POST("/system/settings/reset", s.RequirePerm("system:settings"), s.handleResetSystemSettings)
		authed.POST("/system/settings/test-amap", s.RequirePerm("system:settings"), s.handleTestAMapGeocode)
		authed.POST("/system/settings/run-retention", s.RequirePerm("system:settings", "backup:manage"), s.handleRunRetentionCleanupNow)

		// Devices
		devs := authed.Group("/devices")
		{
			devs.GET("", s.RequirePerm("device:list"), s.handleListDevices)
			devs.GET("/summary", s.RequirePerm("device:list"), s.handleDeviceListSummary)
			devs.GET("/ids", s.RequirePerm("device:list"), s.handleDeviceListIDs)
			devs.GET("/export", s.RequirePerm("device:list"), s.handleExportDevicesCSV)
			devs.GET("/wall", s.RequirePerm("device:list"), s.handleDevicesWall)
			devs.POST("/wall/capture", s.RequirePerm("device:list"), s.handleCaptureWallSnapshots)
			devs.GET("/locations", s.RequirePerm("device:list"), s.handleDeviceLocations)
			devs.GET("/duplicates", s.RequirePerm("device:list"), s.handleDeviceDuplicates)
			devs.POST("/sync-from-usb", s.RequirePerm("device:usb:provision", "device:webadb:remote"), s.handleSyncFromUSB)
			devs.POST("/batch-command", s.RequirePerm("device:command", "device:edit"), s.handleBatchDeviceCommand)
			devs.POST("/batch-update", s.RequirePerm("device:edit"), s.handleBatchUpdateDevices)
			devs.POST("/batch-lifecycle", s.RequirePerm("device:delete"), s.handleBatchDeviceLifecycle)
			devs.POST("/batch-enterprise-policy", s.RequirePerm("device:enterprise:policy"), s.handleBatchEnterprisePolicy)
			devs.POST("/batch/clipboard", s.RequirePerm("device:command", "device:accessibility:control"), s.handleBatchDeviceClipboard)

			devs.GET("/:id", s.RequirePerm("device:list"), s.handleGetDevice)
			devs.PUT("/:id", s.RequirePerm("device:edit"), s.handleUpdateDevice)
			devs.POST("/:id/quota-bypass", s.RequirePerm("device:edit"), s.handleDeviceQuotaBypass)
			devs.DELETE("/:id", s.RequirePerm("device:delete"), s.handleDeleteDevice)
			devs.POST("/:id/reactivate", s.RequirePerm("device:delete"), s.handleReactivateDevice)
			devs.POST("/:id/reset-secret", s.RequirePerm("device:delete"), s.handleResetDeviceSecret)
			devs.POST("/:id/merge-from/:loserId", s.RequirePerm("device:edit"), s.handleMergeDevices)
			devs.POST("/:id/command", s.RequirePerm("device:command"), s.handleDeviceCommand)
			devs.POST("/:id/clipboard", s.RequirePerm("device:command", "device:accessibility:control"), s.handleDeviceClipboard)
			devs.POST("/:id/query-apps", s.RequirePerm("device:command"), s.handleDeviceQueryApps)
			devs.PUT("/:id/enterprise-policy", s.RequirePerm("device:enterprise:policy"), s.handleUpdateEnterprisePolicy)
			devs.GET("/:id/status-history", s.RequirePerm("device:list"), s.handleDeviceStatusHistory)
			devs.GET("/:id/traffic", s.RequirePerm("device:list"), s.handleDeviceTraffic)
			devs.GET("/:id/apps", s.RequirePerm("device:list"), s.handleDeviceApps)
			devs.GET("/:id/app-events", s.RequirePerm("device:list"), s.handleDeviceAppEvents)
			devs.GET("/:id/logs", s.RequirePerm("device:list"), s.handleDeviceLogs)
			devs.GET("/:id/snapshot", s.RequirePerm("device:list"), s.handleGetDeviceSnapshot)
			devs.POST("/:id/snapshot", s.RequirePerm("device:list"), s.handleCaptureDeviceSnapshot)
			devs.POST("/:id/purge", s.RequirePerm("device:delete"), s.handleDevicePurge)

			// Dual-channel Remote Control WebSockets & Wireless ADB Pairing
			devs.GET("/:id/webadb/ws", s.RequirePerm("device:webadb:remote"), s.handleDeviceWebAdbWS)
			devs.POST("/:id/webadb/audit", s.RequirePerm("device:webadb:remote"), s.handleDeviceWebAdbAudit)
			devs.POST("/:id/webadb/pair-session", s.RequirePerm("device:webadb:remote"), s.handleCreateWirelessAdbPairSession)
			devs.GET("/:id/webadb/pair-session/:sessionId", s.RequirePerm("device:webadb:remote"), s.handleGetWirelessAdbPairSession)
			devs.DELETE("/:id/webadb/pair-session/:sessionId", s.RequirePerm("device:webadb:remote"), s.handleCancelWirelessAdbPairSession)
			devs.POST("/:id/webadb/pair-code", s.RequirePerm("device:webadb:remote"), s.handlePairWirelessAdbByCode)
			devs.POST("/:id/webadb/auto-setup", s.RequirePerm("device:webadb:remote"), s.handleRunWirelessAdbAutoSetup)
			devs.GET("/:id/accessibility/ws", s.RequirePerm("device:accessibility:control"), s.handleDeviceAccessibilityWS)

			// Background Screen Recordings
			devs.GET("/:id/recordings", s.RequirePerm("device:list"), s.handleListDeviceRecordings)
			devs.POST("/:id/recordings/start", s.RequirePerm("device:accessibility:control", "device:command"), s.handleStartDeviceRecording)
			devs.POST("/:id/recordings/stop", s.RequirePerm("device:accessibility:control", "device:command"), s.handleStopDeviceRecording)
			devs.GET("/:id/recordings/:recId/stream", s.RequirePerm("device:list"), s.handleStreamDeviceRecording)
			devs.POST("/:id/recordings/:recId/sync-cloud", s.RequirePerm("device:command", "ota:push"), s.handleSyncDeviceRecordingCloud)
			devs.DELETE("/:id/recordings/:recId", s.RequirePerm("device:delete", "device:command"), s.handleDeleteDeviceRecording)
		}

		// Device Groups
		grps := authed.Group("/device-groups")
		{
			grps.GET("", s.handleListDeviceGroups)
			grps.GET("/:id", s.handleGetDeviceGroup)
			grps.POST("", s.RequirePerm("device:edit"), s.handleCreateDeviceGroup)
			grps.PUT("/:id", s.RequirePerm("device:edit"), s.handleUpdateDeviceGroup)
			grps.DELETE("/:id", s.RequirePerm("device:edit"), s.handleDeleteDeviceGroup)
		}

		// Enrollment Tokens & Android Enterprise Zero-Touch QR
		toks := authed.Group("/enrollment-tokens")
		{
			toks.GET("", s.RequirePerm("device:usb:provision", "device:edit", "ota:view", "ota:push"), s.handleListEnrollmentTokens)
			toks.GET("/:id", s.RequirePerm("device:usb:provision", "device:edit"), s.handleGetEnrollmentToken)
			toks.POST("", s.RequirePerm("device:usb:provision", "device:edit"), s.handleCreateEnrollmentToken)
			toks.PUT("/:id", s.RequirePerm("device:usb:provision", "device:edit"), s.handleUpdateEnrollmentToken)
			toks.DELETE("/:id", s.RequirePerm("device:usb:provision", "device:edit"), s.handleDeleteEnrollmentToken)
			toks.POST("/enterprise-qr", s.RequirePerm("device:usb:provision"), s.handleEnterpriseQR)
		}

		// Dual-Mode 4G SOCKS5 & HTTP/HTTPS Proxy
		proxy := authed.Group("/proxy")
		{
			proxy.GET("/overview", s.RequirePerm("proxy:view", "proxy:manage"), s.handleProxyOverview)
			proxy.GET("/policy", s.RequirePerm("proxy:view", "proxy:manage"), s.handleGetProxyPolicy)
			proxy.PUT("/policy", s.RequirePerm("proxy:manage"), s.handleUpdateProxyPolicy)

			proxy.GET("/accounts", s.RequirePerm("proxy:view", "proxy:manage"), s.handleListProxyAccounts)
			proxy.GET("/accounts/:id", s.RequirePerm("proxy:view", "proxy:manage"), s.handleGetProxyAccount)
			proxy.POST("/accounts", s.RequirePerm("proxy:manage"), s.handleCreateProxyAccount)
			proxy.PUT("/accounts/:id", s.RequirePerm("proxy:manage"), s.handleUpdateProxyAccount)
			proxy.DELETE("/accounts/:id", s.RequirePerm("proxy:manage"), s.handleDeleteProxyAccount)

			proxy.GET("/ports", s.RequirePerm("proxy:view", "proxy:manage"), s.handleListProxyPorts)
			proxy.POST("/ports/assign", s.RequirePerm("proxy:manage"), s.handleAssignProxyPorts)
			proxy.POST("/ports/batch", s.RequirePerm("proxy:manage"), s.handleBatchProxyPorts)
			proxy.PUT("/ports/:deviceId", s.RequirePerm("proxy:manage"), s.handleUpdateProxyPort)
			proxy.DELETE("/ports/:deviceId", s.RequirePerm("proxy:manage"), s.handleDeleteProxyPort)
			proxy.POST("/ports/:deviceId/toggle", s.RequirePerm("proxy:manage"), s.handleToggleProxyPort)

			proxy.POST("/test/:deviceId", s.RequirePerm("proxy:view", "proxy:manage", "device:list"), s.handleTestDeviceProxy)
			proxy.POST("/test-batch", s.RequirePerm("proxy:view", "proxy:manage"), s.handleTestBatchProxy)

			proxy.GET("/logs", s.RequirePerm("proxy:view", "proxy:manage"), s.handleListProxyLogs)
			proxy.DELETE("/logs", s.RequirePerm("proxy:manage"), s.handleClearProxyLogs)
		}

		// OTA & Releases
		otaGrp := authed.Group("/ota")
		{
			otaGrp.GET("/automation-config", s.RequirePerm("ota:view"), s.handleGetOtaAutomationConfig)
			otaGrp.PUT("/automation-config", s.RequirePerm("ota:push"), s.handleUpdateOtaAutomationConfig)
			otaGrp.GET("/storage-config", s.RequirePerm("ota:view"), s.handleGetOtaStorageConfig)
			otaGrp.PUT("/storage-config", s.RequirePerm("ota:push"), s.handleUpdateOtaStorageConfig)
			otaGrp.POST("/storage-config/test", s.RequirePerm("ota:push"), s.handleTestOtaStorageConfig)

			otaGrp.GET("/releases", s.RequirePerm("ota:view", "ota:push", "device:usb:provision", "device:webadb:remote"), s.handleListOtaReleases)
			otaGrp.POST("/releases", s.RequirePerm("ota:push"), s.handleUploadOtaRelease)
			otaGrp.PUT("/releases/:id", s.RequirePerm("ota:push"), s.handleUpdateOtaRelease)
			otaGrp.DELETE("/releases/:id", s.RequirePerm("ota:push"), s.handleDeleteOtaRelease)
			otaGrp.POST("/releases/:id/activate", s.RequirePerm("ota:push"), s.handleActivateOtaRelease)
			otaGrp.POST("/releases/:id/promote", s.RequirePerm("ota:push"), s.handlePromoteOtaRelease)
			otaGrp.POST("/releases/:id/resign", s.RequirePerm("ota:push"), s.handleResignOtaRelease)
			otaGrp.POST("/releases/:id/sync-cloud", s.RequirePerm("ota:push"), s.handleSyncOtaReleaseToCloud)
			otaGrp.POST("/releases/batch-resign", s.RequirePerm("ota:push"), s.handleBatchResignOtaReleases)
			otaGrp.POST("/releases/cleanup", s.RequirePerm("ota:push"), s.handleCleanupOtaReleases)
			otaGrp.POST("/releases/sync-github", s.RequirePerm("ota:push"), s.handleSyncGitHubReleases)

			otaGrp.GET("/github/releases", s.RequirePerm("ota:view"), s.handleListGitHubReleases)
			otaGrp.POST("/github/import", s.RequirePerm("ota:push"), s.handleImportGitHubReleaseByTag)

			otaGrp.GET("/dashboard", s.RequirePerm("ota:view"), s.handleOtaDashboard)
			otaGrp.POST("/push", s.RequirePerm("ota:push"), s.handleOtaPush)
			otaGrp.POST("/approve-install", s.RequirePerm("ota:push"), s.handleOtaApproveInstall)
			otaGrp.GET("/tasks", s.RequirePerm("ota:view"), s.handleListOtaTasks)

			// Agent Source Auto-Build & Enterprise Keystore Management
			otaGrp.GET("/source-build/config", s.RequirePerm("ota:view"), s.handleGetSourceBuildConfig)
			otaGrp.PUT("/source-build/config", s.RequirePerm("ota:push"), s.handleUpdateSourceBuildConfig)
			otaGrp.GET("/source-build/env", s.RequirePerm("ota:view"), s.handleGetSourceBuildEnv)
			otaGrp.POST("/source-build/trigger", s.RequirePerm("ota:push"), s.handleTriggerSourceBuild)
			otaGrp.GET("/source-build/tasks", s.RequirePerm("ota:view"), s.handleListSourceBuildTasks)
			otaGrp.GET("/source-build/tasks/:id", s.RequirePerm("ota:view"), s.handleGetSourceBuildTask)
			otaGrp.POST("/source-build/tasks/:id/cancel", s.RequirePerm("ota:push"), s.handleCancelSourceBuildTask)

			otaGrp.GET("/keystore", s.RequirePerm("ota:view", "ota:push", "device:usb:provision"), s.handleGetKeystoreInfo)
			otaGrp.POST("/keystore/upload", s.RequirePerm("ota:push"), s.handleUploadKeystore)
			otaGrp.POST("/keystore/generate", s.RequirePerm("ota:push"), s.handleGenerateKeystore)
			otaGrp.POST("/keystore/export", s.RequirePerm("ota:push"), s.handleExportKeystore)

			// Bootstrapped Preconfigured APK Injection & Temporary QR Download Links
			otaGrp.GET("/bootstrap/preset", s.RequirePerm("ota:view", "ota:push", "device:usb:provision"), s.handleGetBootstrapPreset)
			otaGrp.PUT("/bootstrap/preset", s.RequirePerm("ota:push", "device:usb:provision"), s.handleSaveBootstrapPreset)
			otaGrp.POST("/bootstrap/download", s.RequirePerm("ota:push", "device:usb:provision"), s.handleDownloadBootstrappedAPK)
			otaGrp.POST("/bootstrap/links", s.RequirePerm("ota:push", "device:usb:provision"), s.handleCreateBootstrapLink)
			otaGrp.GET("/bootstrap/links", s.RequirePerm("ota:view", "ota:push", "device:usb:provision"), s.handleListBootstrapLinks)
			otaGrp.DELETE("/bootstrap/links/:token", s.RequirePerm("ota:push", "device:usb:provision"), s.handleRevokeBootstrapLink)
		}

		// Remote Configs & Wallpapers
		rc := authed.Group("/remote-configs")
		{
			rc.GET("", s.RequirePerm("config:manage", "ota:view"), s.handleListRemoteConfigs)
			rc.GET("/catalog", s.handleRemoteConfigCatalog)
			rc.POST("", s.RequirePerm("config:manage"), s.handleUpsertRemoteConfig)
			rc.POST("/batch", s.RequirePerm("config:manage"), s.handleBatchRemoteConfigs)
			rc.PUT("/:id", s.RequirePerm("config:manage"), s.handleUpdateRemoteConfig)
			rc.DELETE("/:id", s.RequirePerm("config:manage"), s.handleDeleteRemoteConfig)
		}

		wp := authed.Group("/wallpapers")
		{
			wp.GET("", s.RequirePerm("config:manage", "device:command"), s.handleListWallpapers)
			wp.POST("", s.RequirePerm("config:manage"), s.handleUploadWallpaper)
			wp.DELETE("/:id", s.RequirePerm("config:manage"), s.handleDeleteWallpaper)
			wp.POST("/dispatch", s.RequirePerm("config:manage", "device:command"), s.handleDispatchWallpaper)
		}

		// MCMS V5 Integration
		mcmsGrp := authed.Group("/integration/mcms")
		mcmsGrp.Use(s.RequirePerm("mcms:manage"))
		{
			mcmsGrp.GET("/config", s.handleGetMcmsConfig)
			mcmsGrp.PUT("/config", s.handleSaveMcmsConfig)
			mcmsGrp.POST("/test", s.handleTestMcmsConnection)
			mcmsGrp.POST("/sync", s.handleSyncMcmsNow)
			mcmsGrp.GET("/logs", s.handleListMcmsLogs)
		}

		// OpenAPI Keys Management
		akGrp := authed.Group("/openapi-keys")
		akGrp.Use(s.RequirePerm("openapi:manage"))
		{
			akGrp.GET("", s.handleListOpenApiKeys)
			akGrp.GET("/permissions", s.handleOpenApiPermissions)
			akGrp.GET("/logs", s.handleListOpenApiLogs)
			akGrp.GET("/:id", s.handleGetOpenApiKey)
			akGrp.POST("", s.handleCreateOpenApiKey)
			akGrp.PUT("/:id", s.handleUpdateOpenApiKey)
			akGrp.POST("/:id/refresh-secret", s.handleRefreshOpenApiSecret)
			akGrp.DELETE("/:id", s.handleDeleteOpenApiKey)
			akGrp.GET("/:id/logs", s.handleListOpenApiLogs)
		}

		// Users & Roles & Permissions
		authed.GET("/permissions", s.handleListPermissions)
		users := authed.Group("/users")
		users.Use(s.RequirePerm("user:manage"))
		{
			users.GET("", s.handleListUsers)
			users.GET("/:id", s.handleGetUser)
			users.POST("", s.handleCreateUser)
			users.PUT("/:id", s.handleUpdateUser)
			users.POST("/:id/reset-password", s.handleResetUserPassword)
			users.DELETE("/:id", s.handleDeleteUser)
		}

		roles := authed.Group("/roles")
		roles.Use(s.RequirePerm("role:manage"))
		{
			roles.GET("", s.handleListRoles)
			roles.GET("/:id", s.handleGetRole)
			roles.POST("", s.handleCreateRole)
			roles.PUT("/:id", s.handleUpdateRole)
			roles.DELETE("/:id", s.handleDeleteRole)
		}

		// Alerts
		alerts := authed.Group("/alerts")
		{
			alerts.GET("/rules", s.RequirePerm("alert:manage"), s.handleListAlertRules)
			alerts.GET("/rules/:id", s.RequirePerm("alert:manage"), s.handleGetAlertRule)
			alerts.POST("/rules", s.RequirePerm("alert:manage"), s.handleCreateAlertRule)
			alerts.PUT("/rules/:id", s.RequirePerm("alert:manage"), s.handleUpdateAlertRule)
			alerts.DELETE("/rules/:id", s.RequirePerm("alert:manage"), s.handleDeleteAlertRule)
			alerts.POST("/rules/:id/test", s.RequirePerm("alert:manage"), s.handleTestAlertRule)
			alerts.GET("/history", s.RequirePerm("alert:manage", "dashboard:view"), s.handleListAlertHistory)
			alerts.POST("/history/:id/ack", s.RequirePerm("alert:manage"), s.handleAckAlertHistory)
		}

		// Market Names
		mn := authed.Group("/market-names")
		{
			mn.GET("", s.handleListMarketNames)
			mn.GET("/:id", s.handleGetMarketName)
			mn.POST("", s.RequirePerm("backup:manage", "device:edit"), s.handleCreateMarketName)
			mn.PUT("/:id", s.RequirePerm("backup:manage", "device:edit"), s.handleUpdateMarketName)
			mn.DELETE("/:id", s.RequirePerm("backup:manage", "device:edit"), s.handleDeleteMarketName)
		}

		// Backups
		bk := authed.Group("/backups")
		bk.Use(s.RequirePerm("backup:manage"))
		{
			bk.GET("", s.handleListBackups)
			bk.POST("", s.handleCreateBackup)
			bk.GET("/:fileName/download", s.handleDownloadBackup)
			bk.DELETE("/:fileName", s.handleDeleteBackup)
		}

		// Audit Logs
		authed.GET("/audit-logs", s.RequirePerm("audit:view"), s.handleListAuditLogs)
	}

	// ---- Standalone Mobile Network Self-Check Page (before SPA fallback) ----
	r.GET("/net-check", s.handleNetCheckPage)

	// ---- Embedded Ant Design Pro V6 SPA Fallback ----
	s.registerSPA(r)

	return r
}

func (s *Server) handleSetupStatusLocked(c *gin.Context) {
	OK(c, gin.H{
		"initialized":   true,
		"setupRequired": false,
	})
}

func (s *Server) handleSetupLocked(c *gin.Context) {
	Forbidden(c, "系统已完成初始化，初始化接口已永久锁定")
}

func (s *Server) registerSPA(r *gin.Engine) {
	registerSPAWithAPIHandler(r, func(c *gin.Context) {
		NotFound(c, "API endpoint not found")
	})
}

func registerSPAWithAPIHandler(r *gin.Engine, apiFallback gin.HandlerFunc) {
	subFS, err := fs.Sub(webdist.DistFS, "dist")
	if err != nil {
		r.NoRoute(func(c *gin.Context) {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				apiFallback(c)
				return
			}
			NotFound(c, "not found")
		})
		return
	}
	fileServer := http.FileServer(http.FS(subFS))

	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, "/api/") {
			apiFallback(c)
			return
		}

		cleaned := strings.TrimPrefix(path.Clean(reqPath), "/")
		if cleaned != "" && cleaned != "." {
			if f, err := subFS.Open(cleaned); err == nil {
				info, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && !info.IsDir() {
					if strings.HasPrefix(cleaned, "scrcpy/") {
						c.Header("Content-Type", "text/plain; charset=utf-8")
						c.Header("X-Content-Type-Options", "nosniff")
					}
					if strings.HasPrefix(cleaned, "static/") || strings.HasSuffix(cleaned, ".js") || strings.HasSuffix(cleaned, ".css") {
						c.Header("Cache-Control", "public, max-age=31536000, immutable")
					}
					fileServer.ServeHTTP(c.Writer, c.Request)
					return
				}
			}
		}

		// SPA history fallback -> index.html (with built-in placeholder for fresh clones before web/dist is copied)
		indexBytes, err := fs.ReadFile(subFS, "index.html")
		if err != nil {
			indexBytes = []byte(`<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8"><title>PhoneManager v2</title></head><body><h2>PhoneManager v2 服务端运行中</h2><p>前端静态资源尚未嵌入，请先构建 web/ 并复制至 server/webdist/dist/。</p></body></html>`)
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexBytes)
	})
}
