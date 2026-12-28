package api

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/syssettings"
	"github.com/phonemanager/phonemanager-server/internal/worker"
)

const (
	amapUpstreamWebAPI  = "https://webapi.amap.com"
	amapUpstreamFMap    = "https://fmap01.amap.com"
	amapUpstreamRestAPI = "https://restapi.amap.com"
)

func newAMapProxyClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// SetAMapProxyUpstreamResolver overrides upstream routing for /_AMapService proxy (used in tests).
func (s *Server) SetAMapProxyUpstreamResolver(fn func(proxyPath string) (upstreamBase string, allowed bool)) {
	s.amapUpstreamMu.Lock()
	s.amapUpstreamResolver = fn
	s.amapUpstreamMu.Unlock()
}

// Geocoder returns the Server's active AMap Geocoder instance (primarily for testing).
func (s *Server) Geocoder() *worker.Geocoder {
	return s.geocoder
}

// SysSettings returns the Server's active syssettings.Manager instance.
func (s *Server) SysSettings() *syssettings.Manager {
	return s.sysSettings
}

func (s *Server) effectiveExternalURL() string {
	if s.sysSettings != nil {
		return strings.TrimRight(strings.TrimSpace(s.sysSettings.GetEffective().Site.ExternalURL), "/")
	}
	if s.cfg != nil {
		return strings.TrimRight(strings.TrimSpace(s.cfg.Server.ExternalURL), "/")
	}
	return ""
}

func (s *Server) configuredSocks5PublicHost() string {
	if s.sysSettings != nil {
		return strings.TrimSpace(s.sysSettings.GetEffective().Site.Socks5PublicHost)
	}
	if s.cfg != nil {
		return strings.TrimSpace(s.cfg.Socks5.PublicHost)
	}
	return ""
}

func (s *Server) bootstrapSiteView() syssettings.BootstrapView {
	if s.sysSettings != nil {
		return s.sysSettings.GetBootstrapView()
	}
	return syssettings.BootstrapView{
		SiteName:             syssettings.DefaultSiteName,
		SiteSubtitle:         syssettings.DefaultSiteSubtitle,
		SiteFooter:           syssettings.DefaultSiteFooter,
		LoginShowApkDownload: syssettings.DefaultLoginShowApkDownload,
	}
}

func (s *Server) recommendedNetworkHints(c *gin.Context) (recommendedExternalURL, recommendedSocks5Host string) {
	httpAddr := ":5000"
	if s.cfg != nil && strings.TrimSpace(s.cfg.Server.HttpAddr) != "" {
		httpAddr = s.cfg.Server.HttpAddr
	}
	listen := netdiag.AnalyzeListenAddr(httpAddr, s.boundHTTPAddr, 5000)
	scheme := "http"
	if c != nil && (c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")) {
		scheme = "https"
	}
	addrs := netdiag.DiscoverAddresses(listen.Port, scheme)
	recURL, recHost, _ := netdiag.SelectRecommendations(addrs, "")
	if recURL == "" && c != nil {
		recURL = externalBaseURL(c, "")
	}
	if recHost == "" {
		recHost = netdiag.BestNonLoopbackHost()
	}
	if recHost == "" && recURL != "" {
		recHost = netdiag.ExtractHost(recURL)
	}
	return recURL, recHost
}

// ======================== System Settings Endpoints ========================

func (s *Server) handleGetSystemSettings(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	recURL, recHost := s.recommendedNetworkHints(c)
	OK(c, s.sysSettings.GetAdminView(recURL, recHost, s.sysSettings.SetupFileExists()))
}

func (s *Server) handleUpdateSystemSettings(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	var req syssettings.UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "系统设置参数格式错误: "+err.Error())
		return
	}
	_, setupSynced, err := s.sysSettings.Update(req)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	recURL, recHost := s.recommendedNetworkHints(c)
	OK(c, s.sysSettings.GetAdminView(recURL, recHost, setupSynced))
}

func (s *Server) handleResetSystemSettings(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	var req struct {
		Section string   `json:"section"`
		Keys    []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "重置参数格式错误: "+err.Error())
		return
	}
	_, setupSynced, err := s.sysSettings.Reset(req.Section, req.Keys)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	recURL, recHost := s.recommendedNetworkHints(c)
	OK(c, s.sysSettings.GetAdminView(recURL, recHost, setupSynced))
}

func (s *Server) handleTestAMapGeocode(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	var req struct {
		AMapRestKey string   `json:"amapRestKey"`
		Lng         *float64 `json:"lng"`
		Lat         *float64 `json:"lat"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "测试参数格式错误: "+err.Error())
		return
	}

	overrideKey := strings.TrimSpace(req.AMapRestKey)
	if overrideKey == syssettings.SecretMask {
		overrideKey = ""
	}
	effectiveKey := overrideKey
	if effectiveKey == "" {
		effectiveKey = strings.TrimSpace(s.sysSettings.GetEffective().Map.AMapRestKey)
	}
	if effectiveKey == "" {
		BadRequest(c, "请先填写或保存高德 Web 服务逆地理编码 Key")
		return
	}

	lng := 116.397428
	lat := 39.90923
	if req.Lng != nil && req.Lat != nil && (*req.Lng != 0 || *req.Lat != 0) {
		lng = *req.Lng
		lat = *req.Lat
	}
	if lng < -180 || lng > 180 || lat < -90 || lat > 90 {
		BadRequest(c, "测试坐标经纬度超出有效范围")
		return
	}

	geo := s.geocoder
	if geo == nil {
		geo = worker.NewGeocoder(s.db, effectiveKey)
	}

	res, err := geo.TestReverseGeocode(c.Request.Context(), effectiveKey, lng, lat)
	if err != nil {
		latMs := int64(0)
		if res != nil {
			latMs = res.LatencyMs
		}
		errMsg := redactSecret(err.Error(), effectiveKey)
		OK(c, gin.H{
			"ok":        false,
			"lng":       lng,
			"lat":       lat,
			"latencyMs": latMs,
			"error":     errMsg,
		})
		return
	}

	OK(c, gin.H{
		"ok":               true,
		"formattedAddress": res.FormattedAddress,
		"province":         res.Province,
		"city":             res.City,
		"district":         res.District,
		"lng":              res.Lng,
		"lat":              res.Lat,
		"latencyMs":        res.LatencyMs,
	})
}

func (s *Server) handleRunRetentionCleanupNow(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	eff := s.sysSettings.GetEffective()
	stats := worker.RunRetentionCleanup(s.db, eff.RetentionConfig())
	OK(c, stats)
}

func (s *Server) handleGetMapConfig(c *gin.Context) {
	if s.sysSettings == nil {
		ServerError(c, "系统设置服务未初始化")
		return
	}
	OK(c, s.sysSettings.GetMapClientView())
}

// ======================== AMap JS API 2.0 Security Proxy ========================

func resolveDefaultAMapUpstream(proxyPath string) (string, bool) {
	switch {
	case strings.HasPrefix(proxyPath, "/v4/map/styles"):
		return amapUpstreamWebAPI, true
	case strings.HasPrefix(proxyPath, "/v3/vectormap"):
		return amapUpstreamFMap, true
	case strings.HasPrefix(proxyPath, "/v3/"),
		strings.HasPrefix(proxyPath, "/v4/"),
		strings.HasPrefix(proxyPath, "/v5/"):
		return amapUpstreamRestAPI, true
	default:
		return "", false
	}
}

func (s *Server) resolveAMapUpstream(proxyPath string) (string, bool) {
	s.amapUpstreamMu.RLock()
	fn := s.amapUpstreamResolver
	s.amapUpstreamMu.RUnlock()
	if fn != nil {
		return fn(proxyPath)
	}
	return resolveDefaultAMapUpstream(proxyPath)
}

func redactSecret(msg, secret string) string {
	if secret == "" || msg == "" {
		return msg
	}
	out := strings.ReplaceAll(msg, secret, "[REDACTED]")
	if esc := url.QueryEscape(secret); esc != "" && esc != secret {
		out = strings.ReplaceAll(out, esc, "[REDACTED]")
	}
	return out
}

func isSafeProxyPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	if strings.Contains(p, "..") || strings.Contains(p, "//") {
		return false
	}
	for i := 0; i < len(p); i++ {
		ch := p[i]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if !isAlphaNum && ch != '/' && ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

// handleAMapServiceProxy proxies AMap JS API 2.0 security requests from browser without exposing securityJsCode.
// Mounted at both /api/v1/amap/_AMapService/*proxyPath and /_AMapService/*proxyPath.
func (s *Server) handleAMapServiceProxy(c *gin.Context) {
	if s.sysSettings == nil {
		Fail(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "系统设置服务未初始化")
		return
	}
	mp := s.sysSettings.GetEffective().Map
	if mp.AMapWebJSKey == "" || mp.AMapSecurityJSCode == "" {
		Fail(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "高德地图安全代理未配置：请先在系统设置中填写 Web 端 JS API Key 与安全密钥")
		return
	}

	method := c.Request.Method
	if method != http.MethodGet && method != http.MethodPost && method != http.MethodHead {
		Fail(c, http.StatusMethodNotAllowed, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}

	proxyPath := c.Param("proxyPath")
	if strings.Contains(c.Request.URL.RawPath, "%") || !isSafeProxyPath(proxyPath) {
		BadRequest(c, "非法的代理路径")
		return
	}

	upstreamBase, allowed := s.resolveAMapUpstream(proxyPath)
	if !allowed || upstreamBase == "" {
		Forbidden(c, "不允许代理该高德服务路径")
		return
	}

	baseURL, err := url.Parse(upstreamBase)
	if err != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" {
		Fail(c, http.StatusBadGateway, http.StatusBadGateway, "高德代理上游地址无效")
		return
	}

	q := c.Request.URL.Query()
	// Verify every 'key' query parameter (case-insensitive) matches configured amapWebJsKey to prevent open proxy abuse.
	for k, vals := range q {
		if strings.EqualFold(k, "key") {
			for _, v := range vals {
				if strings.TrimSpace(v) != mp.AMapWebJSKey {
					Forbidden(c, "高德 API Key 校验失败，拒绝代理请求")
					return
				}
			}
		}
	}
	// Strip any client-supplied jscode (case-insensitive) and inject server-held securityJsCode.
	for k := range q {
		if strings.EqualFold(k, "jscode") {
			delete(q, k)
		}
	}
	q.Set("jscode", mp.AMapSecurityJSCode)

	target := *baseURL
	target.Path = strings.TrimRight(baseURL.Path, "/") + proxyPath
	target.RawPath = ""
	target.RawQuery = q.Encode()
	target.Fragment = ""
	targetURL := target.String()

	var bodyReader io.Reader
	if method == http.MethodPost && c.Request.Body != nil {
		bodyReader = io.LimitReader(c.Request.Body, 2<<20)
	}

	outReq, err := http.NewRequestWithContext(c.Request.Context(), method, targetURL, bodyReader)
	if err != nil {
		Fail(c, http.StatusBadGateway, http.StatusBadGateway, "构造高德代理请求失败")
		return
	}
	for _, hdr := range []string{"Accept", "Accept-Language", "Content-Type", "User-Agent", "Referer", "If-None-Match", "If-Modified-Since"} {
		if v := c.Request.Header.Get(hdr); v != "" {
			outReq.Header.Set(hdr, v)
		}
	}

	client := s.amapProxyClient
	if client == nil {
		client = newAMapProxyClient()
	}
	resp, err := client.Do(outReq)
	if err != nil {
		// Never expose err.Error() directly since net/http errors include the target URL containing jscode.
		Fail(c, http.StatusBadGateway, http.StatusBadGateway, "高德地图上游服务暂不可达")
		return
	}
	defer resp.Body.Close()

	copySafeProxyResponseHeaders(c.Writer.Header(), resp.Header)
	c.Status(resp.StatusCode)
	if method != http.MethodHead {
		_, _ = io.Copy(c.Writer, resp.Body)
	}
}

func copySafeProxyResponseHeaders(dst, src http.Header) {
	for k, vals := range src {
		lk := strings.ToLower(k)
		switch lk {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailers", "transfer-encoding", "upgrade", "set-cookie", "content-length":
			continue
		}
		if strings.HasPrefix(lk, "access-control-") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
