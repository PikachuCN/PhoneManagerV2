package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
)

func loginAs(t *testing.T, h http.Handler, username, password string) map[string]string {
	t.Helper()
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("login %s failed: status=%d body=%s", username, rec.Code, rec.Body.String())
	}
	tok := env["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + tok}
}

func TestPublicNetworkProbesAndNetCheckPage(t *testing.T) {
	h, _ := setupTestRouter(t)

	// 1. GET /api/v1/system/ping without auth
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:5000/api/v1/system/ping", nil)
	req.Header.Set("X-Forwarded-For", "192.168.1.99")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal ping: %v", err)
	}
	if env["code"].(float64) != 0 {
		t.Fatalf("expected code=0, got %+v", env)
	}
	data := env["data"].(map[string]any)
	if data["pong"] != true || data["service"] != "PhoneManager v2" || data["scheme"] != "https" || data["viaReverseProxy"] != true {
		t.Fatalf("unexpected ping payload: %+v", data)
	}
	// Ensure zero sensitive fields leaked
	bodyStr := rec.Body.String()
	for _, forbidden := range []string{"firewall", "addresses", "jwt", "secret", "password", "exePath"} {
		if strings.Contains(strings.ToLower(bodyStr), strings.ToLower(forbidden)) {
			t.Fatalf("public ping must not expose sensitive key %q: %s", forbidden, bodyStr)
		}
	}

	// 2. GET /net-check without auth (must NOT hit SPA index fallback)
	pageReq := httptest.NewRequest(http.MethodGet, "/net-check?probe=abc123", nil)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK {
		t.Fatalf("expected /net-check 200, got %d", pageRec.Code)
	}
	html := pageRec.Body.String()
	if !strings.Contains(html, "/api/v1/system/ping") || !strings.Contains(html, "/api/v1/system/ws-probe") {
		t.Fatalf("expected standalone diagnostic HTML page, got: %s", html[:min(200, len(html))])
	}

	// 3. Real WebSocket /api/v1/system/ws-probe handshake & echo
	ts := httptest.NewServer(h)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/system/ws-probe"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws-probe dial failed: %v", err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var hello map[string]any
	if err := conn.ReadJSON(&hello); err != nil {
		t.Fatalf("read hello failed: %v", err)
	}
	if hello["ok"] != true || hello["service"] != "PhoneManager v2" {
		t.Fatalf("unexpected ws hello: %+v", hello)
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping-check")); err != nil {
		t.Fatalf("write echo failed: %v", err)
	}
	var echoResp map[string]any
	if err := conn.ReadJSON(&echoResp); err != nil {
		t.Fatalf("read echo failed: %v", err)
	}
	if echoResp["ok"] != true || echoResp["echo"] != "ping-check" {
		t.Fatalf("unexpected ws echo: %+v", echoResp)
	}
}

func TestPhoneProbeEndToEndFlow(t *testing.T) {
	h, _ := setupTestRouter(t)
	ts := httptest.NewServer(h)
	defer ts.Close()

	// Unauthenticated create must fail with 401
	rec, _ := doJSON(t, h, http.MethodPost, "/api/v1/system/phone-probe", map[string]string{
		"targetUrl": "http://192.168.1.20:5000",
	}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated phone-probe create, got %d", rec.Code)
	}

	adminHdr := loginAs(t, h, "admin", "admin123")

	// Create session
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/system/phone-probe", map[string]string{
		"targetUrl": ts.URL,
	}, adminHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("create phone probe failed: %d %s", rec.Code, rec.Body.String())
	}
	sess := env["data"].(map[string]any)
	probeID := sess["probeId"].(string)
	if probeID == "" || !strings.Contains(sess["checkPageUrl"].(string), "/net-check?probe="+probeID) {
		t.Fatalf("unexpected probe session: %+v", sess)
	}

	// Simulate phone browser hitting /ping?probe=<id> then /ws-probe?probe=<id>&httpMs=12
	pingResp, err := http.Get(ts.URL + "/api/v1/system/ping?probe=" + probeID)
	if err != nil || pingResp.StatusCode != http.StatusOK {
		t.Fatalf("phone ping failed: err=%v resp=%v", err, pingResp)
	}
	_ = pingResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/system/ws-probe?probe=" + probeID + "&httpMs=12"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("phone ws-probe failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var hello map[string]any
	_ = conn.ReadJSON(&hello)
	_ = conn.WriteJSON(map[string]any{"type": "metrics", "httpMs": 12, "wsMs": 18})
	var echo map[string]any
	_ = conn.ReadJSON(&echo)
	_ = conn.Close()

	// Admin polls probe session and sees phone hit with both HTTP & WS latencies
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/system/phone-probe/"+probeID, nil, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("get phone probe failed: %d %s", rec.Code, rec.Body.String())
	}
	polled := env["data"].(map[string]any)
	hits := polled["hits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %+v", polled)
	}
	hit := hits[0].(map[string]any)
	if hit["httpOk"] != true || hit["wsOk"] != true || hit["httpLatencyMs"].(float64) != 12 || hit["wsLatencyMs"].(float64) != 18 {
		t.Fatalf("unexpected hit metrics: %+v", hit)
	}

	// Non-existent probeId -> 404
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/system/phone-probe/does-not-exist", nil, adminHdr)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown probeId, got %d", rec.Code)
	}
}

func TestNetworkDiagnosticsRBACAndFirewallGuard(t *testing.T) {
	h, st := setupTestRouter(t)

	// Unauthenticated requests blocked
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/system/network-summary"},
		{http.MethodPost, "/api/v1/system/network-diagnostics"},
		{http.MethodPost, "/api/v1/system/firewall/allow"},
	} {
		rec, _ := doJSON(t, h, tc.method, tc.path, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Create a restricted user with ONLY device:usb:provision (NO config:manage, NO server:view)
	hash, _ := auth.HashPassword("prov123456")
	role := model.SysRole{Code: "provisioner_test", Name: "配机专员", DataScope: "all", Status: 1}
	st.DB.Create(&role)
	st.DB.Create(&model.SysRolePermission{RoleID: role.ID, PermissionCode: "device:usb:provision"})
	user := model.SysUser{Username: "prov_user", PasswordHash: hash, Status: 1}
	st.DB.Create(&user)
	st.DB.Create(&model.SysUserRole{UserID: user.ID, RoleID: role.ID})

	provHdr := loginAs(t, h, "prov_user", "prov123456")

	// Provisioner CAN access network-summary
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/system/network-summary", nil, provHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("provisioner should access network-summary, got %d %s", rec.Code, rec.Body.String())
	}
	summary := env["data"].(map[string]any)
	localDebugURL, _ := summary["localDebugUrl"].(string)
	if localDebugURL != "http://localhost:5000" {
		t.Fatalf("expected localDebugUrl=http://localhost:5000 when binding all interfaces, got %q", localDebugURL)
	}
	if recURL, _ := summary["recommendedUrl"].(string); recURL != "" && netdiag.IsLoopbackHost(recURL) {
		t.Fatalf("network-summary recommendedUrl must never be loopback: %q", recURL)
	}
	if recHost, _ := summary["recommendedHost"].(string); recHost != "" && netdiag.IsLoopbackHost(recHost) {
		t.Fatalf("network-summary recommendedHost must never be loopback: %q", recHost)
	}
	accessible, ok := summary["accessibleUrls"].([]any)
	if !ok {
		t.Fatalf("expected accessibleUrls array, got %T", summary["accessibleUrls"])
	}
	for _, u := range accessible {
		if netdiag.IsLoopbackHost(u.(string)) {
			t.Fatalf("network-summary must never list loopback in accessibleUrls: %v", accessible)
		}
	}

	// Provisioner CANNOT call firewall/allow (requires config:manage)
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/system/firewall/allow", nil, provHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("provisioner must receive 403 on firewall/allow, got %d", rec.Code)
	}

	// Admin calling firewall/allow with unrelated port 3389 must be rejected with 400
	adminHdr := loginAs(t, h, "admin", "admin123")
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/system/firewall/allow", map[string]any{
		"ports": []int{3389},
	}, adminHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unrelated port 3389, got %d %s", rec.Code, rec.Body.String())
	}

	// Admin calling network-diagnostics with loopback targetUrl gets structured fail report
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/system/network-diagnostics", map[string]any{
		"targetUrl": "http://localhost:5000",
	}, adminHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("network-diagnostics failed: %d %s", rec.Code, rec.Body.String())
	}
	diagData := env["data"].(map[string]any)
	if diagData["overallStatus"] != "fail" {
		t.Fatalf("expected overallStatus=fail for localhost targetUrl, got %+v", diagData["overallStatus"])
	}
}

func TestExternalBaseURLAndSocks5AvoidLoopback(t *testing.T) {
	if netdiag.BestNonLoopbackHost() == "" {
		t.Skip("host has no non-loopback network interface")
	}
	h, _ := setupTestRouter(t)
	adminHdr := loginAs(t, h, "admin", "admin123")

	// 1. Enterprise QR request arriving via Host: localhost:5000 with empty serverUrl
	req := httptest.NewRequest(http.MethodPost, "http://localhost:5000/api/v1/enrollment-tokens/enterprise-qr",
		strings.NewReader(`{"enrollmentToken":"PM-DEFAULT-ENROLL-2026"}`))
	req.Host = "localhost:5000"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminHdr["Authorization"])
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("enterprise-qr failed: %d %s", rec.Code, rec.Body.String())
	}
	var env map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	qrData := env["data"].(map[string]any)
	serverURL := qrData["serverUrl"].(string)
	if netdiag.IsLoopbackHost(serverURL) {
		t.Fatalf("expected enterprise-qr serverUrl to substitute localhost with LAN IP, got %q", serverURL)
	}
	if !strings.HasSuffix(serverURL, ":5000") {
		t.Fatalf("expected port :5000 preserved in substituted serverUrl, got %q", serverURL)
	}

	// 2. Proxy overview resolves non-loopback publicHost when cfg.Socks5.PublicHost is empty
	rec2, env2 := doJSON(t, h, http.MethodGet, "/api/v1/proxy/overview", nil, adminHdr)
	if rec2.Code != http.StatusOK {
		t.Fatalf("proxy overview failed: %d %s", rec2.Code, rec2.Body.String())
	}
	pubHost, _ := env2["data"].(map[string]any)["publicHost"].(string)
	if pubHost == "" || netdiag.IsLoopbackHost(pubHost) {
		t.Fatalf("expected non-loopback publicHost in proxy overview, got %q", pubHost)
	}
}
