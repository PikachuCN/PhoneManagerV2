package netdiag

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
)

// flexSlice unmarshals JSON arrays, null, or single objects (common in PowerShell 5.1 ConvertTo-Json).
type flexSlice[T any] []T

func (f *flexSlice[T]) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []T
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*f = list
		return nil
	}
	var single T
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	*f = []T{single}
	return nil
}

// WinFirewallSnapshot models the locale-independent JSON returned by the Windows COM/Registry probe.
type WinFirewallSnapshot struct {
	IsAdmin     bool                       `json:"isAdmin"`
	ActiveMask  int                        `json:"activeMask"`
	Profiles    flexSlice[WinProfileState] `json:"profiles"`
	NetProfiles flexSlice[WinNetProfile]   `json:"netProfiles"`
	Rules       flexSlice[WinFirewallRule] `json:"rules"`
	Proxy       winProxySnapshot           `json:"proxy"`
}

type WinProfileState struct {
	Bit                 int  `json:"bit"` // 1=Domain, 2=Private, 4=Public
	Active              bool `json:"active"`
	Enabled             bool `json:"enabled"`
	DefaultInboundBlock bool `json:"defaultInboundBlock"`
	BlockAllInbound     bool `json:"blockAllInbound"`
}

type WinNetProfile struct {
	Name           string `json:"name"`
	InterfaceAlias string `json:"interfaceAlias"`
	Category       string `json:"category"` // Public | Private | DomainAuthenticated
}

type WinFirewallRule struct {
	Name            string `json:"name"`
	Action          int    `json:"action"`   // 0=Block, 1=Allow
	Profiles        int    `json:"profiles"` // bitmask
	Protocol        int    `json:"protocol"` // 6=TCP, 256=Any
	LocalPorts      string `json:"localPorts"`
	RemoteAddresses string `json:"remoteAddresses"`
	App             string `json:"app"`
}

// DetectInContainer reports whether the current process is running inside a Docker/OCI/LXC container.
func DetectInContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	if raw, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		return ParseContainerCgroup(string(raw))
	}
	return false
}

// ParseContainerCgroup inspects /proc/1/cgroup text for container runtime markers.
func ParseContainerCgroup(content string) bool {
	lower := strings.ToLower(content)
	for _, marker := range []string{"docker", "containerd", "kubepods", "lxc", "podman", "libpod"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// BuildTargetPorts builds the list of TCP ports to audit against the host firewall.
func BuildTargetPorts(opts SummaryOptions) []PortTarget {
	listen := AnalyzeListenAddr(opts.RawHTTPAddr, opts.BoundHTTPAddr, 5000)
	targets := make([]PortTarget, 0, 3)
	seen := make(map[int]struct{})

	if listen.Port > 0 {
		seen[listen.Port] = struct{}{}
		targets = append(targets, PortTarget{
			Port:        listen.Port,
			Protocol:    "tcp",
			ServiceName: "HTTP 管理后台 / Agent 隧道",
			Required:    true,
		})
	}
	if opts.Socks5Enabled {
		socksPort := ExtractPort(opts.Socks5BoundAddr)
		if socksPort <= 0 {
			socksPort = ExtractPort(opts.Socks5UnifiedAddr)
		}
		if socksPort > 0 {
			if _, ok := seen[socksPort]; !ok {
				seen[socksPort] = struct{}{}
				targets = append(targets, PortTarget{
					Port:        socksPort,
					Protocol:    "tcp",
					ServiceName: "SOCKS5 统一代理入口",
					Required:    false,
				})
			}
		}
	}
	if strings.TrimSpace(opts.TunnelTLSAddr) != "" {
		tlsPort := ExtractPort(opts.TunnelTLSAddr)
		if tlsPort > 0 {
			if _, ok := seen[tlsPort]; !ok {
				seen[tlsPort] = struct{}{}
				targets = append(targets, PortTarget{
					Port:        tlsPort,
					Protocol:    "tcp",
					ServiceName: "TCP+TLS 独立隧道",
					Required:    false,
				})
			}
		}
	}
	return targets
}

// CollectQuickSummary performs fast (<2.5s) listen, NIC, firewall, and proxy interference collection.
func CollectQuickSummary(ctx context.Context, opts SummaryOptions) NetworkSummary {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	listen := AnalyzeListenAddr(opts.RawHTTPAddr, opts.BoundHTTPAddr, 5000)
	addrs := DiscoverAddresses(listen.Port, "http")

	extRaw := strings.TrimRight(strings.TrimSpace(opts.ExternalURL), "/")
	extIsLoopback := extRaw != "" && IsLoopbackHost(extRaw)
	recURL, recHost, accessibleURLs := SelectRecommendations(addrs, extRaw)

	localDebugURL := ""
	if listen.Port > 0 && (listen.BindsAll || listen.IsLoopback) {
		localDebugURL = fmt.Sprintf("http://localhost:%d", listen.Port)
	}

	exePath := strings.TrimSpace(opts.ExePath)
	if exePath == "" {
		if p, err := os.Executable(); err == nil {
			exePath = p
		}
	}

	targets := BuildTargetPorts(opts)
	fwReport, winProxy := inspectPlatformFirewall(runCtx, targets, exePath)
	normalizeFirewallReport(&fwReport)

	proxyReport := CollectProxyInterference(addrs, winProxy)

	socksPort := ExtractPort(opts.Socks5BoundAddr)
	if socksPort <= 0 {
		socksPort = ExtractPort(opts.Socks5UnifiedAddr)
	}
	effectiveSocksHost := strings.TrimSpace(opts.Socks5PublicHost)
	if effectiveSocksHost == "" || IsLoopbackHost(effectiveSocksHost) {
		effectiveSocksHost = bestHostFromAddresses(addrs)
		if effectiveSocksHost == "" && recHost != "" && !IsLoopbackHost(recHost) {
			effectiveSocksHost = recHost
		}
	}

	var tunnelTLS *TunnelTLSNetworkInfo
	if strings.TrimSpace(opts.TunnelTLSAddr) != "" {
		tunnelTLS = &TunnelTLSNetworkInfo{
			Enabled: true,
			Addr:    strings.TrimSpace(opts.TunnelTLSAddr),
			Port:    ExtractPort(opts.TunnelTLSAddr),
		}
	}

	return NetworkSummary{
		Listen:                listen,
		ExternalURL:           extRaw,
		ExternalURLIsLoopback: extIsLoopback,
		RecommendedURL:        recURL,
		RecommendedHost:       recHost,
		AccessibleURLs:        accessibleURLs,
		LocalDebugURL:         localDebugURL,
		Addresses:             addrs,
		Socks5: Socks5NetworkInfo{
			Enabled:       opts.Socks5Enabled,
			UnifiedAddr:   opts.Socks5UnifiedAddr,
			Port:          socksPort,
			EffectiveHost: effectiveSocksHost,
			PortPoolMin:   opts.Socks5PortPoolMin,
			PortPoolMax:   opts.Socks5PortPoolMax,
		},
		TunnelTLS:         tunnelTLS,
		Firewall:          fwReport,
		ProxyInterference: proxyReport,
		InContainer:       fwReport.InContainer,
		CheckedAt:         time.Now().UTC(),
		DurationMs:        time.Since(start).Milliseconds(),
	}
}

func bestHostFromAddresses(addrs []InterfaceAddress) string {
	for _, a := range addrs {
		if a.IPVersion == "ipv4" && (a.Category == "physical_lan" || a.Category == "public") {
			return a.IP
		}
	}
	for _, a := range addrs {
		if a.IPVersion == "ipv4" && a.Category == "vpn_tunnel" {
			return a.IP
		}
	}
	for _, a := range addrs {
		if a.IPVersion == "ipv4" {
			return a.IP
		}
	}
	return ""
}

func normalizeFirewallReport(r *FirewallReport) {
	if r.Ports == nil {
		r.Ports = make([]FirewallPortStatus, 0)
	}
	if r.Issues == nil {
		r.Issues = make([]string, 0)
	}
	if r.FixCommands == nil {
		r.FixCommands = make([]FirewallFixCommand, 0)
	}
	if r.Platform == "" {
		r.Platform = runtime.GOOS
	}
}

// ApplyFirewallAllow attempts to allow the specified ports in the host firewall ONLY when
// the server process already has Administrator/root privileges (never triggers UAC).
func ApplyFirewallAllow(ctx context.Context, targets []PortTarget, exePath string) FirewallAllowResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(exePath) == "" {
		if p, err := os.Executable(); err == nil {
			exePath = p
		}
	}
	res := applyPlatformFirewallAllow(ctx, targets, exePath)
	normalizeFirewallReport(&res.Firewall)
	return res
}

// ======================== Pure Cross-Platform Firewall Evaluators ========================

// MatchPortSpec reports whether a firewall local port specification (e.g. "*", "5000",
// "80,443,5000-5010") covers port.
func MatchPortSpec(spec string, port int) bool {
	if port <= 0 {
		return false
	}
	s := strings.TrimSpace(spec)
	if s == "" || s == "*" || strings.EqualFold(s, "any") || strings.EqualFold(s, "all") {
		return true
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		if tok == "*" || strings.EqualFold(tok, "any") {
			return true
		}
		if idx := strings.IndexByte(tok, '-'); idx > 0 {
			lo, err1 := strconv.Atoi(strings.TrimSpace(tok[:idx]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(tok[idx+1:]))
			if err1 == nil && err2 == nil && port >= lo && port <= hi {
				return true
			}
			continue
		}
		if n, err := strconv.Atoi(tok); err == nil && n == port {
			return true
		}
	}
	return false
}

// MatchWindowsExePath compares a Windows firewall rule ApplicationName with the current executable path.
func MatchWindowsExePath(ruleApp, exePath string) bool {
	a := normalizeWinPath(ruleApp)
	b := normalizeWinPath(exePath)
	if a == "" || b == "" {
		return false
	}
	return a == b
}

func normalizeWinPath(p string) string {
	s := strings.Trim(strings.TrimSpace(p), `"`)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "/", `\`)
	return strings.ToLower(s)
}

func isLoopbackOnlyRemote(remote string) bool {
	s := strings.TrimSpace(remote)
	if s == "" || s == "*" || strings.EqualFold(s, "any") || strings.Contains(strings.ToLower(s), "localsubnet") {
		return false
	}
	parts := strings.Split(s, ",")
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if idx := strings.IndexByte(tok, '/'); idx > 0 {
			tok = tok[:idx]
		}
		if idx := strings.IndexByte(tok, '-'); idx > 0 {
			tok = tok[:idx]
		}
		if !IsLoopbackHost(tok) {
			return false
		}
	}
	return true
}

func winProfileName(bit int) string {
	switch bit {
	case 1:
		return "Domain"
	case 2:
		return "Private"
	case 4:
		return "Public"
	default:
		return fmt.Sprintf("Profile(%d)", bit)
	}
}

func winProfileCN(bit int) string {
	switch bit {
	case 1:
		return "域网络(Domain)"
	case 2:
		return "专用网络(Private)"
	case 4:
		return "公用网络(Public)"
	default:
		return winProfileName(bit)
	}
}

// EvaluateWindowsFirewallJSON parses and evaluates the JSON snapshot produced by firewall_windows.go.
func EvaluateWindowsFirewallJSON(rawJSON []byte, exePath string, targets []PortTarget) (FirewallReport, *winProxySnapshot, error) {
	var snap WinFirewallSnapshot
	if err := json.Unmarshal(rawJSON, &snap); err != nil {
		return FirewallReport{}, nil, err
	}
	rep := EvaluateWindowsFirewallSnapshot(snap, exePath, targets)
	proxyCopy := snap.Proxy
	return rep, &proxyCopy, nil
}

// EvaluateWindowsFirewallSnapshot evaluates Windows Defender Firewall profile states and rules.
func EvaluateWindowsFirewallSnapshot(snap WinFirewallSnapshot, exePath string, targets []PortTarget) FirewallReport {
	report := FirewallReport{
		Platform:       "windows",
		InContainer:    false,
		Engine:         "Windows Defender Firewall",
		IsAdmin:        snap.IsAdmin,
		CanAutoAllow:   snap.IsAdmin,
		ExePath:        exePath,
		ActiveProfiles: make([]string, 0),
		Ports:          make([]FirewallPortStatus, 0, len(targets)),
		Issues:         make([]string, 0),
		FixCommands:    make([]FirewallFixCommand, 0),
	}

	var activeEnabledMask int
	var needAllowMask int
	var blockAllMask int
	profileMap := make(map[int]WinProfileState, len(snap.Profiles))

	for _, p := range snap.Profiles {
		profileMap[p.Bit] = p
		isActive := p.Active || (snap.ActiveMask&p.Bit) != 0
		if !isActive {
			continue
		}
		report.ActiveProfiles = append(report.ActiveProfiles, winProfileName(p.Bit))
		if p.Enabled {
			activeEnabledMask |= p.Bit
			if p.DefaultInboundBlock {
				needAllowMask |= p.Bit
			}
			if p.BlockAllInbound {
				blockAllMask |= p.Bit
			}
		}
	}

	report.Active = activeEnabledMask != 0
	if pub, ok := profileMap[4]; ok {
		pubActive := pub.Active || (snap.ActiveMask&4) != 0
		if pubActive && pub.Enabled && (pub.DefaultInboundBlock || pub.BlockAllInbound) {
			report.PublicProfileRisk = true
		}
	}

	// Detect hidden inbound Block rules targeting the current executable on active enabled profiles
	var exeBlockRuleNames []string
	if activeEnabledMask != 0 && strings.TrimSpace(exePath) != "" {
		for _, r := range snap.Rules {
			if r.Action != 0 {
				continue
			}
			if (r.Profiles & activeEnabledMask) == 0 {
				continue
			}
			if r.App != "" && MatchWindowsExePath(r.App, exePath) {
				report.ExeBlocked = true
				if r.Name != "" {
					exeBlockRuleNames = appendUnique(exeBlockRuleNames, r.Name)
				}
			}
		}
	}

	if report.ExeBlocked {
		report.Issues = append(report.Issues, fmt.Sprintf("检测到针对当前程序的 Windows 防火墙入站阻止规则（%s）！通常由首次弹窗点击「取消」产生，会彻底拦截所有手机连接。", strings.Join(exeBlockRuleNames, "、")))
	}
	if blockAllMask != 0 {
		report.Issues = append(report.Issues, "当前活动防火墙配置文件启用了「阻止所有传入连接（包括允许列表中的应用）」，所有手机均无法访问！")
	}
	if report.PublicProfileRisk {
		report.Issues = append(report.Issues, "当前网络配置文件为「公用网络 (Public)」且默认阻止入站：若未显式放行端口或改为专用网络，手机将无法连入。")
	}

	var portsNeedingAllow []int
	hasBlockedPort := false
	hasNotAllowedRequired := false
	hasNotAllowedOptional := false

	for _, target := range targets {
		ps := FirewallPortStatus{
			Port:        target.Port,
			Protocol:    target.Protocol,
			ServiceName: target.ServiceName,
			Required:    target.Required,
		}

		if activeEnabledMask == 0 {
			ps.Status = "disabled"
			ps.Reason = "当前活动网络配置文件的 Windows 防火墙未启用，入站端口不会被系统防火墙拦截"
			report.Ports = append(report.Ports, ps)
			continue
		}

		if blockAllMask != 0 {
			ps.Status = "blocked"
			ps.Reason = "Windows 防火墙开启了「阻止所有传入连接」，全部入站端口均被阻断"
			hasBlockedPort = true
			portsNeedingAllow = append(portsNeedingAllow, target.Port)
			report.Ports = append(report.Ports, ps)
			continue
		}

		var blockNames []string
		var allowNames []string
		var allowedMask int

		for _, r := range snap.Rules {
			if (r.Profiles & activeEnabledMask) == 0 {
				continue
			}
			if r.Protocol != 6 && r.Protocol != 256 {
				continue
			}
			if r.App != "" && !MatchWindowsExePath(r.App, exePath) {
				continue
			}
			if !MatchPortSpec(r.LocalPorts, target.Port) {
				continue
			}
			if r.Action == 0 {
				if !isLoopbackOnlyRemote(r.RemoteAddresses) {
					blockNames = appendUnique(blockNames, r.Name)
				}
			} else if r.Action == 1 {
				if !isLoopbackOnlyRemote(r.RemoteAddresses) {
					allowedMask |= (r.Profiles & activeEnabledMask)
					allowNames = appendUnique(allowNames, r.Name)
				}
			}
		}

		if len(blockNames) > 0 {
			ps.Status = "blocked"
			ps.MatchedRules = blockNames
			if report.ExeBlocked {
				ps.Reason = "被当前程序的隐藏入站阻止规则拦截，请清除阻止规则并放行该端口"
			} else {
				ps.Reason = "存在显式入站阻止规则拦截该端口"
			}
			hasBlockedPort = true
			portsNeedingAllow = append(portsNeedingAllow, target.Port)
		} else if needAllowMask == 0 {
			ps.Status = "allowed"
			ps.Reason = "当前活动防火墙默认允许入站"
		} else if (allowedMask & needAllowMask) == needAllowMask {
			ps.Status = "allowed"
			ps.MatchedRules = allowNames
			ps.Reason = "已存在入站放行规则覆盖当前活动网络"
		} else {
			missingMask := needAllowMask &^ allowedMask
			missingNames := make([]string, 0, 3)
			for _, bit := range []int{1, 2, 4} {
				if (missingMask & bit) != 0 {
					missingNames = append(missingNames, winProfileCN(bit))
				}
			}
			ps.Status = "not_allowed"
			ps.MatchedRules = allowNames
			ps.Reason = fmt.Sprintf("活动防火墙（%s）默认阻止入站，尚未检测到覆盖该端口的允许规则", strings.Join(missingNames, "、"))
			portsNeedingAllow = append(portsNeedingAllow, target.Port)
			if target.Required {
				hasNotAllowedRequired = true
			} else {
				hasNotAllowedOptional = true
			}
		}

		report.Ports = append(report.Ports, ps)
	}

	if hasNotAllowedRequired || hasNotAllowedOptional {
		portStrs := make([]string, 0, len(portsNeedingAllow))
		for _, p := range portsNeedingAllow {
			portStrs = append(portStrs, strconv.Itoa(p))
		}
		report.Issues = append(report.Issues, fmt.Sprintf("端口 TCP %s 尚未在当前活动防火墙配置文件中放行。", strings.Join(portStrs, ", ")))
	}

	switch {
	case report.ExeBlocked || hasBlockedPort:
		report.OverallStatus = "blocked"
	case hasNotAllowedRequired || hasNotAllowedOptional || (report.PublicProfileRisk && report.Active && len(portsNeedingAllow) > 0):
		report.OverallStatus = "warning"
	default:
		report.OverallStatus = "ok"
	}

	if len(portsNeedingAllow) > 0 || report.ExeBlocked {
		var lines []string
		if exePath != "" {
			escapedExe := strings.ReplaceAll(exePath, "'", "''")
			lines = append(lines, fmt.Sprintf("Get-NetFirewallApplicationFilter -Program '%s' -ErrorAction SilentlyContinue | Get-NetFirewallRule | Where-Object { $_.Direction -eq 'Inbound' -and $_.Action -eq 'Block' } | Remove-NetFirewallRule", escapedExe))
		}
		targetPorts := portsNeedingAllow
		if len(targetPorts) == 0 {
			for _, t := range targets {
				targetPorts = append(targetPorts, t.Port)
			}
		}
		for _, p := range targetPorts {
			ruleName := fmt.Sprintf("PhoneManagerV2-TCP-%d", p)
			lines = append(lines, fmt.Sprintf("Remove-NetFirewallRule -DisplayName '%s' -ErrorAction SilentlyContinue; New-NetFirewallRule -DisplayName '%s' -Direction Inbound -Action Allow -Protocol TCP -LocalPort %d -Profile Any", ruleName, ruleName, p))
		}
		report.FixCommands = append(report.FixCommands, FirewallFixCommand{
			Title:         "管理员 PowerShell 一键清理阻止规则并放行服务端口",
			Shell:         "powershell",
			Command:       strings.Join(lines, "\n"),
			RequiresAdmin: true,
			Note:          "请右键「Windows 终端 / PowerShell」选择「以管理员身份运行」后粘贴执行。",
		})
	}

	if report.PublicProfileRisk {
		report.FixCommands = append(report.FixCommands, FirewallFixCommand{
			Title:         "（可选）将当前公用网络切换为专用网络（Private）",
			Shell:         "powershell",
			Command:       "Get-NetConnectionProfile | Where-Object { $_.NetworkCategory -eq 'Public' } | Set-NetConnectionProfile -NetworkCategory Private",
			RequiresAdmin: true,
			Note:          "适用于可信公司办公/家庭局域网；若不切换，执行上方端口放行命令（-Profile Any）同样可正常访问。",
		})
	}

	return report
}

// EvaluateContainerFirewallReport builds the firewall report when running inside Docker/OCI.
func EvaluateContainerFirewallReport(targets []PortTarget) FirewallReport {
	report := FirewallReport{
		Platform:      runtime.GOOS,
		InContainer:   true,
		Engine:        "container",
		Active:        false,
		OverallStatus: "warning",
		IsAdmin:       false,
		CanAutoAllow:  false,
		Ports:         make([]FirewallPortStatus, 0, len(targets)),
		Issues: []string{
			"检测到服务端运行在容器环境内，无法直接探测宿主机防火墙策略；请确认宿主机已映射对应端口并放行宿主机防火墙/云安全组。",
		},
		FixCommands: make([]FirewallFixCommand, 0, 2),
	}

	var ufwCmds, fwdCmds []string
	for _, t := range targets {
		report.Ports = append(report.Ports, FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "container_host",
			Reason:      "运行于容器内，请确认 Docker 端口映射 (-p) 及宿主机防火墙已放行",
		})
		ufwCmds = append(ufwCmds, fmt.Sprintf("sudo ufw allow %d/tcp", t.Port))
		fwdCmds = append(fwdCmds, fmt.Sprintf("sudo firewall-cmd --permanent --add-port=%d/tcp", t.Port))
	}
	if len(ufwCmds) > 0 {
		report.FixCommands = append(report.FixCommands,
			FirewallFixCommand{
				Title:         "宿主机放行命令（Ubuntu/Debian ufw）",
				Shell:         "bash",
				Command:       strings.Join(ufwCmds, " && "),
				RequiresAdmin: true,
				Note:          "请在 Docker 宿主机上执行（同时检查云服务器安全组入方向规则）。",
			},
			FirewallFixCommand{
				Title:         "宿主机放行命令（CentOS/RHEL/Rocky firewalld）",
				Shell:         "bash",
				Command:       strings.Join(fwdCmds, " && ") + " && sudo firewall-cmd --reload",
				RequiresAdmin: true,
			},
		)
	}
	return report
}

// ParseUFWStatus parses `ufw status` output into a FirewallReport.
func ParseUFWStatus(output string, isRoot bool, targets []PortTarget) FirewallReport {
	report := FirewallReport{
		Platform:     "linux",
		InContainer:  false,
		Engine:       "ufw",
		IsAdmin:      isRoot,
		CanAutoAllow: isRoot,
		Ports:        make([]FirewallPortStatus, 0, len(targets)),
		Issues:       make([]string, 0),
		FixCommands:  make([]FirewallFixCommand, 0),
	}

	lower := strings.ToLower(output)
	if strings.Contains(lower, "status: inactive") {
		report.Active = false
		report.OverallStatus = "ok"
		for _, t := range targets {
			report.Ports = append(report.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "disabled",
				Reason:      "ufw 防火墙当前未启用 (inactive)",
			})
		}
		return report
	}

	if !strings.Contains(lower, "status: active") {
		report.OverallStatus = "unknown"
		report.Issues = append(report.Issues, "无法读取 ufw 防火墙状态（可能需要 root 权限查看）。")
		addLinuxUnknownPortsAndCmds(&report, "ufw", targets)
		return report
	}

	report.Active = true
	lines := strings.Split(output, "\n")
	var needAllow []int
	hasBlocked := false

	for _, t := range targets {
		ps := FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "not_allowed",
			Reason:      "ufw 已启用但未发现匹配该 TCP 端口的放行规则",
		}
		for _, rawLine := range lines {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "Status:") || strings.HasPrefix(line, "To") || strings.HasPrefix(line, "--") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			targetSpec := strings.ToLower(fields[0])
			if !matchUFWPortSpec(targetSpec, t.Port) {
				continue
			}
			upperLine := strings.ToUpper(line)
			if strings.Contains(upperLine, "DENY") || strings.Contains(upperLine, "REJECT") {
				ps.Status = "blocked"
				ps.Reason = "ufw 存在拒绝/拦截该端口的规则"
				ps.MatchedRules = appendUnique(ps.MatchedRules, line)
				hasBlocked = true
				break
			}
			if strings.Contains(upperLine, "ALLOW") {
				ps.Status = "allowed"
				ps.Reason = "ufw 已放行该端口"
				ps.MatchedRules = appendUnique(ps.MatchedRules, line)
			}
		}
		if ps.Status == "not_allowed" || ps.Status == "blocked" {
			needAllow = append(needAllow, t.Port)
		}
		report.Ports = append(report.Ports, ps)
	}

	switch {
	case hasBlocked:
		report.OverallStatus = "blocked"
	case len(needAllow) > 0:
		report.OverallStatus = "warning"
	default:
		report.OverallStatus = "ok"
	}

	if len(needAllow) > 0 {
		cmds := make([]string, 0, len(needAllow))
		portStrs := make([]string, 0, len(needAllow))
		for _, p := range needAllow {
			cmds = append(cmds, fmt.Sprintf("sudo ufw allow %d/tcp", p))
			portStrs = append(portStrs, strconv.Itoa(p))
		}
		report.Issues = append(report.Issues, fmt.Sprintf("ufw 已启用，但端口 TCP %s 尚未放行。", strings.Join(portStrs, ", ")))
		report.FixCommands = append(report.FixCommands, FirewallFixCommand{
			Title:         "ufw 一键放行服务端口",
			Shell:         "bash",
			Command:       strings.Join(cmds, " && "),
			RequiresAdmin: true,
		})
	}
	return report
}

func matchUFWPortSpec(spec string, port int) bool {
	// Examples: "5000/tcp", "5000", "5000:5100/tcp", "5000/udp"
	if strings.HasSuffix(spec, "/udp") {
		return false
	}
	spec = strings.TrimSuffix(spec, "/tcp")
	spec = strings.ReplaceAll(spec, ":", "-")
	return MatchPortSpec(spec, port)
}

// ParseFirewalldOutput parses `firewall-cmd --list-ports` / `--list-all` output into a FirewallReport.
func ParseFirewalldOutput(portsOutput string, isRoot bool, targets []PortTarget) FirewallReport {
	report := FirewallReport{
		Platform:     "linux",
		InContainer:  false,
		Engine:       "firewalld",
		Active:       true,
		IsAdmin:      isRoot,
		CanAutoAllow: isRoot,
		Ports:        make([]FirewallPortStatus, 0, len(targets)),
		Issues:       make([]string, 0),
		FixCommands:  make([]FirewallFixCommand, 0),
	}

	tokens := strings.Fields(strings.ToLower(portsOutput))
	var needAllow []int
	for _, t := range targets {
		matched := ""
		for _, tok := range tokens {
			if strings.HasSuffix(tok, "/udp") {
				continue
			}
			clean := strings.TrimSuffix(tok, "/tcp")
			if MatchPortSpec(clean, t.Port) {
				matched = tok
				break
			}
		}
		if matched != "" {
			report.Ports = append(report.Ports, FirewallPortStatus{
				Port:         t.Port,
				Protocol:     t.Protocol,
				ServiceName:  t.ServiceName,
				Required:     t.Required,
				Status:       "allowed",
				Reason:       "firewalld 已放行该端口",
				MatchedRules: []string{matched},
			})
		} else {
			needAllow = append(needAllow, t.Port)
			report.Ports = append(report.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "not_allowed",
				Reason:      "firewalld 正在运行，但未在当前活动区域放行该端口",
			})
		}
	}

	if len(needAllow) > 0 {
		report.OverallStatus = "warning"
		cmds := make([]string, 0, len(needAllow)+1)
		portStrs := make([]string, 0, len(needAllow))
		for _, p := range needAllow {
			cmds = append(cmds, fmt.Sprintf("sudo firewall-cmd --permanent --add-port=%d/tcp", p))
			portStrs = append(portStrs, strconv.Itoa(p))
		}
		cmds = append(cmds, "sudo firewall-cmd --reload")
		report.Issues = append(report.Issues, fmt.Sprintf("firewalld 正在运行，但端口 TCP %s 尚未放行。", strings.Join(portStrs, ", ")))
		report.FixCommands = append(report.FixCommands, FirewallFixCommand{
			Title:         "firewalld 永久放行服务端口并重载",
			Shell:         "bash",
			Command:       strings.Join(cmds, " && "),
			RequiresAdmin: true,
		})
	} else {
		report.OverallStatus = "ok"
	}
	return report
}

func addLinuxUnknownPortsAndCmds(report *FirewallReport, engine string, targets []PortTarget) {
	var cmds []string
	for _, t := range targets {
		report.Ports = append(report.Ports, FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "unknown",
			Reason:      "当前进程非 root，无法读取系统防火墙规则，请手动确认端口已放行",
		})
		switch engine {
		case "ufw":
			cmds = append(cmds, fmt.Sprintf("sudo ufw allow %d/tcp", t.Port))
		case "firewalld":
			cmds = append(cmds, fmt.Sprintf("sudo firewall-cmd --permanent --add-port=%d/tcp", t.Port))
		default:
			cmds = append(cmds, fmt.Sprintf("sudo iptables -I INPUT -p tcp --dport %d -j ACCEPT", t.Port))
		}
	}
	if len(cmds) > 0 {
		cmdStr := strings.Join(cmds, " && ")
		if engine == "firewalld" {
			cmdStr += " && sudo firewall-cmd --reload"
		}
		report.FixCommands = append(report.FixCommands, FirewallFixCommand{
			Title:         fmt.Sprintf("Linux 放行端口命令 (%s)", engine),
			Shell:         "bash",
			Command:       cmdStr,
			RequiresAdmin: true,
		})
	}
}

func appendUnique(list []string, item string) []string {
	item = strings.TrimSpace(item)
	if item == "" {
		return list
	}
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}

// ======================== Full End-to-End Diagnostic Runner ========================

// RunFullDiagnostics executes the 7-dimension diagnostic suite concurrently (bounded <= 6s).
func RunFullDiagnostics(ctx context.Context, opts DiagnosticOptions) FullDiagnosticReport {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	summary := CollectQuickSummary(runCtx, opts.SummaryOptions)

	targetURL := strings.TrimRight(strings.TrimSpace(opts.TargetURL), "/")
	if targetURL == "" {
		targetURL = strings.TrimRight(strings.TrimSpace(opts.ExternalURL), "/")
	}

	checks := make([]DiagnosticCheckItem, 0, 12)

	// 1. Listen Binding Check
	checks = append(checks, buildListenCheck(summary))

	// 2. Network Interface Check
	checks = append(checks, buildInterfaceCheck(summary))

	// 3. Firewall Check
	checks = append(checks, buildFirewallCheck(summary))

	// 4. Proxy & VPN Interference Check
	checks = append(checks, buildProxyInterferenceCheck(summary))

	// 5-7. Concurrent Active Probes (Self LAN HTTP/WS, External/Reverse Proxy, Outbound)
	var (
		wg          sync.WaitGroup
		selfChecks  []DiagnosticCheckItem
		extChecks   []DiagnosticCheckItem
		outChecks   []DiagnosticCheckItem
	)

	// Self-probe base URL
	selfBase := strings.TrimRight(strings.TrimSpace(opts.SelfProbeBaseURL), "/")
	if selfBase == "" {
		for _, a := range summary.Addresses {
			if a.IPVersion == "ipv4" && (a.Category == "physical_lan" || a.Category == "public") {
				selfBase = a.URL
				break
			}
		}
		if selfBase == "" && summary.Listen.Port > 0 {
			selfBase = fmt.Sprintf("http://127.0.0.1:%d", summary.Listen.Port)
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		selfChecks = runSelfProbes(runCtx, selfBase)
	}()

	if targetURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			extChecks = runExternalTargetProbes(runCtx, targetURL)
		}()
	}

	if !opts.SkipOutbound {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outChecks = runOutboundProbes(runCtx, opts.GitHubAPIBase, opts.GitHubRepo, opts.GitHubToken)
		}()
	}

	wg.Wait()

	checks = append(checks, selfChecks...)
	checks = append(checks, extChecks...)
	checks = append(checks, outChecks...)

	var passCnt, warnCnt, failCnt int
	for _, item := range checks {
		switch item.Status {
		case "pass":
			passCnt++
		case "warn":
			warnCnt++
		case "fail":
			failCnt++
		}
	}
	overall := "pass"
	if failCnt > 0 {
		overall = "fail"
	} else if warnCnt > 0 {
		overall = "warn"
	}

	return FullDiagnosticReport{
		Summary:       summary,
		TargetURL:     targetURL,
		OverallStatus: overall,
		PassCount:     passCnt,
		WarnCount:     warnCnt,
		FailCount:     failCnt,
		Checks:        checks,
		CheckedAt:     time.Now().UTC(),
		DurationMs:    time.Since(start).Milliseconds(),
	}
}

func buildListenCheck(s NetworkSummary) DiagnosticCheckItem {
	item := DiagnosticCheckItem{
		ID:       "listen_binding",
		Category: "listen",
		Name:     "服务端口监听绑定",
	}
	if s.Listen.IsLoopback {
		item.Status = "fail"
		item.Summary = fmt.Sprintf("服务仅监听本机回环地址 %s，手机无法接入", s.Listen.BoundAddr)
		item.Detail = s.Listen.Warning
		item.Suggestion = fmt.Sprintf("请将配置 server.httpAddr 或环境变量 PM_HTTP_ADDR 修改为 \":%d\" 后重启服务端。", s.Listen.Port)
		return item
	}
	if s.Listen.BindsAll {
		item.Status = "pass"
		stackLabel := "IPv4"
		if s.Listen.DualStack {
			stackLabel = "IPv4 + IPv6 双栈"
		}
		item.Summary = fmt.Sprintf("已全网卡监听端口 %d（%s）", s.Listen.Port, stackLabel)
		detail := fmt.Sprintf("HTTP 监听: %s (%s)", s.Listen.BoundAddr, s.Listen.Host)
		if s.Socks5.Enabled {
			detail += fmt.Sprintf("；SOCKS5 统一入口: %s（端口池 %d-%d）", s.Socks5.UnifiedAddr, s.Socks5.PortPoolMin, s.Socks5.PortPoolMax)
		}
		if s.TunnelTLS != nil && s.TunnelTLS.Enabled {
			detail += fmt.Sprintf("；TLS 隧道: %s", s.TunnelTLS.Addr)
		}
		item.Detail = detail
		return item
	}
	item.Status = "warn"
	item.Summary = fmt.Sprintf("服务仅绑定在特定地址 %s", s.Listen.BoundAddr)
	item.Detail = fmt.Sprintf("原始配置 %s，未监听全部网卡。", s.Listen.RawAddr)
	item.Suggestion = "如存在多网卡或切换 Wi-Fi/有线场景，建议将 httpAddr 设为 \":5000\" 监听全部网卡。"
	return item
}

func buildInterfaceCheck(s NetworkSummary) DiagnosticCheckItem {
	item := DiagnosticCheckItem{
		ID:       "network_interfaces",
		Category: "network",
		Name:     "网卡分类与局域网可达地址",
	}
	var physical, virtual, vpn []string
	for _, a := range s.Addresses {
		if a.IPVersion != "ipv4" {
			continue
		}
		switch a.Category {
		case "physical_lan", "public":
			label := a.IP + " (" + a.InterfaceName + ")"
			if a.PrimaryRoute {
				label += " ★主路由"
			}
			physical = append(physical, label)
		case "vpn_tunnel":
			vpn = append(vpn, a.IP+" ("+a.InterfaceName+")")
		case "virtual":
			virtual = append(virtual, a.IP+" ("+a.InterfaceName+")")
		}
	}

	if len(physical) > 0 {
		item.Status = "pass"
		item.Summary = fmt.Sprintf("发现 %d 个推荐物理/直连 IPv4 地址，首选：%s", len(physical), s.RecommendedURL)
		var details []string
		details = append(details, "推荐网卡: "+strings.Join(physical, "，"))
		if len(vpn) > 0 {
			details = append(details, "VPN/组网网卡: "+strings.Join(vpn, "，"))
		}
		if len(virtual) > 0 {
			details = append(details, "已隔离虚拟网卡: "+strings.Join(virtual, "，"))
		}
		item.Detail = strings.Join(details, "；")
		if s.ExternalURLIsLoopback {
			item.Status = "warn"
			item.Summary = "已发现物理局域网地址，但配置的 ExternalURL 指向 localhost/127.0.0.1"
			item.Suggestion = fmt.Sprintf("请将 server.externalUrl / PM_EXTERNAL_URL 清空或改为 %s（或真实域名），切勿填写 localhost。", s.RecommendedURL)
		}
		return item
	}

	if len(vpn) > 0 || len(virtual) > 0 {
		item.Status = "warn"
		item.Summary = "未发现物理局域网 IPv4，仅检测到 VPN 或虚拟网卡地址"
		item.Detail = fmt.Sprintf("VPN 网卡: %d 个，虚拟网卡: %d 个", len(vpn), len(virtual))
		item.Suggestion = "若运行在容器内，请使用宿主机真实局域网 IP 或配置 PM_EXTERNAL_URL 供手机访问。"
		return item
	}

	item.Status = "fail"
	item.Summary = "未检测到任何非回环局域网/公网 IP 地址"
	item.Suggestion = "请检查本机是否已连接 Wi-Fi 或有线以太网。"
	return item
}

func buildFirewallCheck(s NetworkSummary) DiagnosticCheckItem {
	fw := s.Firewall
	item := DiagnosticCheckItem{
		ID:       "firewall_status",
		Category: "firewall",
		Name:     "操作系统防火墙放行检查",
	}

	portSummaries := make([]string, 0, len(fw.Ports))
	for _, p := range fw.Ports {
		portSummaries = append(portSummaries, fmt.Sprintf("TCP %d(%s): %s", p.Port, p.ServiceName, p.Status))
	}
	item.Detail = fmt.Sprintf("引擎: %s；活动配置: %s；端口明细: %s",
		fw.Engine, strings.Join(fw.ActiveProfiles, "/"), strings.Join(portSummaries, "；"))

	switch fw.OverallStatus {
	case "ok":
		item.Status = "pass"
		if !fw.Active {
			item.Summary = fmt.Sprintf("%s 当前未启用，入站流量不会被系统防火墙阻拦", fw.Engine)
		} else {
			item.Summary = fmt.Sprintf("%s 已启用且所有必需服务端口均已放行", fw.Engine)
		}
	case "blocked":
		item.Status = "fail"
		if fw.ExeBlocked {
			item.Summary = "检测到针对当前服务端程序的隐藏入站阻止规则，手机连接将被直接拦截！"
		} else {
			item.Summary = "检测到显式防火墙阻止规则拦截服务端口"
		}
		item.Suggestion = strings.Join(fw.Issues, " ")
		if len(fw.FixCommands) > 0 {
			item.Suggestion += " 可使用上方防火墙卡片的一键放行或复制管理员命令修复。"
		}
	case "warning":
		item.Status = "warn"
		if fw.InContainer {
			item.Summary = "容器环境无法检测宿主机防火墙，请确认宿主机已映射并放行端口"
		} else if fw.PublicProfileRisk {
			item.Summary = "当前处于「公用网络 (Public)」且部分端口尚未放行，手机可能超时"
		} else {
			item.Summary = "防火墙已开启，但部分服务端口尚未检测到入站放行规则"
		}
		item.Suggestion = strings.Join(fw.Issues, " ")
	default:
		item.Status = "warn"
		item.Summary = fmt.Sprintf("无法自动确认 %s 状态，请手动检查入站放行策略", fw.Engine)
		item.Suggestion = strings.Join(fw.Issues, " ")
	}
	return item
}

func buildProxyInterferenceCheck(s NetworkSummary) DiagnosticCheckItem {
	pi := s.ProxyInterference
	item := DiagnosticCheckItem{
		ID:       "proxy_interference",
		Category: "interference",
		Name:     "本机系统代理与 VPN/TUN 干扰排查",
	}
	if !pi.HasInterference {
		item.Status = "pass"
		item.Summary = "未检测到代理环境变量、系统代理或活跃 VPN/TUN 网卡干扰"
		return item
	}
	item.Status = "warn"
	item.Summary = fmt.Sprintf("检测到 %d 项潜在代理或 VPN 干扰因素", len(pi.Warnings))
	item.Detail = strings.Join(pi.Warnings, "；")
	item.Suggestion = "如手机扫码或直连失败，请检查代理软件是否开启 TUN 全局模式，并将局域网网段（192.168.0.0/16、10.0.0.0/8、172.16.0.0/12）加入直连/绕过规则。"
	return item
}

func newDirectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil, // Bypass system/env proxy to test direct reachability
			DialContext: (&net.Dialer{
				Timeout: timeout,
			}).DialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		},
	}
}

func runSelfProbes(ctx context.Context, baseURL string) []DiagnosticCheckItem {
	if baseURL == "" {
		return []DiagnosticCheckItem{{
			ID:       "self_http_ping",
			Category: "self_probe",
			Name:     "本机局域网 HTTP / WS 自测",
			Status:   "skip",
			Summary:  "缺少可自测的本机监听地址",
		}}
	}

	httpItem := probeHTTPPing(ctx, "self_http_ping", "self_probe", "本机局域网 HTTP 连通自测", baseURL, true)
	wsItem := probeWSEndpoint(ctx, "self_ws_probe", "self_probe", "本机局域网 WebSocket 握手自测", baseURL, true)
	return []DiagnosticCheckItem{httpItem, wsItem}
}

func runExternalTargetProbes(ctx context.Context, targetURL string) []DiagnosticCheckItem {
	parsed, err := url.Parse(targetURL)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return []DiagnosticCheckItem{{
			ID:         "external_url_invalid",
			Category:   "external",
			Name:       "外部/反代目标地址校验",
			Status:     "fail",
			Summary:    fmt.Sprintf("目标地址格式无效：%s", targetURL),
			Suggestion: "请输入完整地址，例如 http://192.168.1.10:5000 或 https://pm.example.com",
		}}
	}

	if IsLoopbackHost(targetURL) {
		return []DiagnosticCheckItem{{
			ID:         "external_loopback",
			Category:   "external",
			Name:       "外部/反代目标地址校验",
			Status:     "fail",
			Summary:    fmt.Sprintf("目标地址 %s 指向本机回环地址，手机绝对无法访问！", targetURL),
			Suggestion: "请替换为服务端所在机器的局域网 IP（如 192.168.x.x:5000）或可公网解析的反向代理域名。",
		}}
	}

	results := make([]DiagnosticCheckItem, 0, 4)

	// 6a. DNS resolution
	host := parsed.Hostname()
	if _, ipErr := netip.ParseAddr(host); ipErr != nil {
		t0 := time.Now()
		dnsCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		ips, lookupErr := net.DefaultResolver.LookupIPAddr(dnsCtx, host)
		cancel()
		lat := time.Since(t0).Milliseconds()
		if lookupErr != nil || len(ips) == 0 {
			results = append(results, DiagnosticCheckItem{
				ID:         "external_dns",
				Category:   "external",
				Name:       "目标域名 DNS 解析",
				Status:     "fail",
				LatencyMs:  lat,
				Summary:    fmt.Sprintf("无法解析域名 %s", host),
				Detail:     errString(lookupErr),
				Suggestion: "请检查域名 A/AAAA 解析记录是否正确配置，或确认本地 DNS 服务器可用。",
			})
			return results
		}
		ipList := make([]string, 0, len(ips))
		for _, ip := range ips {
			ipList = append(ipList, ip.IP.String())
		}
		results = append(results, DiagnosticCheckItem{
			ID:        "external_dns",
			Category:  "external",
			Name:      "目标域名 DNS 解析",
			Status:    "pass",
			LatencyMs: lat,
			Summary:   fmt.Sprintf("解析成功：%s", strings.Join(ipList, ", ")),
		})
	}

	// 6b. TLS check for https
	if strings.EqualFold(parsed.Scheme, "https") {
		results = append(results, probeTLS(ctx, parsed))
	}

	// 6c. External HTTP ping
	httpItem := probeHTTPPing(ctx, "external_http_ping", "external", "外部/反代 HTTP 服务探测", targetURL, false)
	results = append(results, httpItem)

	// 6d. External WS probe
	wsItem := probeWSEndpoint(ctx, "external_ws_probe", "external", "外部/反代 WebSocket 穿透校验", targetURL, false)
	if httpItem.Status == "pass" && wsItem.Status == "fail" {
		wsItem.Suggestion = "HTTP 接口正常但 WebSocket 握手失败！这是典型的 Nginx / 反代 / CDN 漏配 WebSocket Upgrade 头所致，请在反代配置中添加：proxy_http_version 1.1; proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection \"upgrade\";"
	}
	results = append(results, wsItem)

	return results
}

func probeTLS(ctx context.Context, parsed *url.URL) DiagnosticCheckItem {
	item := DiagnosticCheckItem{
		ID:       "external_tls",
		Category: "external",
		Name:     "HTTPS / TLS 证书有效性检查",
	}
	port := parsed.Port()
	if port == "" {
		port = "443"
	}
	addr := net.JoinHostPort(parsed.Hostname(), port)
	t0 := time.Now()
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 3 * time.Second},
		Config: &tls.Config{
			ServerName: parsed.Hostname(),
			MinVersion: tls.VersionTLS12,
		},
	}
	tlsCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	conn, err := dialer.DialContext(tlsCtx, "tcp", addr)
	cancel()
	item.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		item.Status = "fail"
		item.Summary = "TLS 握手或证书校验失败"
		item.Detail = err.Error()
		item.Suggestion = "请确认证书有效未过期、域名匹配且包含完整中间证书链；Android Agent 默认不信任自签证书。"
		return item
	}
	defer conn.Close()

	state := conn.(*tls.Conn).ConnectionState()
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		daysLeft := int(time.Until(leaf.NotAfter).Hours() / 24)
		item.Detail = fmt.Sprintf("签发者: %s；到期时间: %s（剩余 %d 天）", leaf.Issuer.CommonName, leaf.NotAfter.Format("2006-01-02"), daysLeft)
		if daysLeft <= 14 {
			item.Status = "warn"
			item.Summary = fmt.Sprintf("TLS 证书有效但即将在 %d 天内过期", daysLeft)
			item.Suggestion = "请尽快续期 SSL/TLS 证书，避免过期后手机隧道断连。"
			return item
		}
		item.Status = "pass"
		item.Summary = fmt.Sprintf("TLS 证书校验通过（剩余 %d 天有效）", daysLeft)
		return item
	}
	item.Status = "pass"
	item.Summary = "TLS 握手成功"
	return item
}

func probeHTTPPing(ctx context.Context, id, category, name, baseURL string, isSelf bool) DiagnosticCheckItem {
	item := DiagnosticCheckItem{
		ID:       id,
		Category: category,
		Name:     name,
	}
	pingURL := strings.TrimRight(baseURL, "/") + "/api/v1/system/ping"
	client := newDirectHTTPClient(3 * time.Second)

	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, pingURL, nil)
	if err != nil {
		item.Status = "fail"
		item.Summary = "构造探测请求失败"
		item.Detail = err.Error()
		return item
	}
	req.Header.Set("User-Agent", "PhoneManager-NetDiag/2.0")

	t0 := time.Now()
	resp, err := client.Do(req)
	item.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		item.Status = "fail"
		item.Summary = fmt.Sprintf("HTTP 请求 %s 失败", baseURL)
		item.Detail = err.Error()
		if isSelf {
			item.Suggestion = "请检查本机防火墙、端口监听绑定以及是否开启了劫持局域网的 VPN/TUN 模式。"
		} else {
			item.Suggestion = "请检查目标端口转发、反向代理进程状态、云安全组与防火墙入站放行规则。"
		}
		return item
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != http.StatusOK {
		item.Status = "fail"
		item.Summary = fmt.Sprintf("HTTP 返回异常状态码 %d", resp.StatusCode)
		item.Detail = fmt.Sprintf("URL: %s，响应片段: %s", pingURL, truncateSnippet(string(body), 160))
		item.Suggestion = "如遇 502/504 请检查 Nginx upstream 端口配置；如遇 403/404 请检查反代路径映射与 WAF 策略。"
		return item
	}

	var env struct {
		Code int `json:"code"`
		Data struct {
			Pong            bool   `json:"pong"`
			Service         string `json:"service"`
			Version         string `json:"version"`
			ClientIP        string `json:"clientIp"`
			ViaReverseProxy bool   `json:"viaReverseProxy"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Code != 0 || !env.Data.Pong {
		item.Status = "fail"
		item.Summary = "收到 HTTP 200 但响应非 PhoneManager v2 协议格式"
		item.Detail = fmt.Sprintf("可能命中了网关认证页、其他站点或错误反代目标：%s", truncateSnippet(string(body), 160))
		item.Suggestion = "请核对端口号与反代 upstream 指向，确认抵达的是 PhoneManager v2 服务端。"
		return item
	}

	item.Status = "pass"
	via := "直连"
	if env.Data.ViaReverseProxy {
		via = "经反向代理"
	}
	item.Summary = fmt.Sprintf("HTTP 连通正常（%dms，%s）", item.LatencyMs, via)
	item.Detail = fmt.Sprintf("目标: %s，服务端版本: %s，识别来源 IP: %s", pingURL, env.Data.Version, env.Data.ClientIP)
	return item
}

func probeWSEndpoint(ctx context.Context, id, category, name, baseURL string, isSelf bool) DiagnosticCheckItem {
	item := DiagnosticCheckItem{
		ID:       id,
		Category: category,
		Name:     name,
	}

	wsBase := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	}
	wsURL := wsBase + "/api/v1/system/ws-probe"

	dialer := websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 3 * time.Second,
	}
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	t0 := time.Now()
	conn, resp, err := dialer.DialContext(dialCtx, wsURL, http.Header{
		"User-Agent": []string{"PhoneManager-NetDiag/2.0"},
	})
	if err != nil {
		item.LatencyMs = time.Since(t0).Milliseconds()
		item.Status = "fail"
		statusHint := ""
		if resp != nil {
			statusHint = fmt.Sprintf(" (HTTP %d)", resp.StatusCode)
		}
		item.Summary = fmt.Sprintf("WebSocket 握手失败%s", statusHint)
		item.Detail = err.Error()
		if isSelf {
			item.Suggestion = "请检查本机安全软件或端口冲突是否中断了 WebSocket 升级。"
		} else {
			item.Suggestion = "请确认反代（Nginx/Caddy/Traefik/Cloudflare）已允许 WebSocket Upgrade 握手。"
		}
		return item
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msgBytes, readErr := conn.ReadMessage()
	item.LatencyMs = time.Since(t0).Milliseconds()
	if readErr != nil {
		item.Status = "fail"
		item.Summary = "WebSocket 已握手但未收到服务端探测首帧"
		item.Detail = readErr.Error()
		return item
	}

	var hello struct {
		OK      bool   `json:"ok"`
		Service string `json:"service"`
	}
	if err := json.Unmarshal(msgBytes, &hello); err != nil || !hello.OK {
		item.Status = "fail"
		item.Summary = "WebSocket 首帧格式异常"
		item.Detail = truncateSnippet(string(msgBytes), 160)
		return item
	}

	// Best-effort close frame
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "ok"), time.Now().Add(300*time.Millisecond))

	item.Status = "pass"
	item.Summary = fmt.Sprintf("WebSocket 隧道握手与双向通信正常（%dms）", item.LatencyMs)
	item.Detail = fmt.Sprintf("目标: %s", wsURL)
	return item
}

func runOutboundProbes(ctx context.Context, githubAPIBase, githubRepo, githubToken string) []DiagnosticCheckItem {
	results := make([]DiagnosticCheckItem, 2)
	var wg sync.WaitGroup

	// 7a. Server Public IP race
	wg.Add(1)
	go func() {
		defer wg.Done()
		item := DiagnosticCheckItem{
			ID:       "outbound_public_ip",
			Category: "outbound",
			Name:     "外网连通性与服务端出口公网 IP",
		}
		t0 := time.Now()
		subCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		ip, ep, err := netiputil.DetectPublicIP(subCtx)
		cancel()
		item.LatencyMs = time.Since(t0).Milliseconds()
		if err != nil {
			item.Status = "warn"
			item.Summary = "未能探测到服务端出口公网 IP（纯内网离线部署可忽略）"
			item.Detail = err.Error()
			item.Suggestion = "如为纯局域网无外网环境可忽略此项；如需在线同步 OTA 与离线 IP 库，请检查本机外网访问与 DNS。"
		} else {
			item.Status = "pass"
			item.Summary = fmt.Sprintf("外网连通正常，当前服务端公网出口 IP：%s（%dms）", ip, item.LatencyMs)
			item.Detail = fmt.Sprintf("最快响应探测点：%s", ep)
		}
		results[0] = item
	}()

	// 7b. GitHub API reachability (Auto-OTA dependency)
	wg.Add(1)
	go func() {
		defer wg.Done()
		item := DiagnosticCheckItem{
			ID:       "outbound_github_api",
			Category: "outbound",
			Name:     "GitHub API 连通性（自动 OTA 同步依赖）",
		}
		apiBase := strings.TrimRight(strings.TrimSpace(githubAPIBase), "/")
		if apiBase == "" {
			apiBase = "https://api.github.com"
		}
		repo := strings.TrimSpace(githubRepo)
		if repo == "" {
			repo = "PikachuCN/PhoneManagerV2"
		}
		probeURL := fmt.Sprintf("%s/repos/%s", apiBase, repo)

		subCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		req, err := http.NewRequestWithContext(subCtx, http.MethodGet, probeURL, nil)
		if err != nil {
			item.Status = "warn"
			item.Summary = "GitHub API 地址配置异常"
			item.Detail = err.Error()
			results[1] = item
			return
		}
		req.Header.Set("User-Agent", "PhoneManager-NetDiag/2.0")
		req.Header.Set("Accept", "application/vnd.github+json")
		if strings.TrimSpace(githubToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(githubToken))
		}

		client := &http.Client{
			Timeout: 2500 * time.Millisecond,
		}
		t0 := time.Now()
		resp, err := client.Do(req)
		item.LatencyMs = time.Since(t0).Milliseconds()
		if err != nil {
			item.Status = "warn"
			item.Summary = "无法访问 GitHub API（不影响局域网手机管理，但自动 OTA 同步将受限）"
			item.Detail = err.Error()
			item.Suggestion = "可通过离线手动上传 APK 使用 OTA，或配置可访问 GitHub 的网络 / PM_GITHUB_API_BASE。"
			results[1] = item
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			item.Status = "pass"
			item.Summary = fmt.Sprintf("GitHub API 连通正常（HTTP %d，%dms）", resp.StatusCode, item.LatencyMs)
			item.Detail = fmt.Sprintf("已验证仓库接口：%s", probeURL)
		case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
			item.Status = "warn"
			item.Summary = fmt.Sprintf("GitHub API 可达但触发速率限制（HTTP %d）", resp.StatusCode)
			item.Suggestion = "建议在配置或 OTA 自动化设置中填入只读 GitHub Token 以提升调用配额。"
		default:
			item.Status = "warn"
			item.Summary = fmt.Sprintf("GitHub API 返回状态码 HTTP %d", resp.StatusCode)
			item.Detail = fmt.Sprintf("请求地址：%s", probeURL)
		}
		results[1] = item
	}()

	wg.Wait()
	return results
}

func truncateSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
