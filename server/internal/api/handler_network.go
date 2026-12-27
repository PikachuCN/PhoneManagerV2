package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
)

var wsProbeUpgrader = websocket.Upgrader{
	ReadBufferSize:  2048,
	WriteBufferSize: 2048,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func (s *Server) buildSummaryOptions() netdiag.SummaryOptions {
	socksBound := ""
	if s.socksSrv != nil {
		socksBound = s.socksSrv.Addr()
	}
	return netdiag.SummaryOptions{
		RawHTTPAddr:       s.cfg.Server.HttpAddr,
		BoundHTTPAddr:     s.boundHTTPAddr,
		ExternalURL:       s.cfg.Server.ExternalURL,
		Socks5Enabled:     s.cfg.Socks5.Enabled,
		Socks5UnifiedAddr: s.cfg.Socks5.UnifiedAddr,
		Socks5BoundAddr:   socksBound,
		Socks5PublicHost:  s.cfg.Socks5.PublicHost,
		Socks5PortPoolMin: s.cfg.Socks5.PortPoolMin,
		Socks5PortPoolMax: s.cfg.Socks5.PortPoolMax,
		TunnelTLSAddr:     s.cfg.Server.TunnelTLSAddr,
	}
}

func (s *Server) effectiveSocks5Host(c *gin.Context) string {
	host := strings.TrimSpace(s.cfg.Socks5.PublicHost)
	if host != "" && !netdiag.IsLoopbackHost(host) {
		return host
	}
	if lanIP := netdiag.BestNonLoopbackHost(); lanIP != "" {
		return lanIP
	}
	if ext := strings.TrimSpace(s.cfg.Server.ExternalURL); ext != "" && !netdiag.IsLoopbackHost(ext) {
		if h := netdiag.ExtractHost(ext); h != "" && !netdiag.IsLoopbackHost(h) {
			return h
		}
	}
	if c != nil {
		reqHost := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
		if reqHost == "" {
			reqHost = strings.TrimSpace(c.Request.Host)
		}
		if h := netdiag.ExtractHost(reqHost); h != "" && !netdiag.IsLoopbackHost(h) {
			return h
		}
	}
	return host
}

// ======================== Public Lightweight Connectivity Probes ========================

// handleSystemPing is a zero-auth, zero-sensitive-data HTTP reachability probe.
func (s *Server) handleSystemPing(c *gin.Context) {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(c.Request.Host)
	}
	viaProxy := c.GetHeader("X-Forwarded-For") != "" ||
		c.GetHeader("X-Real-IP") != "" ||
		c.GetHeader("X-Forwarded-Proto") != "" ||
		c.GetHeader("X-Forwarded-Host") != "" ||
		c.GetHeader("Forwarded") != "" ||
		c.GetHeader("CF-Connecting-IP") != ""

	clientIP := c.ClientIP()
	if probeID := strings.TrimSpace(c.Query("probe")); probeID != "" && s.phoneProbes != nil {
		httpMs, _ := strconv.ParseInt(strings.TrimSpace(c.Query("httpMs")), 10, 64)
		if httpMs < 0 || httpMs > 60000 {
			httpMs = 0
		}
		s.phoneProbes.RecordHTTP(probeID, clientIP, c.Request.UserAgent(), httpMs)
	}

	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{
		"pong":            true,
		"service":         "PhoneManager v2",
		"version":         s.buildInfo.Version,
		"serverTime":      time.Now().UTC().Format(time.RFC3339),
		"clientIp":        clientIP,
		"host":            host,
		"scheme":          scheme,
		"viaReverseProxy": viaProxy,
	})
}

// handleSystemWSProbe is a zero-auth, bounded-lifetime (<=15s) WebSocket handshake & echo probe.
func (s *Server) handleSystemWSProbe(c *gin.Context) {
	clientIP := c.ClientIP()
	userAgent := c.Request.UserAgent()
	probeID := strings.TrimSpace(c.Query("probe"))
	httpMs, _ := strconv.ParseInt(strings.TrimSpace(c.Query("httpMs")), 10, 64)
	if httpMs < 0 || httpMs > 60000 {
		httpMs = 0
	}

	conn, err := wsProbeUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	if probeID != "" && s.phoneProbes != nil {
		s.phoneProbes.RecordWS(probeID, clientIP, userAgent, httpMs, 0)
	}

	deadline := time.Now().Add(15 * time.Second)
	conn.SetReadLimit(4096)
	_ = conn.SetReadDeadline(deadline)

	hello := map[string]any{
		"ok":         true,
		"service":    "PhoneManager v2",
		"version":    s.buildInfo.Version,
		"clientIp":   clientIP,
		"serverTime": time.Now().UTC().Format(time.RFC3339),
	}
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := conn.WriteJSON(hello); err != nil {
		return
	}

	for {
		if !time.Now().Before(deadline) {
			return
		}
		msgType, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType != websocket.TextMessage {
			continue
		}

		// Optionally capture client-measured latency metrics from /net-check page
		if probeID != "" && s.phoneProbes != nil && len(payload) > 0 && payload[0] == '{' {
			var metrics struct {
				Type   string `json:"type"`
				HTTPMs int64  `json:"httpMs"`
				WSMs   int64  `json:"wsMs"`
			}
			if json.Unmarshal(payload, &metrics) == nil && metrics.Type == "metrics" {
				hm := metrics.HTTPMs
				wm := metrics.WSMs
				if hm < 0 || hm > 60000 {
					hm = 0
				}
				if wm < 0 || wm > 60000 {
					wm = 0
				}
				s.phoneProbes.RecordWS(probeID, clientIP, userAgent, hm, wm)
			}
		}

		writeDeadline := time.Now().Add(3 * time.Second)
		if writeDeadline.After(deadline) {
			writeDeadline = deadline
		}
		_ = conn.SetWriteDeadline(writeDeadline)
		if err := conn.WriteJSON(map[string]any{
			"ok":         true,
			"echo":       string(payload),
			"serverTime": time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			return
		}
	}
}

// handleNetCheckPage serves the standalone mobile-friendly HTML connectivity self-test page.
func (s *Server) handleNetCheckPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(netdiag.RenderPhoneCheckHTML(c.Query("probe"))))
}

// ======================== Authenticated Network Diagnostics & Firewall APIs ========================

func (s *Server) handleNetworkSummary(c *gin.Context) {
	summary := netdiag.CollectQuickSummary(c.Request.Context(), s.buildSummaryOptions())
	OK(c, summary)
}

func (s *Server) handleNetworkDiagnostics(c *gin.Context) {
	var req struct {
		TargetURL string `json:"targetUrl"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "诊断参数格式错误")
		return
	}

	opts := netdiag.DiagnosticOptions{
		SummaryOptions: s.buildSummaryOptions(),
		TargetURL:      strings.TrimSpace(req.TargetURL),
		GitHubRepo:     s.cfg.GitHub.Repo,
		GitHubAPIBase:  s.cfg.GitHub.APIBase,
		GitHubToken:    s.cfg.GitHub.Token,
	}
	report := netdiag.RunFullDiagnostics(c.Request.Context(), opts)
	OK(c, report)
}

func (s *Server) handleFirewallAllow(c *gin.Context) {
	var req struct {
		Ports []int `json:"ports"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "防火墙放行参数格式错误")
		return
	}

	summaryOpts := s.buildSummaryOptions()
	defaultTargets := netdiag.BuildTargetPorts(summaryOpts)
	allowedMap := make(map[int]netdiag.PortTarget, len(defaultTargets))
	for _, t := range defaultTargets {
		allowedMap[t.Port] = t
	}

	targets := defaultTargets
	if len(req.Ports) > 0 {
		selected := make([]netdiag.PortTarget, 0, len(req.Ports))
		seen := make(map[int]struct{}, len(req.Ports))
		for _, p := range req.Ports {
			if p <= 0 || p > 65535 {
				BadRequest(c, fmt.Sprintf("无效端口号: %d", p))
				return
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			if t, ok := allowedMap[p]; ok {
				selected = append(selected, t)
			} else if s.cfg.Socks5.Enabled && p >= s.cfg.Socks5.PortPoolMin && p <= s.cfg.Socks5.PortPoolMax {
				selected = append(selected, netdiag.PortTarget{
					Port:        p,
					Protocol:    "tcp",
					ServiceName: "SOCKS5 单机专属端口",
					Required:    false,
				})
			} else {
				BadRequest(c, fmt.Sprintf("端口 %d 不属于当前 PhoneManager 服务配置端口，拒绝自动修改防火墙", p))
				return
			}
		}
		if len(selected) > 0 {
			targets = selected
		}
	}

	result := netdiag.ApplyFirewallAllow(c.Request.Context(), targets, "")
	OK(c, result)
}

func (s *Server) handleCreatePhoneProbe(c *gin.Context) {
	var req struct {
		TargetURL string `json:"targetUrl"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "参数格式错误")
		return
	}

	targetURL := strings.TrimRight(strings.TrimSpace(req.TargetURL), "/")
	if targetURL == "" {
		summary := netdiag.CollectQuickSummary(c.Request.Context(), s.buildSummaryOptions())
		targetURL = summary.RecommendedURL
		if targetURL == "" {
			targetURL = externalBaseURL(c, s.cfg.Server.ExternalURL)
		}
	}

	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		BadRequest(c, "请输入有效的目标访问地址（需包含 http:// 或 https://）")
		return
	}

	sess := s.phoneProbes.Create(targetURL)
	OK(c, sess)
}

func (s *Server) handleGetPhoneProbe(c *gin.Context) {
	probeID := strings.TrimSpace(c.Param("probeId"))
	if probeID == "" || s.phoneProbes == nil {
		NotFound(c, "手机快测会话不存在或已过期")
		return
	}
	sess, ok := s.phoneProbes.Get(probeID)
	if !ok {
		NotFound(c, "手机快测会话不存在或已过期")
		return
	}
	OK(c, sess)
}
