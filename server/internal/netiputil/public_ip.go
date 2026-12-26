package netiputil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	defaultPublicIPRequestTimeout = 4 * time.Second
	maxPublicIPBodyBytes          = 512
)

var defaultPublicIPEndpoints = []string{
	"https://4.ipw.cn",
	"https://myip.ipip.net/ip",
	"https://api.ipify.org",
	"https://ipv4.icanhazip.com",
	"https://ifconfig.me/ip",
	"https://checkip.amazonaws.com",
}

// DefaultAgentPublicIPConfigValue is the default comma-separated list pushed via net.publicIpApiUrls.
const DefaultAgentPublicIPConfigValue = "https://4.ipw.cn,https://myip.ipip.net/ip,https://api.ipify.org,https://ipv4.icanhazip.com,https://ifconfig.me/ip"

// LegacyAgentPublicIPConfigValue is the Stage-1 seed value automatically upgraded on boot.
const LegacyAgentPublicIPConfigValue = "https://4.ipw.cn,https://myip.ipip.net/s,https://api.ipify.org"

var reservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT / RFC 6598
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
}

// DefaultPublicIPEndpoints returns a copy of the built-in plain-text public IP discovery endpoints.
func DefaultPublicIPEndpoints() []string {
	return append([]string(nil), defaultPublicIPEndpoints...)
}

func cleanIPString(ip string) string {
	s := strings.TrimSpace(ip)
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

func isPrivateOrReservedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, p := range reservedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// IsPrivateIP reports whether ipStr parses as a private, loopback, CGNAT (100.64.0.0/10),
// link-local, multicast, unspecified, or reserved IPv4/IPv6 address.
func IsPrivateIP(ipStr string) bool {
	raw := strings.TrimSpace(ipStr)
	if raw == "" || strings.Contains(raw, "%") {
		return false
	}
	addr, err := netip.ParseAddr(cleanIPString(raw))
	if err != nil {
		return false
	}
	return isPrivateOrReservedAddr(addr)
}

// IsPublicIP reports whether ipStr parses as a valid globally routable public IPv4 or IPv6 address.
func IsPublicIP(ipStr string) bool {
	raw := strings.TrimSpace(ipStr)
	if raw == "" || strings.Contains(raw, "%") {
		return false
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		raw = raw[1 : len(raw)-1]
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return false
	}
	return !isPrivateOrReservedAddr(addr)
}

// CanonicalPublicIP returns the canonical unmapped IP string if ipStr is a valid public IP, else "".
func CanonicalPublicIP(ipStr string) string {
	if !IsPublicIP(ipStr) {
		return ""
	}
	addr, err := netip.ParseAddr(cleanIPString(ipStr))
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

// SelectPreferredPublicIP enforces OwnCore.Ping's PublicIPPreference:
//   - If reportedIP is a valid public IP, returns (canonical(reportedIP), changed).
//   - If reportedIP is empty, malformed, private, loopback, or 100.64.0.0/10 CGNAT,
//     NEVER overwrites an existing valid public IP (returns existingCanonical, false).
func SelectPreferredPublicIP(existingIP, reportedIP string) (chosen string, updated bool) {
	if pub := CanonicalPublicIP(reportedIP); pub != "" {
		prev := CanonicalPublicIP(existingIP)
		return pub, pub != prev
	}
	if prev := CanonicalPublicIP(existingIP); prev != "" {
		return prev, false
	}
	return "", false
}

type publicIPProbeResult struct {
	ip       string
	isV4     bool
	endpoint string
	err      error
}

// DetectPublicIP races the built-in plain-text public IP endpoints in parallel.
func DetectPublicIP(ctx context.Context) (string, string, error) {
	return DetectPublicIPWithEndpoints(ctx, nil, defaultPublicIPEndpoints)
}

// DetectPublicIPViaDialer races endpoints over a custom DialContext (e.g. a phone's Smux 4G tunnel).
func DetectPublicIPViaDialer(
	ctx context.Context,
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	endpoints []string,
) (ip string, winningEndpoint string, err error) {
	if len(endpoints) == 0 {
		endpoints = defaultPublicIPEndpoints
	}
	tr := &http.Transport{
		DialContext:           dialFn,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 4 * time.Second,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   defaultPublicIPRequestTimeout + 2*time.Second,
	}
	return DetectPublicIPWithEndpoints(ctx, client, endpoints)
}

// DetectPublicIPWithEndpoints queries endpoints in parallel, returning the first valid public IPv4
// immediately (canceling slower requests), or falling back to public IPv6 if no IPv4 succeeds.
// HTML captive portals, private IPs, and 100.64.0.0/10 CGNAT are strictly rejected.
func DetectPublicIPWithEndpoints(ctx context.Context, client *http.Client, endpoints []string) (string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	validEndpoints := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			validEndpoints = append(validEndpoints, trimmed)
		}
	}
	if len(validEndpoints) == 0 {
		return "", "", errors.New("no public IP endpoints configured")
	}

	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultPublicIPRequestTimeout}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	resCh := make(chan publicIPProbeResult, len(validEndpoints))
	for _, endpoint := range validEndpoints {
		ep := endpoint
		go func() {
			ip, isV4, err := fetchPublicIPFromEndpoint(runCtx, httpClient, ep)
			resCh <- publicIPProbeResult{ip: ip, isV4: isV4, endpoint: ep, err: err}
		}()
	}

	var (
		firstV6   string
		firstV6EP string
		lastErr   error
	)
	for i := 0; i < len(validEndpoints); i++ {
		select {
		case <-ctx.Done():
			if firstV6 != "" {
				return firstV6, firstV6EP, nil
			}
			return "", "", ctx.Err()
		case res := <-resCh:
			if res.err != nil {
				lastErr = res.err
				continue
			}
			if res.isV4 {
				cancel()
				return res.ip, res.endpoint, nil
			}
			if firstV6 == "" {
				firstV6 = res.ip
				firstV6EP = res.endpoint
			}
		}
	}

	if firstV6 != "" {
		return firstV6, firstV6EP, nil
	}
	if lastErr != nil {
		return "", "", fmt.Errorf("detect public IP failed: %w", lastErr)
	}
	return "", "", errors.New("detect public IP failed: no valid public IP returned")
}

func fetchPublicIPFromEndpoint(ctx context.Context, client *http.Client, endpoint string) (ip string, isV4 bool, err error) {
	reqCtx, cancel := context.WithTimeout(ctx, defaultPublicIPRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", false, fmt.Errorf("build request for %s: %w", endpoint, err)
	}
	req.Header.Set("User-Agent", "PhoneManager-Probe/2.1")
	req.Header.Set("Accept", "text/plain")

	resp, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("request %s: %w", endpoint, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", false, fmt.Errorf("endpoint %s returned status %d", endpoint, resp.StatusCode)
	}

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml") {
		return "", false, fmt.Errorf("endpoint %s returned HTML content type %q", endpoint, ct)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPublicIPBodyBytes))
	if err != nil {
		return "", false, fmt.Errorf("read response from %s: %w", endpoint, err)
	}

	raw := strings.TrimSpace(string(body))
	if raw == "" || strings.ContainsAny(raw, "<>\r\n\t ") {
		return "", false, fmt.Errorf("endpoint %s returned invalid body", endpoint)
	}

	addr, parseErr := netip.ParseAddr(raw)
	if parseErr != nil {
		return "", false, fmt.Errorf("endpoint %s returned non-IP body: %w", endpoint, parseErr)
	}
	if addr.Zone() != "" {
		return "", false, fmt.Errorf("endpoint %s returned zoned IP %q", endpoint, raw)
	}
	addr = addr.Unmap()
	if isPrivateOrReservedAddr(addr) {
		return "", false, fmt.Errorf("endpoint %s returned non-public IP %s", endpoint, addr.String())
	}
	return addr.String(), addr.Is4(), nil
}
