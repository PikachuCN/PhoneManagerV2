package netdiag

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAnalyzeListenAddrAndNormalize(t *testing.T) {
	if got := NormalizeListenAddr("5000", ":5000"); got != ":5000" {
		t.Fatalf("expected :5000, got %q", got)
	}
	if got := NormalizeListenAddr("", ":5000"); got != ":5000" {
		t.Fatalf("expected fallback :5000, got %q", got)
	}

	cases := []struct {
		raw        string
		bound      string
		bindsAll   bool
		isLoopback bool
		dualStack  bool
		wantPort   int
	}{
		{":5000", "[::]:5000", true, false, true, 5000},
		{"0.0.0.0:5000", "0.0.0.0:5000", true, false, false, 5000},
		{"[::]:5000", "[::]:5000", true, false, true, 5000},
		{"127.0.0.1:5000", "127.0.0.1:5000", false, true, false, 5000},
		{"localhost:5000", "127.0.0.1:5000", false, true, false, 5000},
		{"[::1]:8080", "[::1]:8080", false, true, false, 8080},
		{"192.168.1.10:5000", "192.168.1.10:5000", false, false, false, 5000},
	}

	for _, tc := range cases {
		got := AnalyzeListenAddr(tc.raw, tc.bound, 5000)
		if got.BindsAll != tc.bindsAll || got.IsLoopback != tc.isLoopback || got.DualStack != tc.dualStack || got.Port != tc.wantPort {
			t.Errorf("AnalyzeListenAddr(%q, %q) = %+v, want bindsAll=%v isLoopback=%v dualStack=%v port=%d",
				tc.raw, tc.bound, got, tc.bindsAll, tc.isLoopback, tc.dualStack, tc.wantPort)
		}
		if tc.isLoopback && got.Warning == "" {
			t.Errorf("expected loopback warning for %q", tc.raw)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	yes := []string{
		"localhost", "LOCALHOST", "localhost:5000", "http://localhost:5000",
		"https://sub.localhost:8443/path", "127.0.0.1", "127.0.0.1:5000",
		"http://127.0.1.1:5000", "::1", "[::1]:5000", "http://[::1]:5000",
	}
	for _, s := range yes {
		if !IsLoopbackHost(s) {
			t.Errorf("expected IsLoopbackHost(%q) = true", s)
		}
	}

	no := []string{
		"", "192.168.1.10", "http://192.168.1.10:5000", "https://pm.example.com",
		"10.0.0.5:5000", "1.1.1.1", "fe80::1",
	}
	for _, s := range no {
		if IsLoopbackHost(s) {
			t.Errorf("expected IsLoopbackHost(%q) = false", s)
		}
	}
}

func TestBuildInterfaceAddressesAndRecommendations(t *testing.T) {
	inputs := []RawInterfaceInput{
		{Name: "Loopback", Addrs: []string{"127.0.0.1/8", "::1/128"}},
		{Name: "vEthernet (WSL)", MAC: "00:15:5d:aa:bb:cc", Addrs: []string{"172.24.128.1/20"}},
		{Name: "docker0", MAC: "02:42:ac:11:00:01", Addrs: []string{"172.17.0.1/16"}},
		{Name: "MihomoTurbo", Addrs: []string{"198.18.0.1/16"}},
		{Name: "ZeroTier One [abcd]", Addrs: []string{"10.147.20.5/24"}},
		{Name: "Ethernet", MAC: "a4:bb:6d:11:22:33", Addrs: []string{"10.0.0.12/24", "169.254.1.9/16", "fe80::1/64"}},
		{Name: "WLAN", MAC: "d8:3b:bf:44:55:66", Addrs: []string{"192.168.31.88/24"}},
		{Name: "VMware Custom", MAC: "00:50:56:c0:00:08", Addrs: []string{"192.168.200.1/24"}},
	}

	addrs := BuildInterfaceAddresses(inputs, 5000, "http", "192.168.31.88")
	if len(addrs) == 0 {
		t.Fatal("expected discovered addresses")
	}

	// Verify no loopback or link-local leaked in
	for _, a := range addrs {
		if IsLoopbackHost(a.IP) || strings.HasPrefix(a.IP, "169.254.") || strings.HasPrefix(a.IP, "fe80:") {
			t.Fatalf("unexpected loopback/link-local address included: %+v", a)
		}
	}

	// Top address must be primary physical LAN WLAN
	if addrs[0].IP != "192.168.31.88" || addrs[0].Category != "physical_lan" || !addrs[0].PrimaryRoute || !addrs[0].Recommended {
		t.Fatalf("expected primary WLAN physical_lan first, got %+v", addrs[0])
	}

	catByIP := make(map[string]InterfaceAddress)
	for _, a := range addrs {
		catByIP[a.IP] = a
	}
	if catByIP["172.24.128.1"].Category != "virtual" || catByIP["172.24.128.1"].VirtualVendor != "WSL" {
		t.Errorf("expected WSL virtual categorization, got %+v", catByIP["172.24.128.1"])
	}
	if catByIP["172.17.0.1"].Category != "virtual" || catByIP["172.17.0.1"].VirtualVendor != "Docker/容器" {
		t.Errorf("expected Docker virtual categorization, got %+v", catByIP["172.17.0.1"])
	}
	if catByIP["192.168.200.1"].Category != "virtual" || catByIP["192.168.200.1"].VirtualVendor != "VMware" {
		t.Errorf("expected VMware MAC OUI virtual categorization, got %+v", catByIP["192.168.200.1"])
	}
	if catByIP["198.18.0.1"].Category != "vpn_tunnel" {
		t.Errorf("expected Mihomo vpn_tunnel categorization, got %+v", catByIP["198.18.0.1"])
	}
	if catByIP["10.147.20.5"].Category != "vpn_tunnel" || catByIP["10.147.20.5"].VirtualVendor != "ZeroTier" {
		t.Errorf("expected ZeroTier vpn_tunnel categorization, got %+v", catByIP["10.147.20.5"])
	}

	// SelectRecommendations MUST ignore localhost ExternalURL
	recURL, recHost, accessible := SelectRecommendations(addrs, "http://localhost:5000")
	if recURL != "http://192.168.31.88:5000" || recHost != "192.168.31.88" {
		t.Fatalf("expected LAN recommendation when externalUrl is localhost, got url=%q host=%q", recURL, recHost)
	}
	for _, u := range accessible {
		if IsLoopbackHost(u) {
			t.Fatalf("accessibleUrls must never include loopback: %v", accessible)
		}
	}

	// Non-loopback ExternalURL comes first
	recURL2, _, accessible2 := SelectRecommendations(addrs, "https://pm.example.com/")
	if recURL2 != "https://pm.example.com" || accessible2[0] != "https://pm.example.com" {
		t.Fatalf("expected non-loopback ExternalURL first, got url=%q accessible=%v", recURL2, accessible2)
	}

	// Verify ClassifyInterface Fake-IP TUN fallback when name is generic
	cat, vendor := ClassifyInterface("tun-unknown", "", netip.MustParseAddr("198.18.0.2"))
	if cat != "vpn_tunnel" || vendor == "" {
		t.Errorf("expected vpn_tunnel for 198.18.0.2, got cat=%q vendor=%q", cat, vendor)
	}
}

func TestCollectQuickSummaryLocalDebugURL(t *testing.T) {
	// 1. BindsAll (":15080" / "[::]:15080"): LocalDebugURL must be http://localhost:15080,
	// while RecommendedURL, RecommendedHost, AccessibleURLs, and Addresses remain strictly non-loopback.
	allSummary := CollectQuickSummary(context.Background(), SummaryOptions{
		RawHTTPAddr:   ":15080",
		BoundHTTPAddr: "[::]:15080",
		ExternalURL:   "http://localhost:15080",
	})
	if allSummary.LocalDebugURL != "http://localhost:15080" {
		t.Fatalf("expected LocalDebugURL=http://localhost:15080 when binding all interfaces, got %q", allSummary.LocalDebugURL)
	}
	if !allSummary.ExternalURLIsLoopback {
		t.Fatalf("expected ExternalURLIsLoopback=true for localhost ExternalURL")
	}
	if allSummary.RecommendedURL != "" && IsLoopbackHost(allSummary.RecommendedURL) {
		t.Fatalf("RecommendedURL must never be loopback, got %q", allSummary.RecommendedURL)
	}
	if allSummary.RecommendedHost != "" && IsLoopbackHost(allSummary.RecommendedHost) {
		t.Fatalf("RecommendedHost must never be loopback, got %q", allSummary.RecommendedHost)
	}
	for _, u := range allSummary.AccessibleURLs {
		if IsLoopbackHost(u) {
			t.Fatalf("AccessibleURLs must never include loopback: %v", allSummary.AccessibleURLs)
		}
	}
	for _, a := range allSummary.Addresses {
		if IsLoopbackHost(a.IP) || IsLoopbackHost(a.URL) {
			t.Fatalf("Addresses must never include loopback: %+v", a)
		}
	}
	rawJSON, err := json.Marshal(allSummary)
	if err != nil {
		t.Fatalf("marshal NetworkSummary failed: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"localDebugUrl":"http://localhost:15080"`) {
		t.Fatalf("expected localDebugUrl JSON field, got %s", string(rawJSON))
	}

	// 2. Loopback-only binding still preserves LocalDebugURL while keeping phone-facing fields non-loopback.
	loopSummary := CollectQuickSummary(context.Background(), SummaryOptions{
		RawHTTPAddr:   "127.0.0.1:15081",
		BoundHTTPAddr: "127.0.0.1:15081",
	})
	if loopSummary.LocalDebugURL != "http://localhost:15081" {
		t.Fatalf("expected LocalDebugURL=http://localhost:15081 for loopback bind, got %q", loopSummary.LocalDebugURL)
	}
	if loopSummary.RecommendedURL != "" && IsLoopbackHost(loopSummary.RecommendedURL) {
		t.Fatalf("RecommendedURL must never be loopback, got %q", loopSummary.RecommendedURL)
	}
	for _, u := range loopSummary.AccessibleURLs {
		if IsLoopbackHost(u) {
			t.Fatalf("AccessibleURLs must never include loopback: %v", loopSummary.AccessibleURLs)
		}
	}

	// 3. Specific non-loopback interface binding omits LocalDebugURL.
	specificSummary := CollectQuickSummary(context.Background(), SummaryOptions{
		RawHTTPAddr:   "192.168.1.10:15082",
		BoundHTTPAddr: "192.168.1.10:15082",
	})
	if specificSummary.LocalDebugURL != "" {
		t.Fatalf("expected empty LocalDebugURL when bound to a specific non-loopback IP, got %q", specificSummary.LocalDebugURL)
	}
	specificJSON, err := json.Marshal(specificSummary)
	if err != nil {
		t.Fatalf("marshal specific NetworkSummary failed: %v", err)
	}
	if strings.Contains(string(specificJSON), `"localDebugUrl"`) {
		t.Fatalf("expected localDebugUrl omitted when empty, got %s", string(specificJSON))
	}
}

func TestMatchPortSpec(t *testing.T) {
	if !MatchPortSpec("*", 5000) || !MatchPortSpec("5000", 5000) || !MatchPortSpec("80,443,5000-5010", 5005) {
		t.Fatal("expected port matches to return true")
	}
	if MatchPortSpec("80,443,5001-5010", 5000) || MatchPortSpec("1080", 5000) {
		t.Fatal("expected non-matching ports to return false")
	}
}

func TestEvaluateWindowsFirewallJSON(t *testing.T) {
	targets := []PortTarget{
		{Port: 5000, Protocol: "tcp", ServiceName: "HTTP", Required: true},
		{Port: 1080, Protocol: "tcp", ServiceName: "SOCKS5", Required: false},
	}
	exe := `C:\Program Files\PhoneManager\phonemanager.exe`

	t.Run("allowed_and_single_object_rules", func(t *testing.T) {
		// PowerShell 5.1 emits single object instead of array when count == 1
		raw := []byte(`{
			"isAdmin": true,
			"activeMask": 2,
			"profiles": {"bit": 2, "active": true, "enabled": true, "defaultInboundBlock": true, "blockAllInbound": false},
			"rules": {"name": "PM-Allow-All", "action": 1, "profiles": 6, "protocol": 6, "localPorts": "1080,5000-5010", "remoteAddresses": "*", "app": ""},
			"proxy": {"enabled": false, "server": "", "bypass": ""}
		}`)
		rep, _, err := EvaluateWindowsFirewallJSON(raw, exe, targets)
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		if rep.OverallStatus != "ok" || !rep.Active || !rep.CanAutoAllow || rep.ExeBlocked || rep.PublicProfileRisk {
			t.Fatalf("unexpected report: %+v", rep)
		}
		if rep.Ports[0].Status != "allowed" || rep.Ports[1].Status != "allowed" {
			t.Fatalf("expected both ports allowed, got %+v", rep.Ports)
		}
	})

	t.Run("hidden_exe_block_overrides_allow", func(t *testing.T) {
		raw := []byte(`{
			"isAdmin": false,
			"activeMask": 4,
			"profiles": [
				{"bit": 2, "active": false, "enabled": true, "defaultInboundBlock": true, "blockAllInbound": false},
				{"bit": 4, "active": true, "enabled": true, "defaultInboundBlock": true, "blockAllInbound": false}
			],
			"rules": [
				{"name": "Allow-5000", "action": 1, "profiles": 7, "protocol": 6, "localPorts": "5000", "remoteAddresses": "*", "app": ""},
				{"name": "phonemanager.exe", "action": 0, "profiles": 4, "protocol": 6, "localPorts": "*", "remoteAddresses": "*", "app": "c:\\program files\\phonemanager\\phonemanager.exe"}
			],
			"proxy": {"enabled": true, "server": "127.0.0.1:7890", "bypass": "localhost"}
		}`)
		rep, proxySnap, err := EvaluateWindowsFirewallJSON(raw, exe, targets)
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		if !rep.ExeBlocked || !rep.PublicProfileRisk || rep.OverallStatus != "blocked" || rep.CanAutoAllow {
			t.Fatalf("expected exeBlocked + publicProfileRisk + blocked, got %+v", rep)
		}
		if rep.Ports[0].Status != "blocked" {
			t.Fatalf("expected port 5000 blocked by exe block rule, got %+v", rep.Ports[0])
		}
		if len(rep.FixCommands) < 2 {
			t.Fatalf("expected port fix command + public profile fix command, got %+v", rep.FixCommands)
		}
		if proxySnap == nil || !proxySnap.Enabled || proxySnap.Server != "127.0.0.1:7890" {
			t.Fatalf("expected win proxy snapshot parsed, got %+v", proxySnap)
		}
	})

	t.Run("public_profile_not_allowed", func(t *testing.T) {
		raw := []byte(`{
			"isAdmin": false,
			"activeMask": 4,
			"profiles": [{"bit": 4, "active": true, "enabled": true, "defaultInboundBlock": true, "blockAllInbound": false}],
			"rules": [],
			"proxy": {"enabled": false}
		}`)
		rep, _, err := EvaluateWindowsFirewallJSON(raw, exe, targets)
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		if rep.OverallStatus != "warning" || !rep.PublicProfileRisk || rep.Ports[0].Status != "not_allowed" {
			t.Fatalf("expected warning + not_allowed, got %+v", rep)
		}
	})

	t.Run("firewall_disabled_on_active_profile", func(t *testing.T) {
		raw := []byte(`{
			"isAdmin": false,
			"activeMask": 4,
			"profiles": [{"bit": 4, "active": true, "enabled": false, "defaultInboundBlock": true, "blockAllInbound": false}],
			"rules": [],
			"proxy": {"enabled": false}
		}`)
		rep, _, err := EvaluateWindowsFirewallJSON(raw, exe, targets)
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		if rep.Active || rep.OverallStatus != "ok" || rep.Ports[0].Status != "disabled" {
			t.Fatalf("expected disabled/ok when active profile firewall is off, got %+v", rep)
		}
	})
}

func TestLinuxFirewallAndContainerParsers(t *testing.T) {
	targets := []PortTarget{
		{Port: 5000, Protocol: "tcp", ServiceName: "HTTP", Required: true},
		{Port: 1080, Protocol: "tcp", ServiceName: "SOCKS5", Required: false},
	}

	inactive := ParseUFWStatus("Status: inactive\n", true, targets)
	if inactive.Active || inactive.OverallStatus != "ok" || inactive.Ports[0].Status != "disabled" {
		t.Fatalf("unexpected ufw inactive result: %+v", inactive)
	}

	activeOut := `Status: active

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW       Anywhere
5000/tcp                   ALLOW       Anywhere
1080/tcp                   DENY        Anywhere
`
	active := ParseUFWStatus(activeOut, false, targets)
	if !active.Active || active.OverallStatus != "blocked" || active.Ports[0].Status != "allowed" || active.Ports[1].Status != "blocked" {
		t.Fatalf("unexpected ufw active result: %+v", active)
	}
	if active.CanAutoAllow || len(active.FixCommands) == 0 {
		t.Fatalf("expected non-root ufw fix command and canAutoAllow=false: %+v", active)
	}

	fwd := ParseFirewalldOutput("5000-5010/tcp 8080/udp", true, targets)
	if fwd.Ports[0].Status != "allowed" || fwd.Ports[1].Status != "not_allowed" || fwd.OverallStatus != "warning" || !fwd.CanAutoAllow {
		t.Fatalf("unexpected firewalld result: %+v", fwd)
	}

	if !ParseContainerCgroup("12:memory:/docker/abcdef123456") || !ParseContainerCgroup("0::/kubepods/burstable") || ParseContainerCgroup("0::/init.scope") {
		t.Fatal("ParseContainerCgroup mismatch")
	}

	ctRep := EvaluateContainerFirewallReport(targets)
	if !ctRep.InContainer || ctRep.OverallStatus != "warning" || ctRep.Ports[0].Status != "container_host" {
		t.Fatalf("unexpected container report: %+v", ctRep)
	}
}

func TestEvaluateProxyInterference(t *testing.T) {
	clean := EvaluateProxyInterference(nil, []InterfaceAddress{
		{InterfaceName: "WLAN", IP: "192.168.1.10", Category: "physical_lan"},
	}, &winProxySnapshot{Enabled: false})
	if clean.HasInterference || len(clean.Warnings) != 0 {
		t.Fatalf("expected no interference, got %+v", clean)
	}

	dirty := EvaluateProxyInterference(
		map[string]string{"HTTP_PROXY": "http://127.0.0.1:7890"},
		[]InterfaceAddress{
			{InterfaceName: "MihomoTurbo", IP: "198.18.0.1", Category: "vpn_tunnel", VirtualVendor: "Mihomo/Clash"},
		},
		&winProxySnapshot{Enabled: true, Server: "127.0.0.1:7897", Bypass: "localhost"},
	)
	if !dirty.HasInterference || len(dirty.Warnings) < 3 || len(dirty.ActiveVpnInterfaces) != 1 {
		t.Fatalf("expected 3 interference warnings + 1 VPN interface, got %+v", dirty)
	}
}

func TestPhoneProbeStoreLifecycle(t *testing.T) {
	store := NewPhoneProbeStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store.nowFn = func() time.Time { return now }

	sess := store.Create("http://192.168.1.10:5000/")
	if sess.ProbeID == "" || !strings.HasPrefix(sess.CheckPageURL, "http://192.168.1.10:5000/net-check?probe=") {
		t.Fatalf("unexpected probe session: %+v", sess)
	}

	if !store.RecordHTTP(sess.ProbeID, "192.168.1.50", "AndroidBrowser/1.0", 14) {
		t.Fatal("expected RecordHTTP true")
	}
	if !store.RecordWS(sess.ProbeID, "192.168.1.50", "AndroidBrowser/1.0", 14, 21) {
		t.Fatal("expected RecordWS true")
	}

	got, ok := store.Get(sess.ProbeID)
	if !ok || len(got.Hits) != 1 || !got.Hits[0].HTTPOk || !got.Hits[0].WSOk || got.Hits[0].HTTPLatencyMs != 14 || got.Hits[0].WSLatencyMs != 21 {
		t.Fatalf("unexpected recorded hit: %+v", got)
	}

	// TTL expiration
	now = now.Add(11 * time.Minute)
	if _, ok := store.Get(sess.ProbeID); ok {
		t.Fatal("expected expired probe session to be evicted")
	}

	// 64-session capacity eviction
	var firstID string
	for i := 0; i < maxProbeSessions+5; i++ {
		now = now.Add(time.Second)
		s := store.Create("http://192.168.1.10:5000")
		if i == 0 {
			firstID = s.ProbeID
		}
	}
	if _, ok := store.Get(firstID); ok {
		t.Fatal("expected oldest probe session to be evicted past capacity limit")
	}
}

func TestRunFullDiagnosticsWithLocalTestServer(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/system/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data": map[string]any{
				"pong":            true,
				"service":         "PhoneManager v2",
				"version":         "2.0.0-test",
				"clientIp":        "127.0.0.1",
				"viaReverseProxy": false,
			},
		})
	})
	mux.HandleFunc("/api/v1/system/ws-probe", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"ok": true, "service": "PhoneManager v2"})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Use non-loopback check via direct self probe and custom ws-fail target
	rep := RunFullDiagnostics(context.Background(), DiagnosticOptions{
		SummaryOptions: SummaryOptions{
			RawHTTPAddr:   ":5000",
			BoundHTTPAddr: "[::]:5000",
		},
		SelfProbeBaseURL: ts.URL,
		SkipOutbound:     true,
	})
	checkMap := make(map[string]DiagnosticCheckItem)
	for _, c := range rep.Checks {
		checkMap[c.ID] = c
	}
	if checkMap["self_http_ping"].Status != "pass" {
		t.Fatalf("expected self_http_ping pass, got %+v", checkMap["self_http_ping"])
	}
	if checkMap["self_ws_probe"].Status != "pass" {
		t.Fatalf("expected self_ws_probe pass, got %+v", checkMap["self_ws_probe"])
	}

	// Loopback external target must fail explicitly
	repLoop := RunFullDiagnostics(context.Background(), DiagnosticOptions{
		SummaryOptions: SummaryOptions{
			RawHTTPAddr:   ":5000",
			BoundHTTPAddr: "[::]:5000",
		},
		SelfProbeBaseURL: ts.URL,
		TargetURL:        "http://localhost:5000",
		SkipOutbound:     true,
	})
	foundLoopFail := false
	for _, c := range repLoop.Checks {
		if c.ID == "external_loopback" && c.Status == "fail" {
			foundLoopFail = true
		}
	}
	if !foundLoopFail {
		t.Fatalf("expected external_loopback fail for localhost targetUrl, got %+v", repLoop.Checks)
	}
}
