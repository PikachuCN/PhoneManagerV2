package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/app"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/store"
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

	buildInfo := config.BuildInfo{
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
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

	switcher := app.NewSwitchableHandler(nil)
	httpSrv := &http.Server{
		Addr:              cfg.Server.HttpAddr,
		Handler:           switcher,
		ReadHeaderTimeout: 15 * time.Second,
	}

	var (
		runtimeMu     sync.Mutex
		activeRuntime *app.Runtime
	)

	// 2. Detect startup mode: setup.yaml -> existing DB -> PM_INIT_ADMIN_* -> Setup Mode
	startupRes, err := app.PrepareStartup(context.Background(), cfg)
	if err != nil {
		log.Fatalf("[boot] 启动初始化检测失败: %v", err)
	}

	if !startupRes.NeedsSetup {
		if startupRes.Reason == "headless_init" {
			log.Printf("[boot] 已通过 PM_INIT_ADMIN_* 完成无人值守初始化（管理员: %s）", startupRes.HeadlessAdmin)
		}
		rt, err := app.Boot(app.BootOptions{
			Cfg:           cfg,
			BuildInfo:     buildInfo,
			BoundHTTPAddr: boundHTTPAddr,
			ExistingStore: startupRes.ExistingStore,
		})
		if err != nil {
			if startupRes.ExistingStore != nil {
				_ = startupRes.ExistingStore.Close()
			}
			log.Fatalf("[boot] 启动业务服务失败: %v", err)
		}
		activeRuntime = rt
		switcher.Swap(rt.Router)

		log.Printf("[boot] PhoneManager v2 (%s, commit=%s, db=%s) listening on %s", Version, Commit, rt.Store.Driver, boundHTTPAddr)
		printStartupNetworkBanner(rt.QuickSummary)
		printLegacyWeakPasswordNoticeIfNeeded(rt.Store, rt.QuickSummary)
	} else {
		summaryCtx, summaryCancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		quickSummary := netdiag.CollectQuickSummary(summaryCtx, netdiag.SummaryOptions{
			RawHTTPAddr:       cfg.Server.HttpAddr,
			BoundHTTPAddr:     boundHTTPAddr,
			ExternalURL:       cfg.Server.ExternalURL,
			Socks5Enabled:     cfg.Socks5.Enabled,
			Socks5UnifiedAddr: cfg.Socks5.UnifiedAddr,
			Socks5PublicHost:  cfg.Socks5.PublicHost,
			Socks5PortPoolMin: cfg.Socks5.PortPoolMin,
			Socks5PortPoolMax: cfg.Socks5.PortPoolMax,
			TunnelTLSAddr:     cfg.Server.TunnelTLSAddr,
		})
		summaryCancel()

		setupSrv := api.NewSetupServer(api.SetupServerDeps{
			Cfg:           cfg,
			BuildInfo:     buildInfo,
			BoundHTTPAddr: boundHTTPAddr,
			QuickSummary:  quickSummary,
			OnComplete: func(nextCfg *config.Config, st *store.Store) error {
				rt, err := app.Boot(app.BootOptions{
					Cfg:           nextCfg,
					BuildInfo:     buildInfo,
					BoundHTTPAddr: boundHTTPAddr,
					ExistingStore: st,
				})
				if err != nil {
					return err
				}
				runtimeMu.Lock()
				activeRuntime = rt
				runtimeMu.Unlock()

				switcher.Swap(rt.Router)
				log.Printf("[setup] 初始化已完成并进程内热启动成功 (db=%s)，初始化接口已永久锁定", rt.Store.Driver)
				printStartupNetworkBanner(rt.QuickSummary)
				return nil
			},
		})
		switcher.Swap(setupSrv.Router())

		log.Printf("[boot] PhoneManager v2 (%s, commit=%s) running in FIRST-RUN SETUP MODE on %s", Version, Commit, boundHTTPAddr)
		printSetupModeBanner(cfg, quickSummary)
	}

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

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("[shutdown] http shutdown error: %v", err)
	}

	runtimeMu.Lock()
	rt := activeRuntime
	runtimeMu.Unlock()
	if rt != nil {
		rt.Shutdown()
	}
	log.Println("[shutdown] completed cleanly")
}

func printSetupModeBanner(cfg *config.Config, s netdiag.NetworkSummary) {
	setupURL := s.RecommendedURL
	if setupURL == "" || netdiag.IsLoopbackHost(setupURL) {
		port := s.Listen.Port
		if port <= 0 {
			port = 5000
		}
		setupURL = fmt.Sprintf("http://<本机局域网IP>:%d", port)
	}
	setupURL = strings.TrimRight(setupURL, "/") + "/setup"

	var b strings.Builder
	b.WriteString("\n================================================================================\n")
	b.WriteString(fmt.Sprintf("  PhoneManager v2 首次部署初始化向导 (%s)\n", Version))
	b.WriteString("--------------------------------------------------------------------------------\n")
	b.WriteString("  当前状态     : 尚未初始化（仅开放 /setup 向导与健康探针，业务接口已保护）\n")
	b.WriteString(fmt.Sprintf("  推荐向导地址 : ★ %s\n", setupURL))
	if s.LocalDebugURL != "" {
		b.WriteString(fmt.Sprintf("  本机访问地址 : %s/setup\n", strings.TrimRight(s.LocalDebugURL, "/")))
	}
	if strings.TrimSpace(cfg.Setup.SetupToken) != "" {
		b.WriteString("  防抢注口令   : 已启用 PM_SETUP_TOKEN 保护（提交向导时需输入环境变量中的口令）\n")
	} else {
		b.WriteString("  防抢注口令   : 未启用（完成初始化后 /setup 接口将自动永久锁定；公网部署建议设置 PM_SETUP_TOKEN）\n")
	}
	b.WriteString("  无人值守提示 : 也可通过设置环境变量 PM_INIT_ADMIN_USER 与 PM_INIT_ADMIN_PASSWORD(>=8位) 跳过向导。\n")
	b.WriteString("================================================================================")
	log.Println(b.String())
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

func printLegacyWeakPasswordNoticeIfNeeded(st *store.Store, summary netdiag.NetworkSummary) {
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
	b.WriteString("  [安全提醒] 检测到历史升级账号 admin 仍在使用弱默认密码\n")
	b.WriteString(fmt.Sprintf("  管理后台地址 : %s\n", displayURL))
	b.WriteString("  建议操作     : 请立即登录并在右上角「修改密码」更换为高强度密码。\n")
	b.WriteString("================================================================================")
	log.Println(b.String())
}
