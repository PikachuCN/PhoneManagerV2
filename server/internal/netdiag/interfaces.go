package netdiag

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/netiputil"
)

var fakeIPPrefix = netip.MustParsePrefix("198.18.0.0/15")

// NormalizeListenAddr normalizes bare numeric ports (e.g. "5000" -> ":5000").
func NormalizeListenAddr(raw string, defaultAddr string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultAddr
	}
	if port, err := strconv.Atoi(s); err == nil && port > 0 && port <= 65535 {
		return ":" + strconv.Itoa(port)
	}
	return s
}

// ExtractHost strips scheme, path, brackets, and port from a URL or host[:port] string.
func ExtractHost(hostOrURL string) string {
	s := strings.TrimSpace(hostOrURL)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return strings.TrimSpace(u.Hostname())
		}
	}
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(s, "[]")
}

// ExtractPort parses the numeric port from a host:port or URL string.
func ExtractPort(addrOrURL string) int {
	s := strings.TrimSpace(addrOrURL)
	if s == "" {
		return 0
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			if p := u.Port(); p != "" {
				if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
					return n
				}
			}
			switch strings.ToLower(u.Scheme) {
			case "https", "wss":
				return 443
			case "http", "ws":
				return 80
			}
		}
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 65535 {
		return n
	}
	if _, p, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return 0
}

// IsLoopbackHost reports whether a host, host:port, or URL points to a loopback address
// (localhost, *.localhost, 127.0.0.0/8, ::1).
func IsLoopbackHost(hostOrURL string) bool {
	h := strings.ToLower(strings.TrimSpace(ExtractHost(hostOrURL)))
	if h == "" {
		return false
	}
	if h == "localhost" || h == "localhost.localdomain" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback()
	}
	return false
}

// AnalyzeListenAddr inspects raw configured address and actual bound listener address.
func AnalyzeListenAddr(rawAddr, boundAddr string, defaultPort int) ListenBinding {
	rawTrim := strings.TrimSpace(rawAddr)
	if rawTrim == "" && defaultPort > 0 {
		rawTrim = fmt.Sprintf(":%d", defaultPort)
	}
	boundTrim := strings.TrimSpace(boundAddr)

	parseHostPort := func(a string) (host string, port int) {
		if a == "" {
			return "", 0
		}
		if n, err := strconv.Atoi(a); err == nil && n > 0 && n <= 65535 {
			return "", n
		}
		if h, p, err := net.SplitHostPort(a); err == nil {
			n, _ := strconv.Atoi(p)
			return strings.Trim(h, "[]"), n
		}
		return strings.Trim(a, "[]"), 0
	}

	rawHost, rawPort := parseHostPort(rawTrim)
	boundHost, boundPort := parseHostPort(boundTrim)

	host := rawHost
	if host == "" && boundHost != "" {
		host = boundHost
	}
	port := boundPort
	if port <= 0 {
		port = rawPort
	}
	if port <= 0 {
		port = defaultPort
	}

	effectiveBound := boundTrim
	if effectiveBound == "" {
		if host == "" {
			effectiveBound = fmt.Sprintf("0.0.0.0:%d", port)
		} else {
			effectiveBound = net.JoinHostPort(host, strconv.Itoa(port))
		}
	}

	bindsAll := rawHost == "" || rawHost == "0.0.0.0" || rawHost == "::" || rawHost == "*" ||
		boundHost == "" || boundHost == "0.0.0.0" || boundHost == "::" || boundHost == "*"
	isLoopback := IsLoopbackHost(rawHost) || (!bindsAll && IsLoopbackHost(boundHost))
	if isLoopback {
		bindsAll = false
	}
	dualStack := bindsAll && (rawHost == "" || rawHost == "::" || boundHost == "::")

	displayHost := host
	if bindsAll {
		if dualStack {
			displayHost = "0.0.0.0 / [::]"
		} else {
			displayHost = "0.0.0.0"
		}
	}

	lb := ListenBinding{
		RawAddr:    rawTrim,
		BoundAddr:  effectiveBound,
		Host:       displayHost,
		Port:       port,
		BindsAll:   bindsAll,
		IsLoopback: isLoopback,
		DualStack:  dualStack,
	}
	if isLoopback {
		lb.Warning = fmt.Sprintf("当前服务仅监听回环地址 (%s)，局域网或公网手机无法接入！请将 server.httpAddr / PM_HTTP_ADDR 设为 \":%d\" 以监听全部网卡。", rawTrim, port)
	}
	return lb
}

// RawInterfaceInput allows unit-testing interface classification and sorting without OS dependency.
type RawInterfaceInput struct {
	Name  string
	MAC   string
	Addrs []string // CIDR ("192.168.1.10/24") or plain IP ("192.168.1.10")
}

// ClassifyInterface categorizes an interface address into physical_lan, public, vpn_tunnel, virtual, or link_local.
func ClassifyInterface(name string, mac string, addr netip.Addr) (category string, vendor string) {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return "link_local", ""
	}

	lowerName := strings.ToLower(strings.TrimSpace(name))
	lowerMAC := strings.ToLower(strings.TrimSpace(mac))

	// 1. VPN / TUN / Overlay network interfaces (check before generic virtual rules)
	if vendor = matchVPNInterfaceName(lowerName); vendor != "" {
		return "vpn_tunnel", vendor
	}

	// 2. Fake-IP TUN range commonly used by Clash / Mihomo / sing-box
	if addr.Is4() && fakeIPPrefix.Contains(addr) {
		return "vpn_tunnel", "Fake-IP TUN"
	}

	// 3. Container / Hypervisor / Virtual interfaces by name
	if vendor = matchVirtualInterfaceName(lowerName); vendor != "" {
		return "virtual", vendor
	}

	// 4. Virtual interfaces by MAC OUI prefix
	if vendor = matchVirtualMAC(lowerMAC); vendor != "" {
		return "virtual", vendor
	}

	// 5. Public vs Physical LAN
	if netiputil.IsPublicIP(addr.String()) {
		return "public", ""
	}
	return "physical_lan", ""
}

func matchVPNInterfaceName(lowerName string) string {
	switch {
	case strings.Contains(lowerName, "mihomo"):
		return "Mihomo/Clash"
	case strings.Contains(lowerName, "clash") || strings.Contains(lowerName, "flclash"):
		return "Clash"
	case strings.Contains(lowerName, "sing-box") || strings.Contains(lowerName, "singbox"):
		return "sing-box"
	case strings.Contains(lowerName, "tailscale") || strings.Contains(lowerName, "headscale"):
		return "Tailscale"
	case strings.Contains(lowerName, "zerotier") || strings.HasPrefix(lowerName, "zt"):
		return "ZeroTier"
	case strings.Contains(lowerName, "wireguard") || lowerName == "wg" || strings.HasPrefix(lowerName, "wg0") || strings.HasPrefix(lowerName, "wg-") || strings.HasPrefix(lowerName, "wg_"):
		return "WireGuard"
	case strings.Contains(lowerName, "openvpn") || strings.Contains(lowerName, "wintun") || strings.Contains(lowerName, "tap-windows"):
		return "OpenVPN/WinTun"
	case strings.Contains(lowerName, "v2ray") || strings.Contains(lowerName, "xray") || strings.Contains(lowerName, "nekoray") || strings.Contains(lowerName, "shadowsocks"):
		return "代理 TUN"
	case strings.Contains(lowerName, "cloudflare") || strings.Contains(lowerName, "warp"):
		return "Cloudflare WARP"
	case strings.Contains(lowerName, "easytier") || strings.Contains(lowerName, "radmin") || strings.Contains(lowerName, "hamachi") || strings.Contains(lowerName, "nebula") || strings.Contains(lowerName, "nordlynx") || strings.Contains(lowerName, "mullvad"):
		return "虚拟组网/VPN"
	case strings.HasPrefix(lowerName, "utun") || strings.HasPrefix(lowerName, "tun") || strings.HasPrefix(lowerName, "tap") || strings.HasPrefix(lowerName, "ppp"):
		return "VPN/TUN"
	case strings.Contains(lowerName, "vpn"):
		return "VPN"
	default:
		return ""
	}
}

func matchVirtualInterfaceName(lowerName string) string {
	switch {
	case strings.Contains(lowerName, "wsl"):
		return "WSL"
	case strings.Contains(lowerName, "docker") || strings.HasPrefix(lowerName, "br-") || strings.HasPrefix(lowerName, "veth") || strings.Contains(lowerName, "podman") || strings.Contains(lowerName, "cni") || strings.Contains(lowerName, "flannel") || strings.Contains(lowerName, "calico"):
		return "Docker/容器"
	case strings.Contains(lowerName, "hyper-v") || strings.Contains(lowerName, "vethernet"):
		return "Hyper-V"
	case strings.Contains(lowerName, "vmware") || strings.Contains(lowerName, "vmnet"):
		return "VMware"
	case strings.Contains(lowerName, "virtualbox") || strings.Contains(lowerName, "vbox"):
		return "VirtualBox"
	case strings.Contains(lowerName, "virbr") || strings.Contains(lowerName, "libvirt") || strings.Contains(lowerName, "qemu") || strings.Contains(lowerName, "kvm"):
		return "Libvirt/KVM"
	case strings.Contains(lowerName, "parallels"):
		return "Parallels"
	case strings.Contains(lowerName, "npcap") || strings.Contains(lowerName, "teredo") || strings.Contains(lowerName, "isatap") || strings.Contains(lowerName, "6to4") || strings.Contains(lowerName, "km-test"):
		return "虚拟适配器"
	case strings.Contains(lowerName, "bluetooth") || strings.Contains(lowerName, "蓝牙"):
		return "蓝牙网络"
	default:
		return ""
	}
}

func matchVirtualMAC(lowerMAC string) string {
	if lowerMAC == "" {
		return ""
	}
	norm := strings.ReplaceAll(lowerMAC, "-", ":")
	switch {
	case strings.HasPrefix(norm, "00:50:56"), strings.HasPrefix(norm, "00:0c:29"), strings.HasPrefix(norm, "00:05:69"):
		return "VMware"
	case strings.HasPrefix(norm, "08:00:27"):
		return "VirtualBox"
	case strings.HasPrefix(norm, "00:15:5d"):
		return "Hyper-V"
	case strings.HasPrefix(norm, "02:42:"):
		return "Docker/容器"
	case strings.HasPrefix(norm, "52:54:00"):
		return "QEMU/KVM"
	case strings.HasPrefix(norm, "00:1c:42"):
		return "Parallels"
	default:
		return ""
	}
}

// DetectPrimaryOutboundIPv4 queries the OS routing table via a non-sending UDP dial
// to find the preferred outbound IPv4 source address.
func DetectPrimaryOutboundIPv4() string {
	for _, target := range []string{"223.5.5.5:53", "8.8.8.8:53", "1.1.1.1:53"} {
		conn, err := net.DialTimeout("udp4", target, 200*time.Millisecond)
		if err != nil {
			continue
		}
		if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok && udpAddr.IP != nil {
			ip := udpAddr.IP.To4()
			_ = conn.Close()
			if ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				return ip.String()
			}
			continue
		}
		_ = conn.Close()
	}
	return ""
}

// BuildInterfaceAddresses classifies, filters, and prioritizes raw interface addresses.
// It NEVER returns loopback or link-local addresses.
func BuildInterfaceAddresses(inputs []RawInterfaceInput, port int, scheme string, primaryIP string) []InterfaceAddress {
	if scheme == "" {
		scheme = "http"
	}
	seenIP := make(map[string]struct{})
	out := make([]InterfaceAddress, 0, len(inputs))

	for _, nic := range inputs {
		for _, raw := range nic.Addrs {
			var (
				addr netip.Addr
				cidr string
			)
			if strings.Contains(raw, "/") {
				p, err := netip.ParsePrefix(raw)
				if err != nil {
					continue
				}
				addr = p.Addr().Unmap()
				cidr = fmt.Sprintf("%s/%d", addr.String(), p.Bits())
			} else {
				a, err := netip.ParseAddr(raw)
				if err != nil {
					continue
				}
				addr = a.Unmap()
			}

			if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() ||
				addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
				continue
			}

			ipStr := addr.String()
			if _, dup := seenIP[ipStr]; dup {
				continue
			}
			seenIP[ipStr] = struct{}{}

			cat, vendor := ClassifyInterface(nic.Name, nic.MAC, addr)
			if cat == "link_local" {
				continue
			}

			ipVer := "ipv6"
			if addr.Is4() {
				ipVer = "ipv4"
			}

			item := InterfaceAddress{
				InterfaceName: nic.Name,
				IP:            ipStr,
				CIDR:          cidr,
				IPVersion:     ipVer,
				Category:      cat,
				VirtualVendor: vendor,
				PrimaryRoute:  primaryIP != "" && ipStr == primaryIP,
				URL:           formatHTTPURL(scheme, ipStr, port),
				MAC:           nic.MAC,
			}
			if ipVer == "ipv4" && (cat == "physical_lan" || cat == "public") {
				item.Recommended = true
			}
			out = append(out, item)
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		return addressRank(out[i]) < addressRank(out[j])
	})

	return out
}

func addressRank(a InterfaceAddress) int {
	// Lower score = higher priority
	score := 0
	if a.IPVersion == "ipv6" {
		score += 100
	}
	switch a.Category {
	case "physical_lan":
		score += 10
	case "public":
		score += 20
	case "vpn_tunnel":
		score += 40
	case "virtual":
		score += 60
	default:
		score += 80
	}
	if a.PrimaryRoute {
		score -= 5
	}
	// Prefer RFC1918 192.168.x.x / 10.x.x.x over 172.16.x.x slightly among non-primary LANs
	if a.Category == "physical_lan" && a.IPVersion == "ipv4" {
		switch {
		case strings.HasPrefix(a.IP, "192.168."):
			score += 0
		case strings.HasPrefix(a.IP, "10."):
			score += 1
		default:
			score += 2
		}
	}
	return score
}

func formatHTTPURL(scheme, ip string, port int) string {
	host := ip
	if strings.Contains(ip, ":") && !strings.HasPrefix(ip, "[") {
		host = "[" + ip + "]"
	}
	if port <= 0 || (scheme == "http" && port == 80) || (scheme == "https" && port == 443) {
		return fmt.Sprintf("%s://%s", scheme, host)
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

// DiscoverAddresses enumerates all active non-loopback local network interfaces.
func DiscoverAddresses(port int, scheme string) []InterfaceAddress {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []InterfaceAddress{}
	}
	primaryIP := DetectPrimaryOutboundIPv4()
	inputs := make([]RawInterfaceInput, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil || len(addrs) == 0 {
			continue
		}
		rawAddrs := make([]string, 0, len(addrs))
		for _, a := range addrs {
			rawAddrs = append(rawAddrs, a.String())
		}
		inputs = append(inputs, RawInterfaceInput{
			Name:  iface.Name,
			MAC:   iface.HardwareAddr.String(),
			Addrs: rawAddrs,
		})
	}
	return BuildInterfaceAddresses(inputs, port, scheme, primaryIP)
}

// SelectRecommendations computes recommendedUrl, recommendedHost, and deduplicated accessibleUrls.
// It NEVER returns localhost or 127.0.0.1 as a recommended/accessible URL.
func SelectRecommendations(addrs []InterfaceAddress, externalURL string) (recommendedURL, recommendedHost string, accessibleURLs []string) {
	accessibleURLs = make([]string, 0, len(addrs)+1)
	seen := make(map[string]struct{})
	addURL := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" || IsLoopbackHost(u) {
			return
		}
		if _, ok := seen[u]; ok {
			return
		}
		seen[u] = struct{}{}
		accessibleURLs = append(accessibleURLs, u)
	}

	ext := strings.TrimRight(strings.TrimSpace(externalURL), "/")
	extValid := ext != "" && !IsLoopbackHost(ext)
	if extValid {
		addURL(ext)
	}

	// Add physical LAN and public IPv4 addresses first
	for _, a := range addrs {
		if a.IPVersion == "ipv4" && (a.Category == "physical_lan" || a.Category == "public") {
			addURL(a.URL)
		}
	}

	// If no physical/public IPv4 exists (e.g. VPN-only or container), include VPN IPv4 then virtual IPv4
	if len(accessibleURLs) == 0 {
		for _, a := range addrs {
			if a.IPVersion == "ipv4" && a.Category == "vpn_tunnel" {
				addURL(a.URL)
			}
		}
	}
	if len(accessibleURLs) == 0 {
		for _, a := range addrs {
			if a.IPVersion == "ipv4" {
				addURL(a.URL)
			}
		}
	}
	// Last resort: non-loopback IPv6
	if len(accessibleURLs) == 0 {
		for _, a := range addrs {
			if a.Category == "physical_lan" || a.Category == "public" {
				addURL(a.URL)
			}
		}
	}

	if len(accessibleURLs) > 0 {
		recommendedURL = accessibleURLs[0]
		recommendedHost = ExtractHost(recommendedURL)
	}

	// Prefer physical LAN / public IPv4 as host if recommendedHost is still empty
	if recommendedHost == "" {
		for _, a := range addrs {
			if a.IPVersion == "ipv4" && (a.Category == "physical_lan" || a.Category == "public") {
				recommendedHost = a.IP
				break
			}
		}
	}
	return recommendedURL, recommendedHost, accessibleURLs
}

// BestNonLoopbackHost returns the best non-loopback local IPv4 host (physical LAN preferred)
// for substituting localhost in runtime URL/SOCKS5 host resolution.
func BestNonLoopbackHost() string {
	addrs := DiscoverAddresses(0, "http")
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
