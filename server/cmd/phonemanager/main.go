package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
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
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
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
		log.Fatalf("[boot] 加载配置失败: %v", err)
	}

	// 1. Bind HTTP listener FIRST so port conflicts or invalid addresses fail immediately.
	httpLn, err := net.Listen("tcp", cfg.Server.HttpAddr)
	if err != nil {
		log.Fatalf("[boot] 监听 HTTP 地址 %s 失败（请检查端口是否被占用或地址是否合法）: %v", cfg.Server.HttpAddr, err)
	}
	boundHTTPAddr := httpLn.Addr().String()
	servingHTTP := false
	defer func() {
		if !servingHTTP {
			_ = httpLn.Close()
		}
	}()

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

	// Start Dual-Mode SOCKS5 Engine early so quick network summary sees its bound address.
	if err := socksSrv.Start(); err != nil {
		log.Printf("[socks5] start unified listener (%s) failed: %v", cfg.Socks5.UnifiedAddr, err)
	} else if cfg.Socks5.Enabled {
		log.Printf("[socks5] unified smart-routing server listening on %s", socksSrv.Addr())
	}
	if err := portMgr.SyncAllFromDB(); err != nil {
		log.Printf("[socks5] sync dedicated ports failed: %v", err)
	}

	// 2. Collect fast startup network & firewall summary (bounded <= 2.5s).
	summaryCtx, summaryCancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	quickSummary := netdiag.CollectQuickSummary(summaryCtx, netdiag.SummaryOptions{
		RawHTTPAddr:       cfg.Server.HttpAddr,
		BoundHTTPAddr:     boundHTTPAddr,
		ExternalURL:       cfg.Server.ExternalURL,
		Socks5Enabled:     cfg.Socks5.Enabled,
		Socks5UnifiedAddr: cfg.Socks5.UnifiedAddr,
		Socks5BoundAddr:   socksSrv.Addr(),
		Socks5PublicHost:  cfg.Socks5.PublicHost,
		Socks5PortPoolMin: cfg.Socks5.PortPoolMin,
		Socks5PortPoolMax: cfg.Socks5.PortPoolMax,
		TunnelTLSAddr:     cfg.Server.TunnelTLSAddr,
	})
	summaryCancel()

	// Derive non-loopback fallback external URL for background OTA/heartbeat links when externalUrl is unset/loopback.
	effectiveExternalURL := strings.TrimRight(strings.TrimSpace(cfg.Server.ExternalURL), "/")
	if effectiveExternalURL == "" || netdiag.IsLoopbackHost(effectiveExternalURL) {
		if quickSummary.RecommendedURL != "" {
			effectiveExternalURL = quickSummary.RecommendedURL
		}
	}

	webAdbGW := remote.NewWebAdbGateway(st.DB, hub)
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	accHub.SetSnapshotStore(snapshotStore)

	otaSvc := ota.NewService(st.DB, hub, filepath.Join(cfg.Server.DataDir, "apks"))
	otaSvc.SetDataDir(cfg.Server.DataDir)
	otaSvc.SetExternalURL(effectiveExternalURL)
	otaSvc.SetGitHubDefaults(cfg.GitHub.Repo, cfg.GitHub.Token, cfg.GitHub.APIBase)

	mcmsSvc := mcms.NewSyncService(st.DB)
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	geocoder := worker.NewGeocoder(st.DB, cfg.AMap.Key)
	ipIntel := worker.NewIPIntelService(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, geocoder, ipIntel, effectiveExternalURL)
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

	phoneProbes := netdiag.NewPhoneProbeStore()

	apiSrv := api.NewServer(api.Dependencies{
		Cfg:           cfg,
		BuildInfo:     config.BuildInfo{Version: Version, Commit: Commit, BuildTime: BuildTime},
		Store:         st,
		JWT:           jwtMgr,
		Passkeys:      passkeySvc,
		Hub:           hub,
		SocksSrv:      socksSrv,
		PortMgr:       portMgr,
		WebAdbGW:      webAdbGW,
		AccHub:        accHub,
		OtaSvc:        otaSvc,
		McmsSvc:       mcmsSvc,
		CfgCache:      cfgCache,
		HbProc:        hbProc,
		AlertEval:     alertEval,
		Geo:           geoResolver,
		Snapshots:     snapshotStore,
		PhoneProbes:   phoneProbes,
		BoundHTTPAddr: boundHTTPAddr,
	})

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
	sched.SetOtaService(otaSvc, effectiveExternalURL)
	sched.Start()

	httpSrv := &http.Server{
		Addr:              cfg.Server.HttpAddr,
		Handler:           apiSrv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	log.Printf("[boot] PhoneManager v2 (%s, commit=%s, db=%s) listening on %s", Version, Commit, st.Driver, boundHTTPAddr)
	printStartupNetworkBanner(quickSummary)
	printFirstRunBannerIfDefaultAdmin(st, quickSummary)

	servingHTTP = true
	go func() {
		if err := httpSrv.Serve(httpLn); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[http] serve failed: %v", err)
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

func printStartupNetworkBanner(s netdiag.NetworkSummary) {
	var b strings.Builder
	b.WriteString("\n================================================================================\n")
	b.WriteString(fmt.Sprintf("  PhoneManager v2 网络监听与接入清单 (%s · 检测耗时 %dms)\n", Version, s.DurationMs))
	b.WriteString("--------------------------------------------------------------------------------\n")

	// 1. Actual listen binding
	if s.Listen.BindsAll {
		if s.Listen.DualStack {
			b.WriteString(fmt.Sprintf("  监听绑定     : 0.0.0.0:%d / [::]:%d (全部网卡 IPv4+IPv6)\n", s.Listen.Port, s.Listen.Port))
		} else {
			b.WriteString(fmt.Sprintf("  监听绑定     : 0.0.0.0:%d (全部 IPv4 网卡)\n", s.Listen.Port))
		}
	} else if s.Listen.IsLoopback {
		b.WriteString(fmt.Sprintf("  监听绑定     : %s [警告: 仅监听本机回环地址，手机将无法接入！]\n", s.Listen.BoundAddr))
		b.WriteString(fmt.Sprintf("                 请将 server.httpAddr / PM_HTTP_ADDR 设为 \":%d\" 后重启。\n", s.Listen.Port))
	} else {
		b.WriteString(fmt.Sprintf("  监听绑定     : %s (指定网卡)\n", s.Listen.BoundAddr))
	}

	// 2. Configured ExternalURL (NEVER display loopback as accessible URL)
	if s.ExternalURL != "" {
		if s.ExternalURLIsLoopback {
			b.WriteString("  [警告] ExternalURL 当前指向本机回环地址，已自动忽略，请改为局域网 IP 或公网域名！\n")
		} else {
			b.WriteString(fmt.Sprintf("  外部访问地址 : %s (已配置 ExternalURL)\n", s.ExternalURL))
		}
	}

	// 3. Recommended physical LAN / direct IPv4 URLs
	var primaryAddrs, otherAddrs []netdiag.InterfaceAddress
	for _, a := range s.Addresses {
		if a.IPVersion == "ipv4" && (a.Category == "physical_lan" || a.Category == "public") {
			primaryAddrs = append(primaryAddrs, a)
		} else {
			otherAddrs = append(otherAddrs, a)
		}
	}

	if len(primaryAddrs) > 0 {
		b.WriteString("  推荐访问地址 :\n")
		for idx, a := range primaryAddrs {
			mark := "  "
			suffix := ""
			if idx == 0 {
				mark = "★"
				suffix = " (推荐手机访问)"
			}
			catLabel := "物理局域网"
			if a.Category == "public" {
				catLabel = "公网直连"
			}
			if a.PrimaryRoute {
				catLabel += "·主路由"
			}
			b.WriteString(fmt.Sprintf("    %s %-28s [%s · %s]%s\n", mark, a.URL, a.InterfaceName, catLabel, suffix))
		}
	} else if s.RecommendedURL != "" {
		b.WriteString(fmt.Sprintf("  推荐访问地址 : ★ %s\n", s.RecommendedURL))
	} else {
		b.WriteString(fmt.Sprintf("  推荐访问地址 : 未发现物理局域网 IPv4，请使用宿主机/路由器分配的真实 IP 访问端口 %d\n", s.Listen.Port))
	}

	if s.LocalDebugURL != "" {
		b.WriteString(fmt.Sprintf("  本机调试地址 : %s (仅本机测试 / USB WebADB / Passkey 专用，手机切勿填写)\n", s.LocalDebugURL))
	}

	// 4. Virtual / VPN NICs listed separately
	if len(otherAddrs) > 0 {
		b.WriteString("  虚拟/VPN网卡 : (仅供排障或组网参考，局域网配机通常不要使用)\n")
		for _, a := range otherAddrs {
			if a.IPVersion == "ipv6" && a.Category == "virtual" {
				continue
			}
			tag := a.Category
			switch a.Category {
			case "vpn_tunnel":
				tag = "VPN/TUN"
			case "virtual":
				tag = "虚拟网卡"
			case "physical_lan":
				tag = "IPv6 局域网"
			case "public":
				tag = "IPv6 公网"
			}
			if a.VirtualVendor != "" {
				tag += " · " + a.VirtualVendor
			}
			b.WriteString(fmt.Sprintf("      %-28s [%s · %s]\n", a.URL, a.InterfaceName, tag))
		}
	}

	// 5. SOCKS5 & Tunnel TLS
	if s.Socks5.Enabled {
		socksHostHint := s.Socks5.EffectiveHost
		if socksHostHint == "" {
			socksHostHint = "<本机局域网IP>"
		}
		b.WriteString(fmt.Sprintf("  SOCKS5 代理  : %s (推荐连接主机: %s:%d，专属端口池 %d-%d)\n",
			s.Socks5.UnifiedAddr, socksHostHint, s.Socks5.Port, s.Socks5.PortPoolMin, s.Socks5.PortPoolMax))
	}
	if s.TunnelTLS != nil && s.TunnelTLS.Enabled {
		b.WriteString(fmt.Sprintf("  TLS 直连隧道 : %s\n", s.TunnelTLS.Addr))
	}

	// 6. Firewall check summary + warnings + fix commands
	fw := s.Firewall
	statusLabel := map[string]string{
		"ok":      "正常",
		"warning": "需注意/未放行",
		"blocked": "存在拦截规则！",
		"unknown": "未知（请手动确认）",
	}[fw.OverallStatus]
	if statusLabel == "" {
		statusLabel = fw.OverallStatus
	}
	profileInfo := ""
	if len(fw.ActiveProfiles) > 0 {
		profileInfo = " · 活动配置: " + strings.Join(fw.ActiveProfiles, "/")
	}
	b.WriteString(fmt.Sprintf("  防火墙检查   : %s [%s]%s\n", fw.Engine, statusLabel, profileInfo))
	if fw.OverallStatus != "ok" {
		for _, issue := range fw.Issues {
			b.WriteString("    [!] " + issue + "\n")
		}
		if len(fw.FixCommands) > 0 {
			b.WriteString(fmt.Sprintf("    放行参考 (%s):\n", fw.FixCommands[0].Title))
			for _, line := range strings.Split(fw.FixCommands[0].Command, "\n") {
				if strings.TrimSpace(line) != "" {
					b.WriteString("      " + line + "\n")
				}
			}
		}
	}

	// 7. Proxy / VPN interference warnings
	if s.ProxyInterference.HasInterference {
		b.WriteString("  代理/VPN提醒 :\n")
		for _, w := range s.ProxyInterference.Warnings {
			b.WriteString("    [!] " + w + "\n")
		}
	}

	b.WriteString("================================================================================")
	log.Println(b.String())
}

func printFirstRunBannerIfDefaultAdmin(st *store.Store, summary netdiag.NetworkSummary) {
	var admin model.SysUser
	if err := st.DB.Where("username = ? AND status = 1", "admin").First(&admin).Error; err != nil {
		return
	}
	if !auth.VerifyPassword("admin123", admin.PasswordHash) {
		return
	}

	displayURL := summary.RecommendedURL
	if displayURL == "" || netdiag.IsLoopbackHost(displayURL) {
		port := summary.Listen.Port
		if port <= 0 {
			port = 5000
		}
		displayURL = fmt.Sprintf("http://<本机局域网IP>:%d", port)
	}

	var b strings.Builder
	b.WriteString("\n================================================================================\n")
	b.WriteString("  PhoneManager v2 首次启动 / 默认管理员引导提示\n")
	b.WriteString(fmt.Sprintf("  局域网管理台 : %s (推荐局域网访问与手机接入)\n", displayURL))
	if summary.LocalDebugURL != "" {
		b.WriteString(fmt.Sprintf("  本机调试后台 : %s (仅本机测试 / USB WebADB / Passkey 专用)\n", summary.LocalDebugURL))
	}
	b.WriteString("  默认管理员   : admin\n")
	b.WriteString("  初始测试密码 : admin123\n")
	b.WriteString("  安全提醒     : 请登录后尽快在右上角「修改密码」，改密后本提示与登录页引导将自动隐藏。\n")
	b.WriteString("================================================================================")
	log.Println(b.String())
}
