package netdiag

import "time"

// ListenBinding describes the actual network binding of the HTTP/WS server.
type ListenBinding struct {
	RawAddr    string `json:"rawAddr"`
	BoundAddr  string `json:"boundAddr"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	BindsAll   bool   `json:"bindsAll"`
	IsLoopback bool   `json:"isLoopback"`
	DualStack  bool   `json:"dualStack"`
	Warning    string `json:"warning,omitempty"`
}

// InterfaceAddress represents a single non-loopback IP address discovered on a network interface.
type InterfaceAddress struct {
	InterfaceName string `json:"interfaceName"`
	IP            string `json:"ip"`
	CIDR          string `json:"cidr,omitempty"`
	IPVersion     string `json:"ipVersion"` // "ipv4" | "ipv6"
	Category      string `json:"category"`  // "physical_lan" | "public" | "vpn_tunnel" | "virtual" | "link_local"
	VirtualVendor string `json:"virtualVendor,omitempty"`
	Recommended   bool   `json:"recommended"`
	PrimaryRoute  bool   `json:"primaryRoute,omitempty"`
	URL           string `json:"url"`
	MAC           string `json:"mac,omitempty"`
}

// Socks5NetworkInfo summarizes the SOCKS5 proxy listening ports and effective client host.
type Socks5NetworkInfo struct {
	Enabled       bool   `json:"enabled"`
	UnifiedAddr   string `json:"unifiedAddr"`
	Port          int    `json:"port"`
	EffectiveHost string `json:"effectiveHost"`
	PortPoolMin   int    `json:"portPoolMin"`
	PortPoolMax   int    `json:"portPoolMax"`
}

// TunnelTLSNetworkInfo describes the optional raw TCP+TLS direct tunnel listener.
type TunnelTLSNetworkInfo struct {
	Enabled bool   `json:"enabled"`
	Addr    string `json:"addr,omitempty"`
	Port    int    `json:"port,omitempty"`
}

// PortTarget describes a TCP/UDP service port that should be verified against the host firewall.
type PortTarget struct {
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"` // "tcp"
	ServiceName string `json:"serviceName"`
	Required    bool   `json:"required"`
}

// FirewallPortStatus holds the firewall evaluation status for a single service port.
type FirewallPortStatus struct {
	Port         int      `json:"port"`
	Protocol     string   `json:"protocol"`
	ServiceName  string   `json:"serviceName"`
	Required     bool     `json:"required"`
	Status       string   `json:"status"` // "allowed" | "blocked" | "not_allowed" | "disabled" | "container_host" | "unknown"
	Reason       string   `json:"reason"`
	MatchedRules []string `json:"matchedRules,omitempty"`
}

// FirewallFixCommand is an actionable copyable command to resolve a detected firewall issue.
type FirewallFixCommand struct {
	Title         string `json:"title"`
	Shell         string `json:"shell"` // "powershell" | "bash"
	Command       string `json:"command"`
	RequiresAdmin bool   `json:"requiresAdmin"`
	Note          string `json:"note,omitempty"`
}

// FirewallReport summarizes the host firewall inspection across Windows, Linux, macOS, and containers.
type FirewallReport struct {
	Platform          string               `json:"platform"`
	InContainer       bool                 `json:"inContainer"`
	Engine            string               `json:"engine"`
	Active            bool                 `json:"active"`
	OverallStatus     string               `json:"overallStatus"` // "ok" | "warning" | "blocked" | "unknown"
	IsAdmin           bool                 `json:"isAdmin"`
	CanAutoAllow      bool                 `json:"canAutoAllow"`
	ActiveProfiles    []string             `json:"activeProfiles,omitempty"`
	PublicProfileRisk bool                 `json:"publicProfileRisk"`
	ExePath           string               `json:"exePath,omitempty"`
	ExeBlocked        bool                 `json:"exeBlocked"`
	Ports             []FirewallPortStatus `json:"ports"`
	Issues            []string             `json:"issues"`
	FixCommands       []FirewallFixCommand `json:"fixCommands"`
}

// FirewallAllowResult is returned by ApplyFirewallAllow / POST /api/v1/system/firewall/allow.
type FirewallAllowResult struct {
	Applied       bool           `json:"applied"`
	NeedElevation bool           `json:"needElevation"`
	Message       string         `json:"message"`
	AppliedPorts  []int          `json:"appliedPorts,omitempty"`
	Firewall      FirewallReport `json:"firewall"`
}

// ProxyInterferenceReport describes local proxy env vars, Windows system proxy, and VPN/TUN interfaces.
type ProxyInterferenceReport struct {
	EnvProxies            map[string]string `json:"envProxies"`
	WinSystemProxyEnabled bool              `json:"winSystemProxyEnabled"`
	WinSystemProxyServer  string            `json:"winSystemProxyServer,omitempty"`
	WinProxyBypass        string            `json:"winProxyBypass,omitempty"`
	ActiveVpnInterfaces   []string          `json:"activeVpnInterfaces"`
	HasInterference       bool              `json:"hasInterference"`
	Warnings              []string          `json:"warnings"`
}

// NetworkSummary is the fast startup and dashboard snapshot of server network reachability.
type NetworkSummary struct {
	Listen                ListenBinding           `json:"listen"`
	ExternalURL           string                  `json:"externalUrl,omitempty"`
	ExternalURLIsLoopback bool                    `json:"externalUrlIsLoopback,omitempty"`
	RecommendedURL        string                  `json:"recommendedUrl"`
	RecommendedHost       string                  `json:"recommendedHost"`
	AccessibleURLs        []string                `json:"accessibleUrls"`
	LocalDebugURL         string                  `json:"localDebugUrl,omitempty"`
	Addresses             []InterfaceAddress      `json:"addresses"`
	Socks5                Socks5NetworkInfo       `json:"socks5"`
	TunnelTLS             *TunnelTLSNetworkInfo   `json:"tunnelTls,omitempty"`
	Firewall              FirewallReport          `json:"firewall"`
	ProxyInterference     ProxyInterferenceReport `json:"proxyInterference"`
	InContainer           bool                    `json:"inContainer"`
	CheckedAt             time.Time               `json:"checkedAt"`
	DurationMs            int64                   `json:"durationMs"`
}

// DiagnosticCheckItem is a single step result within FullDiagnosticReport.
type DiagnosticCheckItem struct {
	ID         string `json:"id"`
	Category   string `json:"category"` // "listen" | "network" | "firewall" | "interference" | "self_probe" | "external" | "outbound"
	Name       string `json:"name"`
	Status     string `json:"status"` // "pass" | "warn" | "fail" | "skip"
	LatencyMs  int64  `json:"latencyMs,omitempty"`
	Summary    string `json:"summary"`
	Detail     string `json:"detail,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

// FullDiagnosticReport contains the complete end-to-end server network diagnostic checklist.
type FullDiagnosticReport struct {
	Summary       NetworkSummary        `json:"summary"`
	TargetURL     string                `json:"targetUrl,omitempty"`
	OverallStatus string                `json:"overallStatus"` // "pass" | "warn" | "fail"
	PassCount     int                   `json:"passCount"`
	WarnCount     int                   `json:"warnCount"`
	FailCount     int                   `json:"failCount"`
	Checks        []DiagnosticCheckItem `json:"checks"`
	CheckedAt     time.Time             `json:"checkedAt"`
	DurationMs    int64                 `json:"durationMs"`
}

// PhoneProbeHit records a single client phone's HTTP and WebSocket probe result.
type PhoneProbeHit struct {
	ClientIP      string    `json:"clientIp"`
	UserAgent     string    `json:"userAgent,omitempty"`
	HTTPOk        bool      `json:"httpOk"`
	HTTPLatencyMs int64     `json:"httpLatencyMs,omitempty"`
	WSOk          bool      `json:"wsOk"`
	WSLatencyMs   int64     `json:"wsLatencyMs,omitempty"`
	LastSeenAt    time.Time `json:"lastSeenAt"`
}

// PhoneProbeSession represents a short-lived QR quick-test session.
type PhoneProbeSession struct {
	ProbeID      string          `json:"probeId"`
	TargetURL    string          `json:"targetUrl"`
	CheckPageURL string          `json:"checkPageUrl"`
	CreatedAt    time.Time       `json:"createdAt"`
	ExpiresAt    time.Time       `json:"expiresAt"`
	Hits         []PhoneProbeHit `json:"hits"`
}

// SummaryOptions configures CollectQuickSummary.
type SummaryOptions struct {
	RawHTTPAddr       string
	BoundHTTPAddr     string
	ExternalURL       string
	Socks5Enabled     bool
	Socks5UnifiedAddr string
	Socks5BoundAddr   string
	Socks5PublicHost  string
	Socks5PortPoolMin int
	Socks5PortPoolMax int
	TunnelTLSAddr     string
	ExePath           string
}

// DiagnosticOptions configures RunFullDiagnostics.
type DiagnosticOptions struct {
	SummaryOptions
	TargetURL        string
	SelfProbeBaseURL string // Optional override used by tests
	GitHubRepo       string
	GitHubAPIBase    string
	GitHubToken      string
	SkipOutbound     bool // Optional test flag
}

// winProxySnapshot captures WinINET registry proxy settings collected alongside firewall data.
type winProxySnapshot struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Bypass  string `json:"bypass"`
}
