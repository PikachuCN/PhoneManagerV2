package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
)

// Build metadata injected via -ldflags="-X main.Version=... -X main.Commit=... -X main.BuildTime=..."
var (
	Version   = "2.0.0"
	Commit    = "dev"
	BuildTime = "unknown"
)

func main() {
	configPath := flag.String("config", "", "Path to config.yaml (overridable via PM_* env vars)")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("[boot] load config failed: %v", err)
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		log.Fatalf("[boot] open database (%s) failed: %v", cfg.Database.Driver, err)
	}
	defer st.Close()

	if err := st.Seed(); err != nil {
		log.Fatalf("[boot] seed database failed: %v", err)
	}

	jwtMgr := auth.NewJWTManager(cfg.Auth.JWTSecret, cfg.Auth.TokenExpireHours)
	passkeySvc, err := auth.NewPasskeyService(st.DB, cfg.Auth)
	if err != nil {
		log.Printf("[boot] webauthn passkey disabled: %v", err)
	}

	geoResolver := netiputil.NewGeoResolver(filepath.Join(cfg.Server.DataDir, "geo"))
	defer geoResolver.Close()

	snapshotStore := remote.NewSnapshotStore(filepath.Join(cfg.Server.DataDir, "snapshots"))

	hub := tunnel.NewHub()
	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	portMgr.SetGeoResolver(geoResolver)

	webAdbGW := remote.NewWebAdbGateway(st.DB, hub)
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	accHub.SetSnapshotStore(snapshotStore)

	otaSvc := ota.NewService(st.DB, hub, filepath.Join(cfg.Server.DataDir, "apks"))
	otaSvc.SetDataDir(cfg.Server.DataDir)
	otaSvc.SetExternalURL(cfg.Server.ExternalURL)
	otaSvc.SetGitHubDefaults(cfg.GitHub.Repo, cfg.GitHub.Token, cfg.GitHub.APIBase)

	mcmsSvc := mcms.NewSyncService(st.DB)
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	geocoder := worker.NewGeocoder(st.DB, cfg.AMap.Key)
	ipIntel := worker.NewIPIntelService(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, geocoder, ipIntel, cfg.Server.ExternalURL)
	hbProc.SetGeoResolver(geoResolver)
	alertEval := worker.NewAlertEvaluator(st.DB, hub)

	// Wire Tunnel Hub callbacks
	hub.OnConnect = func(sess *tunnel.AgentSession) {
		now := time.Now().UTC()
		_ = st.DB.Model(&model.Device{}).Where("id = ?", sess.DeviceID).Update("last_online_at", now).Error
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
	hub.OnSnapshot = func(sess *tunnel.AgentSession, payload json.RawMessage) {
		snapshotStore.HandleSnapshotResult(sess.DeviceID, payload)
	}

	apiSrv := api.NewServer(api.Dependencies{
		Cfg:       cfg,
		BuildInfo: config.BuildInfo{Version: Version, Commit: Commit, BuildTime: BuildTime},
		Store:     st,
		JWT:       jwtMgr,
		Passkeys:  passkeySvc,
		Hub:       hub,
		SocksSrv:  socksSrv,
		PortMgr:   portMgr,
		WebAdbGW:  webAdbGW,
		AccHub:    accHub,
		OtaSvc:    otaSvc,
		McmsSvc:   mcmsSvc,
		CfgCache:  cfgCache,
		HbProc:    hbProc,
		AlertEval: alertEval,
		Geo:       geoResolver,
		Snapshots: snapshotStore,
	})

	// Start Dual-Mode SOCKS5 Engine
	if err := socksSrv.Start(); err != nil {
		log.Printf("[socks5] start unified listener (%s) failed: %v", cfg.Socks5.UnifiedAddr, err)
	} else if cfg.Socks5.Enabled {
		log.Printf("[socks5] unified smart-routing server listening on %s", socksSrv.Addr())
	}
	if err := portMgr.SyncAllFromDB(); err != nil {
		log.Printf("[socks5] sync dedicated ports failed: %v", err)
	}

	// Optional raw TCP+TLS direct tunnel listener
	if cfg.Server.TunnelTLSAddr != "" {
		if err := hub.StartTLSListener(cfg.Server.TunnelTLSAddr, cfg.Server.TunnelTLSCert, cfg.Server.TunnelTLSKey, apiSrv.AuthenticateAgent); err != nil {
			log.Printf("[tunnel] start raw TLS listener (%s) failed: %v", cfg.Server.TunnelTLSAddr, err)
		} else {
			log.Printf("[tunnel] raw TCP/TLS tunnel listening on %s", cfg.Server.TunnelTLSAddr)
		}
	}

	// Start Background Workers (including 10s boot + scheduled PikachuCN/PhoneManagerV2 Auto-OTA sync)
	sched := worker.NewScheduler(st.DB, cfg, alertEval, geocoder, ipIntel, mcmsSvc)
	sched.SetOtaService(otaSvc, cfg.Server.ExternalURL)
	sched.Start()

	httpSrv := &http.Server{
		Addr:              cfg.Server.HttpAddr,
		Handler:           apiSrv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("[boot] PhoneManager v2 (%s, commit=%s, db=%s) listening on %s", Version, Commit, st.Driver, cfg.Server.HttpAddr)
		printFirstRunBannerIfDefaultAdmin(st, cfg)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[http] listen failed: %v", err)
		}
	}()

	// Graceful shutdown on SIGINT / SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	log.Printf("[shutdown] received signal %v, draining services...", sig)

	sched.Stop()
	portMgr.CloseAll()
	_ = socksSrv.Close()
	hub.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("[shutdown] http shutdown error: %v", err)
	}
	log.Println("[shutdown] completed cleanly")
}

func printFirstRunBannerIfDefaultAdmin(st *store.Store, cfg *config.Config) {
	var admin model.SysUser
	if err := st.DB.Where("username = ? AND status = 1", "admin").First(&admin).Error; err != nil {
		return
	}
	if !auth.VerifyPassword("admin123", admin.PasswordHash) {
		return
	}

	displayURL := strings.TrimSpace(cfg.Server.ExternalURL)
	if displayURL == "" {
		addr := strings.TrimSpace(cfg.Server.HttpAddr)
		if strings.HasPrefix(addr, ":") {
			displayURL = "http://localhost" + addr
		} else if strings.HasPrefix(addr, "0.0.0.0:") {
			displayURL = "http://localhost:" + strings.TrimPrefix(addr, "0.0.0.0:")
		} else {
			displayURL = "http://" + addr
		}
	}

	banner := fmt.Sprintf(`
================================================================================
  PhoneManager v2 首次启动 / 默认管理员引导提示
  管理后台地址 : %s
  默认管理员   : admin
  初始测试密码 : admin123
  安全提醒     : 请登录后尽快在右上角「修改密码」，改密后本提示与登录页引导将自动隐藏。
================================================================================`, displayURL)
	log.Println(banner)
}
