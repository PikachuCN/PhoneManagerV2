package socks5

import (
	"crypto/rand"
	"fmt"
	"net/netip"
	"strings"

	"github.com/phonemanager/phonemanager-server/internal/model"
)

// DedicatedPolicySettingKey is the SystemSetting key storing global dedicated proxy port defaults.
const DedicatedPolicySettingKey = "proxy.dedicated_policy"

// Dedicated port authentication mode constants.
const (
	AuthModeInherit       = "inherit"
	AuthModeLANNoAuth     = "lan_no_auth"
	AuthModeUnifiedAuth   = "unified_auth"
	AuthModeCustomAuth    = "custom_auth"
	AuthModeNoAuth        = "no_auth"
	AuthModeRandomPerPort = "random_per_port"
)

const readablePasswordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var (
	trustedLoopbackV4  = netip.MustParsePrefix("127.0.0.0/8")
	trustedPrivate10   = netip.MustParsePrefix("10.0.0.0/8")
	trustedPrivate172  = netip.MustParsePrefix("172.16.0.0/12")
	trustedPrivate192  = netip.MustParsePrefix("192.168.0.0/16")
	cgnatCarrierPrefix = netip.MustParsePrefix("100.64.0.0/10")
	trustedLoopbackV6  = netip.MustParsePrefix("::1/128")
	trustedULAV6       = netip.MustParsePrefix("fc00::/7")
	trustedLinkLocalV6 = netip.MustParsePrefix("fe80::/10")
)

// DedicatedProxyPolicy defines global defaults for per-device dedicated 4G/5G proxy ports.
type DedicatedProxyPolicy struct {
	AutoAssignOnConnect bool   `json:"autoAssignOnConnect"`
	DefaultEnabled      bool   `json:"defaultEnabled"`
	AuthMode            string `json:"authMode"`
	UnifiedUsername     string `json:"unifiedUsername"`
	UnifiedPassword     string `json:"unifiedPassword"`
	DefaultIPWhitelist  string `json:"defaultIpWhitelist"`
	DefaultNetPolicy    string `json:"defaultNetPolicy"`
}

// ResolvedPortAuth holds the effective runtime authentication parameters for a dedicated port.
type ResolvedPortAuth struct {
	EffectiveAuthMode    string
	EffectiveUsername    string
	EffectivePassword    string
	EffectiveIPWhitelist string
}

// GenerateReadablePassword generates a human-friendly alphanumeric password without ambiguous characters.
func GenerateReadablePassword(length int) string {
	if length <= 0 {
		length = 8
	}
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "pm4g2026"
	}
	out := make([]byte, length)
	alphaLen := byte(len(readablePasswordAlphabet))
	for i, b := range raw {
		out[i] = readablePasswordAlphabet[b%alphaLen]
	}
	return string(out)
}

// DefaultDedicatedProxyPolicy builds a fresh default policy with a newly generated 8-char unified password.
func DefaultDedicatedProxyPolicy() DedicatedProxyPolicy {
	return DedicatedProxyPolicy{
		AutoAssignOnConnect: true,
		DefaultEnabled:      true,
		AuthMode:            AuthModeLANNoAuth,
		UnifiedUsername:     "pmproxy",
		UnifiedPassword:     GenerateReadablePassword(8),
		DefaultIPWhitelist:  "",
		DefaultNetPolicy:    "cellular_strict",
	}
}

// NormalizeDedicatedPolicy validates and normalizes a DedicatedProxyPolicy before persistence.
func NormalizeDedicatedPolicy(p DedicatedProxyPolicy, prevPassword string) (DedicatedProxyPolicy, error) {
	mode := strings.ToLower(strings.TrimSpace(p.AuthMode))
	if mode == "" {
		mode = AuthModeLANNoAuth
	}
	switch mode {
	case AuthModeLANNoAuth, AuthModeUnifiedAuth, AuthModeNoAuth, AuthModeRandomPerPort:
		p.AuthMode = mode
	default:
		return p, fmt.Errorf("不支持的全局鉴权模式: %s", p.AuthMode)
	}

	p.UnifiedUsername = strings.TrimSpace(p.UnifiedUsername)
	if p.UnifiedUsername == "" {
		p.UnifiedUsername = "pmproxy"
	}
	if p.UnifiedPassword == "" {
		if prevPassword != "" {
			p.UnifiedPassword = prevPassword
		} else {
			p.UnifiedPassword = GenerateReadablePassword(8)
		}
	}
	p.DefaultIPWhitelist = strings.TrimSpace(p.DefaultIPWhitelist)

	np := strings.ToLower(strings.TrimSpace(p.DefaultNetPolicy))
	switch np {
	case "", "cellular_strict":
		p.DefaultNetPolicy = "cellular_strict"
	case "cellular_preferred", "system_default":
		p.DefaultNetPolicy = np
	default:
		return p, fmt.Errorf("不支持的默认出网策略: %s", p.DefaultNetPolicy)
	}
	return p, nil
}

func cleanClientAddrString(ipStr string) string {
	s := strings.TrimSpace(ipStr)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if idx := strings.IndexByte(s, '%'); idx > 0 {
		s = s[:idx]
	}
	return s
}

// IsTrustedLANOrLoopback reports whether clientIP belongs to loopback (127.0.0.0/8, ::1)
// or RFC1918 / RFC4193 / IPv6 link-local private networks (10/8, 172.16/12, 192.168/16, fc00::/7, fe80::/10).
// Dual-stack IPv4-mapped IPv6 addresses (e.g. ::ffff:192.168.x.x) are unmapped first,
// and carrier-grade NAT 100.64.0.0/10 is strictly excluded.
func IsTrustedLANOrLoopback(clientIP string) bool {
	cleaned := cleanClientAddrString(clientIP)
	if cleaned == "" {
		return false
	}
	addr, err := netip.ParseAddr(cleaned)
	if err != nil || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		if cgnatCarrierPrefix.Contains(addr) {
			return false
		}
		return trustedLoopbackV4.Contains(addr) ||
			trustedPrivate10.Contains(addr) ||
			trustedPrivate172.Contains(addr) ||
			trustedPrivate192.Contains(addr)
	}
	return trustedLoopbackV6.Contains(addr) ||
		trustedULAV6.Contains(addr) ||
		trustedLinkLocalV6.Contains(addr)
}

// MergeIPWhitelists combines global and per-port IP/CIDR whitelists without duplicates.
func MergeIPWhitelists(globalList, portList string) string {
	g := strings.TrimSpace(globalList)
	p := strings.TrimSpace(portList)
	if g == "" {
		return p
	}
	if p == "" {
		return g
	}
	replacer := strings.NewReplacer("\n", ",", "\r", ",", ";", ",", " ", ",")
	seen := make(map[string]bool)
	var merged []string
	for _, raw := range strings.Split(replacer.Replace(g+","+p), ",") {
		item := strings.TrimSpace(raw)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		merged = append(merged, item)
	}
	return strings.Join(merged, ",")
}

// ResolvePortAuth computes the live effective auth mode, credentials, and merged IP whitelist for a port.
func ResolvePortAuth(portCfg model.DeviceProxyPort, global DedicatedProxyPolicy) ResolvedPortAuth {
	mergedWL := MergeIPWhitelists(global.DefaultIPWhitelist, portCfg.IPWhitelist)
	portMode := strings.ToLower(strings.TrimSpace(portCfg.AuthMode))

	// Backward compatibility for legacy rows where AuthMode was not explicitly set
	if portMode == "" {
		if !portCfg.AuthRequired {
			portMode = AuthModeNoAuth
		} else if portCfg.Username != "" && portCfg.Password != "" {
			portMode = AuthModeCustomAuth
		} else {
			portMode = AuthModeInherit
		}
	}

	effectiveMode := portMode
	if portMode == AuthModeInherit {
		effectiveMode = strings.ToLower(strings.TrimSpace(global.AuthMode))
		if effectiveMode == "" {
			effectiveMode = AuthModeLANNoAuth
		}
	}

	unifiedUser := strings.TrimSpace(global.UnifiedUsername)
	if unifiedUser == "" {
		unifiedUser = "pmproxy"
	}
	unifiedPass := global.UnifiedPassword

	switch effectiveMode {
	case AuthModeNoAuth:
		return ResolvedPortAuth{
			EffectiveAuthMode:    AuthModeNoAuth,
			EffectiveUsername:    "",
			EffectivePassword:    "",
			EffectiveIPWhitelist: mergedWL,
		}

	case AuthModeUnifiedAuth:
		return ResolvedPortAuth{
			EffectiveAuthMode:    AuthModeUnifiedAuth,
			EffectiveUsername:    unifiedUser,
			EffectivePassword:    unifiedPass,
			EffectiveIPWhitelist: mergedWL,
		}

	case AuthModeCustomAuth, AuthModeRandomPerPort:
		u := strings.TrimSpace(portCfg.Username)
		p := portCfg.Password
		if u == "" {
			if portCfg.DeviceID > 0 {
				u = fmt.Sprintf("dev%d", portCfg.DeviceID)
			} else {
				u = unifiedUser
			}
		}
		if p == "" {
			p = unifiedPass
		}
		return ResolvedPortAuth{
			EffectiveAuthMode:    effectiveMode,
			EffectiveUsername:    u,
			EffectivePassword:    p,
			EffectiveIPWhitelist: mergedWL,
		}

	default: // AuthModeLANNoAuth
		u := unifiedUser
		p := unifiedPass
		if portMode == AuthModeLANNoAuth && strings.TrimSpace(portCfg.Username) != "" && portCfg.Password != "" {
			u = strings.TrimSpace(portCfg.Username)
			p = portCfg.Password
		}
		return ResolvedPortAuth{
			EffectiveAuthMode:    AuthModeLANNoAuth,
			EffectiveUsername:    u,
			EffectivePassword:    p,
			EffectiveIPWhitelist: mergedWL,
		}
	}
}

// EvaluateClient determines whether clientIP is permitted on the port and whether passwordless access is allowed.
func (r ResolvedPortAuth) EvaluateClient(clientIP string) (allowNoAuth bool, ipAllowed bool, requireAuth bool) {
	switch r.EffectiveAuthMode {
	case AuthModeNoAuth:
		if r.EffectiveIPWhitelist != "" && !MatchIPWhitelist(clientIP, r.EffectiveIPWhitelist, false) {
			return false, false, false
		}
		return true, true, false

	case AuthModeUnifiedAuth, AuthModeCustomAuth, AuthModeRandomPerPort:
		if r.EffectiveIPWhitelist != "" && !MatchIPWhitelist(clientIP, r.EffectiveIPWhitelist, false) {
			return false, false, true
		}
		return false, true, true

	default: // AuthModeLANNoAuth
		trusted := IsTrustedLANOrLoopback(clientIP) ||
			(r.EffectiveIPWhitelist != "" && MatchIPWhitelist(clientIP, r.EffectiveIPWhitelist, false))
		if trusted {
			return true, true, false
		}
		return false, true, true
	}
}
