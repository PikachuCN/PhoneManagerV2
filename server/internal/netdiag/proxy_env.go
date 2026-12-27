package netdiag

import (
	"fmt"
	"os"
	"strings"
)

var proxyEnvKeys = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
	"NO_PROXY", "no_proxy",
}

// CollectProxyInterference inspects process proxy environment variables, Windows WinINET
// system proxy settings (if collected), and active VPN/TUN interfaces.
func CollectProxyInterference(addrs []InterfaceAddress, winProxy *winProxySnapshot) ProxyInterferenceReport {
	envMap := make(map[string]string)
	for _, k := range proxyEnvKeys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			envMap[k] = v
		}
	}
	return EvaluateProxyInterference(envMap, addrs, winProxy)
}

// EvaluateProxyInterference is the pure, unit-testable core of proxy and VPN interference detection.
func EvaluateProxyInterference(envProxies map[string]string, addrs []InterfaceAddress, winProxy *winProxySnapshot) ProxyInterferenceReport {
	rep := ProxyInterferenceReport{
		EnvProxies:          make(map[string]string),
		ActiveVpnInterfaces: make([]string, 0),
		Warnings:            make([]string, 0),
	}

	var activeProxyVars []string
	var noProxyVal string
	for k, v := range envProxies {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		rep.EnvProxies[k] = trimmed
		upper := strings.ToUpper(k)
		if upper == "NO_PROXY" {
			noProxyVal = trimmed
		} else {
			activeProxyVars = append(activeProxyVars, fmt.Sprintf("%s=%s", k, trimmed))
		}
	}

	if len(activeProxyVars) > 0 {
		rep.HasInterference = true
		if noProxyVal == "" || !strings.Contains(noProxyVal, "192.168.") {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("检测到进程代理环境变量（%s），可能劫持本机局域网自测或外网请求，建议在 NO_PROXY 中排除内网网段", strings.Join(activeProxyVars, ", ")))
		} else {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("检测到进程代理环境变量（%s），请确保反代域名与内网地址已列入 NO_PROXY", strings.Join(activeProxyVars, ", ")))
		}
	}

	if winProxy != nil {
		rep.WinSystemProxyEnabled = winProxy.Enabled
		rep.WinSystemProxyServer = strings.TrimSpace(winProxy.Server)
		rep.WinProxyBypass = strings.TrimSpace(winProxy.Bypass)
		if winProxy.Enabled && rep.WinSystemProxyServer != "" {
			rep.HasInterference = true
			if !strings.Contains(rep.WinProxyBypass, "192.168.") {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Windows 系统代理已开启（%s）且绕过列表未覆盖常见内网段，可能导致浏览器或工具访问局域网地址绕行代理", rep.WinSystemProxyServer))
			} else {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Windows 系统代理已开启（%s），若访问异常请确认服务端局域网 IP 位于代理绕过列表", rep.WinSystemProxyServer))
			}
		}
	}

	seenVPN := make(map[string]struct{})
	for _, a := range addrs {
		if a.Category != "vpn_tunnel" {
			continue
		}
		label := a.InterfaceName
		if a.VirtualVendor != "" && !strings.Contains(strings.ToLower(label), strings.ToLower(a.VirtualVendor)) {
			label = fmt.Sprintf("%s (%s)", a.InterfaceName, a.VirtualVendor)
		}
		if _, ok := seenVPN[label]; !ok {
			seenVPN[label] = struct{}{}
			rep.ActiveVpnInterfaces = append(rep.ActiveVpnInterfaces, label)
		}
	}

	if len(rep.ActiveVpnInterfaces) > 0 {
		rep.HasInterference = true
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("检测到活跃的 VPN / TUN 虚拟网卡（%s）：若开启了全局 TUN 接管，可能拦截手机局域网回包或改变默认出口路由，建议在代理软件中放行局域网网段直连", strings.Join(rep.ActiveVpnInterfaces, "、")))
	}

	return rep
}
