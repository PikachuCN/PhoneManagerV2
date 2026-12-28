package api

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
	"github.com/phonemanager/phonemanager-server/internal/ota"
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// isLanOrPrivateURL reports whether rawURL points to a non-loopback private/LAN address or internal hostname.
func isLanOrPrivateURL(rawURL string) bool {
	s := strings.TrimSpace(rawURL)
	if s == "" || netdiag.IsLoopbackHost(s) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if addr, pErr := netip.ParseAddr(host); pErr == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsUnspecified() {
			return false
		}
		if addr.Is4() {
			return addr.IsPrivate() || addr.IsLinkLocalUnicast() || cgnatPrefix.Contains(addr)
		}
		return addr.IsPrivate() || addr.IsLinkLocalUnicast()
	}
	if strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".intranet") ||
		!strings.Contains(host, ".") {
		return true
	}
	return false
}

func requestOriginURL(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(c.Request.Host)
	}
	if host == "" {
		return ""
	}
	return strings.TrimRight(scheme+"://"+host, "/")
}

func (s *Server) detectBootstrapNetworkURLs(c *gin.Context) (detectedLanUrls []string, detectedExternalUrl string, recommendedServerUrls []string) {
	summary := netdiag.CollectQuickSummary(c.Request.Context(), s.buildSummaryOptions())

	lanCandidates := make([]string, 0, len(summary.Addresses))
	publicAddrURLs := make([]string, 0, 2)
	for _, a := range summary.Addresses {
		if a.IPVersion != "ipv4" || netdiag.IsLoopbackHost(a.URL) {
			continue
		}
		switch a.Category {
		case "physical_lan":
			lanCandidates = append(lanCandidates, a.URL)
		case "public":
			publicAddrURLs = append(publicAddrURLs, a.URL)
		}
	}
	if len(lanCandidates) == 0 {
		for _, a := range summary.Addresses {
			if a.IPVersion == "ipv4" && a.Category == "vpn_tunnel" && !netdiag.IsLoopbackHost(a.URL) {
				lanCandidates = append(lanCandidates, a.URL)
			}
		}
	}
	detectedLanUrls = ota.NormalizeServerURLList(lanCandidates)

	cfgExt := strings.TrimRight(strings.TrimSpace(s.effectiveExternalURL()), "/")
	if cfgExt != "" && !netdiag.IsLoopbackHost(cfgExt) {
		detectedExternalUrl = cfgExt
	} else if reqOrigin := requestOriginURL(c); reqOrigin != "" && !netdiag.IsLoopbackHost(reqOrigin) && !isLanOrPrivateURL(reqOrigin) {
		detectedExternalUrl = reqOrigin
	} else if len(publicAddrURLs) > 0 {
		detectedExternalUrl = strings.TrimRight(strings.TrimSpace(publicAddrURLs[0]), "/")
	}

	rawRec := make([]string, 0, len(detectedLanUrls)+len(publicAddrURLs)+2)
	rawRec = append(rawRec, detectedLanUrls...)
	if detectedExternalUrl != "" {
		rawRec = append(rawRec, detectedExternalUrl)
	}
	rawRec = append(rawRec, publicAddrURLs...)
	if len(rawRec) == 0 {
		for _, u := range summary.AccessibleURLs {
			if !netdiag.IsLoopbackHost(u) {
				rawRec = append(rawRec, u)
			}
		}
	}
	recommendedServerUrls = make([]string, 0, len(rawRec))
	for _, u := range ota.NormalizeServerURLList(rawRec) {
		if !netdiag.IsLoopbackHost(u) {
			recommendedServerUrls = append(recommendedServerUrls, u)
		}
	}
	return detectedLanUrls, detectedExternalUrl, recommendedServerUrls
}

type bootstrapBuildAPIRequest struct {
	ReleaseID          uint     `json:"releaseId"`
	ServerUrls         []string `json:"serverUrls"`
	PreferLan          *bool    `json:"preferLan"`
	TokenID            uint     `json:"tokenId"`
	EnrollmentToken    string   `json:"enrollmentToken"`
	IncludeOpsPassword *bool    `json:"includeOpsPassword"`
	CustomOpsPassword  string   `json:"customOpsPassword"`
	FileNamePrefix     string   `json:"fileNamePrefix"`
}

func (r *bootstrapBuildAPIRequest) toServiceRequest() ota.BootstrapBuildRequest {
	preferLan := true
	if r.PreferLan != nil {
		preferLan = *r.PreferLan
	}
	includeOps := true
	if r.IncludeOpsPassword != nil {
		includeOps = *r.IncludeOpsPassword
	}
	return ota.BootstrapBuildRequest{
		ReleaseID:          r.ReleaseID,
		ServerUrls:         r.ServerUrls,
		PreferLan:          preferLan,
		TokenID:            r.TokenID,
		EnrollmentToken:    r.EnrollmentToken,
		IncludeOpsPassword: includeOps,
		CustomOpsPassword:  r.CustomOpsPassword,
		FileNamePrefix:     r.FileNamePrefix,
	}
}

func setAPKAttachmentDisposition(c *gin.Context, fileName string) {
	clean := strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(strings.TrimSpace(fileName))
	if clean == "" {
		clean = "PhoneManager-Agent-preconfig.apk"
	}
	pureASCII := true
	for i := 0; i < len(clean); i++ {
		if clean[i] >= 0x80 {
			pureASCII = false
			break
		}
	}
	if pureASCII {
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, clean))
		return
	}
	escaped := url.PathEscape(clean)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename*=UTF-8''%s; filename="PhoneManager-Agent-preconfig.apk"`, escaped))
}

// ======================== Management APIs (/api/v1/ota/bootstrap/*) ========================

func (s *Server) handleGetBootstrapPreset(c *gin.Context) {
	preset := s.otaSvc.GetBootstrapPreset()
	detectedLanUrls, detectedExternalUrl, recommendedServerUrls := s.detectBootstrapNetworkURLs(c)
	globalHash, globalRequired, _ := s.otaSvc.ResolveEffectiveOpsPasswordHash(0)

	OK(c, gin.H{
		"preset":                    preset,
		"detectedLanUrls":           detectedLanUrls,
		"detectedExternalUrl":       detectedExternalUrl,
		"recommendedServerUrls":     recommendedServerUrls,
		"hasGlobalOpsPassword":      globalHash != "",
		"globalOpsPasswordRequired": globalRequired,
	})
}

func (s *Server) handleSaveBootstrapPreset(c *gin.Context) {
	ua := getUserAccess(c)
	req := ota.DefaultBootstrapPreset()
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "预配置参数格式错误: "+err.Error())
		return
	}
	if ua != nil && !ua.Scope.All {
		if req.TokenID > 0 {
			var tok model.EnrollmentToken
			if err := s.db.First(&tok, req.TokenID).Error; err == nil {
				if !ua.Scope.CanAccessGroup(tok.GroupID) {
					Forbidden(c, "无权使用该分组的注册口令作为预设")
					return
				}
			}
		}
		if manualTok := strings.TrimSpace(req.EnrollmentToken); manualTok != "" {
			var tok model.EnrollmentToken
			if err := s.db.Where("token = ?", manualTok).First(&tok).Error; err == nil {
				if !ua.Scope.CanAccessGroup(tok.GroupID) {
					Forbidden(c, "无权使用该分组的注册口令作为预设")
					return
				}
			}
		}
	}
	saved, err := s.otaSvc.SaveBootstrapPreset(req)
	if err != nil {
		ServerError(c, "保存预配置默认预设失败: "+err.Error())
		return
	}
	OK(c, saved)
}

func (s *Server) handleDownloadBootstrappedAPK(c *gin.Context) {
	ua := getUserAccess(c)
	var req bootstrapBuildAPIRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "生成预配置 APK 参数格式错误: "+err.Error())
		return
	}

	buildReq := req.toServiceRequest()
	if ua != nil {
		scope := ua.Scope
		buildReq.Scope = &scope
	}

	out, err := s.otaSvc.BuildBootstrappedAPK(buildReq)
	if err != nil {
		if errors.Is(err, ota.ErrBootstrapForbidden) {
			Forbidden(c, err.Error())
			return
		}
		BadRequest(c, err.Error())
		return
	}

	c.Header("Cache-Control", "no-store")
	c.Header("X-Apk-Sha256", out.Sha256)
	c.Header("X-Apk-Signature-Checksum", out.SignatureChecksum)
	c.Header("X-Apk-Version-Name", out.VersionName)
	c.Header("X-Apk-Version-Code", strconv.Itoa(out.VersionCode))
	setAPKAttachmentDisposition(c, out.FileName)
	c.Data(http.StatusOK, "application/vnd.android.package-archive", out.APKBytes)
}

func (s *Server) handleCreateBootstrapLink(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		bootstrapBuildAPIRequest
		ExpireMinutes int `json:"expireMinutes"`
		MaxDownloads  int `json:"maxDownloads"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "创建临时扫码链接参数错误: "+err.Error())
		return
	}

	buildReq := req.toServiceRequest()
	createdBy := ""
	if ua != nil {
		scope := ua.Scope
		buildReq.Scope = &scope
		createdBy = ua.User.Username
	}

	// Resolve LAN and External base URLs for dual-network QR switching
	normURLs := ota.NormalizeServerURLList(req.ServerUrls)
	lanBase := ""
	extBase := ""
	for _, u := range normURLs {
		if netdiag.IsLoopbackHost(u) {
			continue
		}
		if isLanOrPrivateURL(u) {
			if lanBase == "" {
				lanBase = u
			}
		} else {
			if extBase == "" {
				extBase = u
			}
		}
	}

	if lanBase == "" || extBase == "" {
		detectedLanUrls, detectedExternalUrl, _ := s.detectBootstrapNetworkURLs(c)
		if lanBase == "" && len(detectedLanUrls) > 0 {
			lanBase = detectedLanUrls[0]
		}
		if extBase == "" && detectedExternalUrl != "" {
			extBase = detectedExternalUrl
		}
	}
	if extBase == "" {
		fallbackExt := externalBaseURL(c, s.effectiveExternalURL())
		if fallbackExt != "" && !netdiag.IsLoopbackHost(fallbackExt) && !isLanOrPrivateURL(fallbackExt) {
			extBase = fallbackExt
		}
	}
	// Ensure at least one QR URL is always populated when caller passed a custom non-loopback address
	if lanBase == "" && extBase == "" {
		if fallback := externalBaseURL(c, s.effectiveExternalURL()); fallback != "" {
			extBase = fallback
		}
	}

	link, err := s.otaSvc.CreateBootstrapLink(ota.BootstrapLinkCreateRequest{
		BootstrapBuildRequest: buildReq,
		ExpireMinutes:         req.ExpireMinutes,
		MaxDownloads:          req.MaxDownloads,
		CreatedBy:             createdBy,
		LanBaseURL:            lanBase,
		ExternalBaseURL:       extBase,
	})
	if err != nil {
		if errors.Is(err, ota.ErrBootstrapForbidden) {
			Forbidden(c, err.Error())
			return
		}
		BadRequest(c, err.Error())
		return
	}
	OK(c, link)
}

func (s *Server) handleListBootstrapLinks(c *gin.Context) {
	ua := getUserAccess(c)
	if ua != nil {
		OK(c, s.otaSvc.ListBootstrapLinksScoped(ua.Scope))
		return
	}
	OK(c, s.otaSvc.ListBootstrapLinks())
}

func (s *Server) handleRevokeBootstrapLink(c *gin.Context) {
	ua := getUserAccess(c)
	token := strings.TrimSpace(c.Param("token"))
	if token == "" {
		BadRequest(c, "无效的下载链接令牌")
		return
	}
	var err error
	if ua != nil {
		err = s.otaSvc.RevokeBootstrapLinkScoped(token, ua.Scope)
	} else {
		err = s.otaSvc.RevokeBootstrapLink(token)
	}
	if err != nil {
		if errors.Is(err, ota.ErrBootstrapForbidden) {
			Forbidden(c, "无权作废该分组的临时下载链接")
			return
		}
		NotFound(c, err.Error())
		return
	}
	OKMsg(c, "临时下载链接已作废", nil)
}

// ======================== Public Token-Gated APK Download (/api/v1/agent/bootstrap-download/:token) ========================

func (s *Server) handleAgentBootstrapDownload(c *gin.Context) {
	token := strings.TrimSpace(c.Param("token"))
	if !strings.HasPrefix(token, "dl_") || len(token) < 16 {
		NotFound(c, ota.ErrBootstrapLinkNotFound.Error())
		return
	}

	uaStr := strings.ToLower(c.Request.UserAgent())
	isWeChat := strings.Contains(uaStr, "micromessenger")
	isRaw := strings.TrimSpace(c.Query("raw")) == "1"

	if isWeChat && !isRaw {
		meta, err := s.otaSvc.PeekBootstrapLink(token)
		if err != nil {
			writeBootstrapDownloadError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(renderWeChatBootstrapGuideHTML(meta)))
		return
	}

	filePath, meta, err := s.otaSvc.ConsumeBootstrapLink(token)
	if err != nil {
		writeBootstrapDownloadError(c, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	c.Header("X-Apk-Sha256", meta.Sha256)
	c.Header("X-Apk-Signature-Checksum", meta.SignatureChecksum)
	c.Header("X-Apk-Version-Name", meta.VersionName)
	c.Header("X-Apk-Version-Code", strconv.Itoa(meta.VersionCode))
	c.Header("Content-Type", "application/vnd.android.package-archive")
	setAPKAttachmentDisposition(c, meta.FileName)
	c.File(filePath)
}

func writeBootstrapDownloadError(c *gin.Context, err error) {
	c.Header("Cache-Control", "no-store")
	switch {
	case errors.Is(err, ota.ErrBootstrapLinkExpired):
		Fail(c, http.StatusGone, 410, err.Error())
	case errors.Is(err, ota.ErrBootstrapLinkExhausted):
		Fail(c, http.StatusGone, 410, err.Error())
	default:
		NotFound(c, ota.ErrBootstrapLinkNotFound.Error())
	}
}

func formatHumanBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1024.0*1024.0))
}

func renderWeChatBootstrapGuideHTML(meta ota.BootstrapDownloadLink) string {
	safeFile := html.EscapeString(meta.FileName)
	safeVer := html.EscapeString(meta.VersionName)
	safeSize := html.EscapeString(formatHumanBytes(meta.FileSize))
	safeExp := html.EscapeString(meta.ExpiresAt.Local().Format(time.DateTime))
	safeRawURL := "?raw=1"

	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=no" />
  <title>PhoneManager 客户端下载引导</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body {
      font-family: -apple-system, BlinkMacSystemFont, "PingFang SC", "Helvetica Neue", Arial, sans-serif;
      background: linear-gradient(160deg, #0f172a 0%%, #1e293b 55%%, #0b1120 100%%);
      color: #f8fafc;
      min-height: 100vh;
      padding: 20px 18px 36px;
    }
    .arrow-tip {
      display: flex;
      justify-content: flex-end;
      align-items: center;
      gap: 8px;
      margin-bottom: 18px;
      font-size: 14px;
      color: #38bdf8;
      font-weight: 600;
    }
    .arrow-badge {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      background: rgba(56, 189, 248, 0.16);
      border: 1px solid rgba(56, 189, 248, 0.45);
      border-radius: 999px;
      padding: 6px 14px;
    }
    .card {
      max-width: 460px;
      margin: 0 auto;
      background: rgba(30, 41, 59, 0.9);
      border: 1px solid rgba(148, 163, 184, 0.22);
      border-radius: 18px;
      padding: 24px 20px;
      box-shadow: 0 20px 40px rgba(0, 0, 0, 0.35);
    }
    h1 { font-size: 20px; line-height: 1.4; margin-bottom: 10px; color: #ffffff; }
    .desc { font-size: 14px; line-height: 1.65; color: #cbd5e1; margin-bottom: 18px; }
    .steps {
      background: rgba(15, 23, 42, 0.72);
      border-radius: 12px;
      padding: 14px 16px;
      margin-bottom: 18px;
      font-size: 14px;
      line-height: 1.8;
      color: #e2e8f0;
    }
    .steps strong { color: #38bdf8; }
    .meta {
      background: rgba(15, 23, 42, 0.45);
      border: 1px solid rgba(148, 163, 184, 0.16);
      border-radius: 12px;
      padding: 12px 14px;
      font-size: 13px;
      line-height: 1.7;
      color: #94a3b8;
      margin-bottom: 20px;
      word-break: break-all;
    }
    .meta span { color: #e2e8f0; }
    .btn {
      display: block;
      width: 100%%;
      text-align: center;
      text-decoration: none;
      background: #2563eb;
      color: #ffffff;
      font-size: 15px;
      font-weight: 600;
      padding: 13px 16px;
      border-radius: 12px;
    }
    .hint {
      margin-top: 12px;
      font-size: 12px;
      color: #94a3b8;
      text-align: center;
      line-height: 1.5;
    }
  </style>
</head>
<body>
  <div class="arrow-tip">
    <span class="arrow-badge">点击右上角「···」在浏览器中打开 ↗</span>
  </div>
  <div class="card">
    <h1>请在外部浏览器中下载安装</h1>
    <p class="desc">微信 / 企业微信内置浏览器会拦截 Android 安装包（.apk）下载。请按下方步骤使用系统默认浏览器打开本链接：</p>
    <div class="steps">
      1. 点击屏幕右上角 <strong>「···」</strong> 菜单<br />
      2. 选择 <strong>「在默认浏览器中打开」</strong>（或 Chrome / 系统浏览器）<br />
      3. 浏览器打开后将自动开始下载，完成后点击安装即可自动配置上线
    </div>
    <div class="meta">
      <div>安装包：<span>%s</span></div>
      <div>版本号：<span>v%s</span> · 大小：<span>%s</span></div>
      <div>链接有效期至：<span>%s</span></div>
    </div>
    <a class="btn" href="%s">已在外部浏览器？立即下载 APK</a>
    <p class="hint">本链接为企业临时加密短链，含预置服务器与接入配置，请勿对外转发。</p>
  </div>
</body>
</html>`, safeFile, safeVer, safeSize, safeExp, safeRawURL)
}
