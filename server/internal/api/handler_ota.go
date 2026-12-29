package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

// ======================== OTA Releases ========================

func (s *Server) handleListOtaReleases(c *gin.Context) {
	var list []model.ApkRelease
	q := s.db.Model(&model.ApkRelease{})
	if ch := strings.TrimSpace(c.Query("channel")); ch != "" {
		q = q.Where("channel = ?", ch)
	}
	switch strings.ToLower(strings.TrimSpace(c.Query("packageScope"))) {
	case "agent":
		q = q.Where("is_agent_package = ?", true)
	case "third_party":
		q = q.Where("is_agent_package = ?", false)
	}
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + strings.ToLower(kw) + "%"
		q = q.Where(
			"LOWER(package_name) LIKE ? OR LOWER(version_name) LIKE ? OR LOWER(file_name) LIKE ? OR LOWER(release_notes) LIKE ?",
			like, like, like, like,
		)
	}
	q.Order("id DESC").Find(&list)
	s.otaSvc.EnrichReleases(list, externalBaseURL(c, s.effectiveExternalURL()))
	OK(c, list)
}

func (s *Server) handleUploadOtaRelease(c *gin.Context) {
	ua := getUserAccess(c)
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		BadRequest(c, "请上传 APK 文件 (field=file)")
		return
	}
	defer file.Close()

	channel := strings.TrimSpace(c.PostForm("channel"))
	fallbackPkg := strings.TrimSpace(c.PostForm("packageName"))
	fallbackVerName := strings.TrimSpace(c.PostForm("versionName"))
	fallbackVerCode, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("versionCode")))
	notes := strings.TrimSpace(c.PostForm("releaseNotes"))
	sigChecksum := strings.TrimSpace(c.PostForm("signatureChecksum"))
	externalDownloadURL := strings.TrimSpace(c.PostForm("externalDownloadUrl"))

	var autoResign *bool
	if rawResign := strings.TrimSpace(c.PostForm("autoResign")); rawResign != "" {
		v := strings.EqualFold(rawResign, "true") || rawResign == "1" || strings.EqualFold(rawResign, "yes")
		autoResign = &v
	}

	rel, err := s.otaSvc.SaveUploadedAPKWithOptions(c.Request.Context(), header.Filename, file, ota.UploadAPKOptions{
		Channel:             channel,
		FallbackPackageName: fallbackPkg,
		FallbackVersionName: fallbackVerName,
		FallbackVersionCode: fallbackVerCode,
		ReleaseNotes:        notes,
		SignatureChecksum:   sigChecksum,
		Operator:            ua.User.Username,
		AutoResign:          autoResign,
		ExternalDownloadURL: externalDownloadURL,
		BaseURL:             externalBaseURL(c, s.effectiveExternalURL()),
	})
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, rel)
}

func (s *Server) handleUpdateOtaRelease(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	var req ota.UpdateReleaseMetaRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误: "+err.Error())
		return
	}
	rel, err := s.otaSvc.UpdateReleaseMeta(id, req, externalBaseURL(c, s.effectiveExternalURL()))
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, rel)
}

func (s *Server) handleResignOtaRelease(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	rel, err := s.otaSvc.ResignRelease(c.Request.Context(), id, ua.User.Username, externalBaseURL(c, s.effectiveExternalURL()))
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, rel)
}

func (s *Server) handleBatchResignOtaReleases(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		IncludeThirdParty bool `json:"includeThirdParty"`
	}
	_ = c.ShouldBindJSON(&req)

	res, err := s.otaSvc.BatchResignMismatchedReleases(c.Request.Context(), req.IncludeThirdParty, ua.User.Username, externalBaseURL(c, s.effectiveExternalURL()))
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleSyncOtaReleaseToCloud(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	rel, err := s.otaSvc.SyncReleaseToCloud(c.Request.Context(), id)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	s.otaSvc.EnrichRelease(rel, externalBaseURL(c, s.effectiveExternalURL()))
	OK(c, rel)
}

func (s *Server) handleCleanupOtaReleases(c *gin.Context) {
	var req ota.CleanupReleasesRequest
	_ = c.ShouldBindJSON(&req)
	res, err := s.otaSvc.CleanupOldReleases(c.Request.Context(), req)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleDeleteOtaRelease(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	if err := s.otaSvc.DeleteRelease(c.Request.Context(), id); err != nil {
		NotFound(c, err.Error())
		return
	}
	OKMsg(c, "已删除 APK 版本", nil)
}

func (s *Server) handleActivateOtaRelease(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	rel, err := s.otaSvc.ActivateRelease(id)
	if err != nil {
		NotFound(c, "激活失败: "+err.Error())
		return
	}
	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	if rel.IsAgentPackage {
		s.otaSvc.TriggerAutoUpgradeForRelease(rel, baseURL)
	}
	s.otaSvc.EnrichRelease(rel, baseURL)
	OK(c, rel)
}

func (s *Server) handleGetOtaStorageConfig(c *gin.Context) {
	OK(c, s.otaSvc.GetStorageConfig())
}

func (s *Server) handleUpdateOtaStorageConfig(c *gin.Context) {
	var req ota.OtaStorageConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "云存储配置格式错误: "+err.Error())
		return
	}
	saved, err := s.otaSvc.SaveStorageConfig(req)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, saved)
}

func (s *Server) handleTestOtaStorageConfig(c *gin.Context) {
	var req ota.OtaStorageConfig
	var override *ota.OtaStorageConfig
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, "测试配置格式错误: "+err.Error())
			return
		}
		override = &req
	}
	res, err := s.otaSvc.TestStorageConnection(c.Request.Context(), override)
	if err != nil {
		if res != nil {
			Fail(c, 400, 400, res.Message)
			return
		}
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleListGitHubReleases(c *gin.Context) {
	repo := strings.TrimSpace(c.Query("repo"))
	token := strings.TrimSpace(c.Query("token"))
	perPage, _ := strconv.Atoi(strings.TrimSpace(c.Query("perPage")))
	list, err := s.otaSvc.ListGitHubReleases(c.Request.Context(), repo, token, "", perPage)
	if err != nil {
		BadRequest(c, "获取 GitHub Releases 列表失败: "+err.Error())
		return
	}
	OK(c, list)
}

func (s *Server) handleImportGitHubReleaseByTag(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		Repo         string `json:"repo"`
		Token        string `json:"token"`
		TagName      string `json:"tagName" binding:"required"`
		AssetName    string `json:"assetName"`
		Channel      string `json:"channel"`
		AutoActivate *bool  `json:"autoActivate"`
		AutoUpgrade  *bool  `json:"autoUpgrade"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请指定要拉取的 Release Tag")
		return
	}
	autoCfg := s.otaSvc.GetAutomationConfig()
	autoAct := autoCfg.AutoActivateOnSync
	if req.AutoActivate != nil {
		autoAct = *req.AutoActivate
	}
	autoUpg := false
	if req.AutoUpgrade != nil {
		autoUpg = *req.AutoUpgrade
	}

	res, err := s.otaSvc.ImportGitHubReleaseByTag(c.Request.Context(), ota.GitHubImportTagOptions{
		Repo:         strings.TrimSpace(req.Repo),
		Token:        strings.TrimSpace(req.Token),
		APIBase:      autoCfg.GitHubAPIBase,
		TagName:      strings.TrimSpace(req.TagName),
		AssetName:    strings.TrimSpace(req.AssetName),
		Channel:      strings.TrimSpace(req.Channel),
		AutoActivate: autoAct,
		AutoUpgrade:  autoUpg,
		BaseURL:      externalBaseURL(c, s.effectiveExternalURL()),
		Operator:     ua.User.Username,
	})
	if err != nil {
		BadRequest(c, "拉取指定 GitHub Release 失败: "+err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleGetOtaAutomationConfig(c *gin.Context) {
	OK(c, s.otaSvc.GetAutomationConfig())
}

func (s *Server) handleUpdateOtaAutomationConfig(c *gin.Context) {
	var req ota.AutomationConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "OTA 自动化配置格式错误: "+err.Error())
		return
	}
	saved, err := s.otaSvc.SaveAutomationConfig(req)
	if err != nil {
		ServerError(c, "保存 OTA 自动化配置失败: "+err.Error())
		return
	}
	if saved.AutoUpgradeEnabled {
		var activeRels []model.ApkRelease
		s.db.Where("is_agent_package = ? AND is_active = ?", true, true).Find(&activeRels)
		baseURL := externalBaseURL(c, s.effectiveExternalURL())
		for i := range activeRels {
			s.otaSvc.TriggerAutoUpgradeForRelease(&activeRels[i], baseURL)
		}
	}
	OK(c, saved)
}

func (s *Server) handleSyncGitHubReleases(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		Repo              string `json:"repo"`
		Token             string `json:"token"`
		Channel           string `json:"channel"`
		IncludePrerelease *bool  `json:"includePrerelease"`
	}
	_ = c.ShouldBindJSON(&req)

	autoCfg := s.otaSvc.GetAutomationConfig()
	repo := strings.TrimSpace(req.Repo)
	if repo == "" {
		repo = autoCfg.GitHubRepo
	}
	if repo == "" {
		repo = s.cfg.GitHub.Repo
	}
	token := strings.TrimSpace(req.Token)
	incPre := autoCfg.SyncIncludePrerelease
	if req.IncludePrerelease != nil {
		incPre = *req.IncludePrerelease
	} else if req.Channel != "" {
		incPre = req.Channel == "beta"
	}

	res, err := s.otaSvc.SyncFromGitHubWithOptions(c.Request.Context(), ota.GitHubSyncOptions{
		Repo:              repo,
		Token:             token,
		APIBase:           autoCfg.GitHubAPIBase,
		Channel:           strings.TrimSpace(req.Channel),
		IncludePrerelease: incPre,
		AutoActivate:      autoCfg.AutoActivateOnSync,
		AutoUpgrade:       autoCfg.AutoUpgradeEnabled,
		BaseURL:           externalBaseURL(c, s.effectiveExternalURL()),
		Operator:          ua.User.Username,
	})
	if err != nil {
		BadRequest(c, "同步 GitHub Release 失败: "+err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleOtaDashboard(c *gin.Context) {
	ua := getUserAccess(c)
	qDev := s.db.Model(&model.Device{}).Where("status >= 0")
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	var devices []model.Device
	qDev.Find(&devices)

	verDist := make(map[string]int)
	outdatedCount := 0
	var activeStable *model.ApkRelease
	if rel, err := s.otaSvc.PickActiveRelease("stable", "universal"); err == nil {
		activeStable = rel
	}

	for _, d := range devices {
		v := d.AgentVersionName
		if v == "" {
			v = "未知"
		}
		verDist[v]++
		if activeStable != nil && d.AgentVersionCode < activeStable.VersionCode {
			outdatedCount++
		}
	}

	var activeReleases []model.ApkRelease
	s.db.Where("is_active = ?", true).Find(&activeReleases)
	s.otaSvc.EnrichReleases(activeReleases, externalBaseURL(c, s.effectiveExternalURL()))

	var pendingTasks, downloadedTasks, failedTasks int64
	allowedIDs, unrestricted := auth.AllowedDeviceIDs(s.db, ua.Scope)
	tq := func() *model.OtaTask { return &model.OtaTask{} }
	_ = tq
	baseTaskQ := s.db.Model(&model.OtaTask{})
	if !unrestricted {
		if len(allowedIDs) == 0 {
			baseTaskQ = baseTaskQ.Where("1 = 0")
		} else {
			baseTaskQ = baseTaskQ.Where("device_id IN ?", allowedIDs)
		}
	}
	baseTaskQ.Session(&gormSession).Where("status IN (0, 1)").Count(&pendingTasks)
	baseTaskQ.Session(&gormSession).Where("phase = ?", "DOWNLOADED").Count(&downloadedTasks)
	baseTaskQ.Session(&gormSession).Where("status = 3").Count(&failedTasks)

	distList := make([]map[string]any, 0, len(verDist))
	for k, v := range verDist {
		distList = append(distList, map[string]any{"version": k, "count": v})
	}

	OK(c, gin.H{
		"totalDevices":        len(devices),
		"outdatedDevices":     outdatedCount,
		"activeReleases":      activeReleases,
		"versionDistribution": distList,
		"pendingTasks":        pendingTasks,
		"downloadedTasks":     downloadedTasks,
		"failedTasks":         failedTasks,
	})
}

func (s *Server) handleOtaPush(c *gin.Context) {
	ua := getUserAccess(c)
	var req ota.PushUpgradeRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.ReleaseID == 0 {
		BadRequest(c, "请选择要推送的 APK 版本")
		return
	}
	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	res, err := s.otaSvc.PushUpgrade(req, ua.Scope, ua.User.Username, baseURL)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleOtaApproveInstall(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		TaskIDs []uint `json:"taskIds" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请选择待批准的升级任务")
		return
	}
	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	approved, pushedNow, err := s.otaSvc.ApproveInstall(req.TaskIDs, ua.Scope, baseURL)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, gin.H{
		"approved":  approved,
		"pushedNow": pushedNow,
	})
}

func (s *Server) handleListOtaTasks(c *gin.Context) {
	ua := getUserAccess(c)
	page, pageSize, offset := parsePagination(c)
	allowedIDs, unrestricted := auth.AllowedDeviceIDs(s.db, ua.Scope)

	q := s.db.Model(&model.OtaTask{})
	if !unrestricted {
		if len(allowedIDs) == 0 {
			OK(c, PageData{List: []model.OtaTask{}, Total: 0, Page: page, PageSize: pageSize})
			return
		}
		q = q.Where("device_id IN ?", allowedIDs)
	}
	if phase := strings.TrimSpace(c.Query("phase")); phase != "" {
		q = q.Where("phase = ?", strings.ToUpper(phase))
	}
	if devID := strings.TrimSpace(c.Query("deviceId")); devID != "" {
		q = q.Where("device_id = ?", devID)
	}

	var total int64
	q.Count(&total)
	var list []model.OtaTask
	q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)

	var devices []model.Device
	s.db.Find(&devices)
	dMap := make(map[uint]model.Device, len(devices))
	for _, d := range devices {
		dMap[d.ID] = d
	}
	for i := range list {
		if d, ok := dMap[list[i].DeviceID]; ok {
			list[i].DeviceName = d.Name
			list[i].DeviceUUID = d.DeviceUUID
		}
	}
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

// ======================== Remote Configs ========================

type remoteConfigCatalogItem struct {
	Key          string `json:"key"`
	ValueType    string `json:"valueType"`
	DefaultValue string `json:"defaultValue"`
	WiredSince   string `json:"wiredSince"`
	Description  string `json:"description"`
}

func wiredRemoteConfigCatalog() []remoteConfigCatalogItem {
	return []remoteConfigCatalogItem{
		{Key: "heartbeat.minIntervalMs", ValueType: "int", DefaultValue: "0", WiredSince: "2.0.0", Description: "全局心跳间隔下限（毫秒，0 表示由 PowerPolicy 动态决定）"},
		{Key: "proxy.networkPolicy", ValueType: "string", DefaultValue: "cellular_strict", WiredSince: "2.0.0", Description: "默认 4G 代理出网策略（cellular_strict / cellular_preferred / system_default）"},
		{Key: "logs.level", ValueType: "string", DefaultValue: "info", WiredSince: "2.0.0", Description: "客户端本地日志显示级别（debug / info / warn / error）"},
		{Key: "logs.uploadEnabled", ValueType: "bool", DefaultValue: "true", WiredSince: "2.0.0", Description: "日志上报总开关（false 时仅 ERROR 穿透上报）"},
		{Key: "logs.uploadLevel.prod", ValueType: "string", DefaultValue: "info", WiredSince: "2.0.0", Description: "生产模式日志上报最低级别"},
		{Key: "feature.preciseLocation", ValueType: "bool", DefaultValue: "true", WiredSince: "2.0.0", Description: "是否允许远程下发精确 GPS 定位命令"},
		{Key: "location.everyNHeartbeats", ValueType: "int", DefaultValue: "3", WiredSince: "2.0.0", Description: "每 N 次心跳采集一次粗略定位与基站信号（1~100）"},
		{Key: "net.publicIpApiUrls", ValueType: "string", DefaultValue: netiputil.DefaultAgentPublicIPConfigValue, WiredSince: "2.0.0", Description: "公网出口 IP 并发竞速纯文本探测 URL 列表（逗号分隔）"},
		{Key: "net.publicIpRefreshMinMinutes", ValueType: "int", DefaultValue: "60", WiredSince: "2.0.0", Description: "自动刷新公网 IP 的最小间隔（分钟）"},
		{Key: "keepalive.silentAudio", ValueType: "bool", DefaultValue: "false", WiredSince: "2.0.0", Description: "静音保活兜底开关（旧版兼容键，仅对激进杀后台 ROM 开启）"},
		{Key: "keepalive.mode", ValueType: "string", DefaultValue: "smart", WiredSince: "2.3.0", Description: "息屏保活策略模式：smart（智能息屏防杀）/ aggressive（全天候强力）/ standard（标准省电）"},
		{Key: "keepalive.tunnelCellularFailover", ValueType: "bool", DefaultValue: "true", WiredSince: "2.3.0", Description: "办公 Wi-Fi 息屏休眠断流时是否允许管控隧道自动切换 4G/5G 蜂窝网卡保在线"},
		{Key: "server.urls", ValueType: "string", DefaultValue: "", WiredSince: "2.4.0", Description: "多服务器地址列表（换行或逗号分隔，支持热下发迁移或追加内外网地址）"},
		{Key: "server.preferLan", ValueType: "bool", DefaultValue: "true", WiredSince: "2.4.0", Description: "多服务器模式下是否优先连接内网地址，并在回到公司 Wi-Fi 空闲时自动平滑回切内网"},
		{Key: "security.opsPasswordRequired", ValueType: "bool", DefaultValue: "false", WiredSince: "2.3.0", Description: "是否启用客户端管理员密码（详情页与运维诊断解锁）"},
		{Key: "security.opsPasswordHash", ValueType: "string", DefaultValue: "", WiredSince: "2.3.0", Description: "客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（sha256$<salt>$<hex>，提交明文时服务端自动加盐哈希）"},
		{Key: "traffic.dailyQuotaMb", ValueType: "int", DefaultValue: "0", WiredSince: "2.3.0", Description: "全局/分组默认单机日流量上限（MB，0 表示不限；单机单独设置大于 0 时优先单机）"},
		{Key: "traffic.monthlyQuotaMb", ValueType: "int", DefaultValue: "0", WiredSince: "2.3.0", Description: "全局/分组默认单机月流量上限（MB，0 表示不限；单机单独设置大于 0 时优先单机）"},
		{Key: "traffic.autoCircuitBreak", ValueType: "bool", DefaultValue: "true", WiredSince: "2.3.0", Description: "达到日/月流量上限后是否自动熔断 4G 代理转发与蜂窝 OTA（保留低频管控心跳在线）"},
		{Key: "traffic.quotaMetric", ValueType: "string", DefaultValue: "cellular_and_proxy", WiredSince: "2.3.0", Description: "流量限额计量口径：cellular_and_proxy（蜂窝与代理最大值）/ agent_total（Agent 进程总流量）"},
		{Key: "ui.showPublicIp", ValueType: "bool", DefaultValue: "true", WiredSince: "2.3.0", Description: "客户端首页是否展示 4G 公网出口 IP 及归属地"},
		{Key: "ui.showProxyPort", ValueType: "bool", DefaultValue: "true", WiredSince: "2.3.0", Description: "客户端首页是否展示专属代理端口"},
		{Key: "ui.showHardwareIds", ValueType: "bool", DefaultValue: "true", WiredSince: "2.3.0", Description: "客户端首页是否展示 IMEI / SN / UUID 硬件标识"},
		{Key: "ui.lockedScreenConfig", ValueType: "json", DefaultValue: "", WiredSince: "2.5.0", Description: "Android 客户端未解锁界面展示策略 JSON（支持预设模式、自定义标题与多行动态公告、业务档案分字段开关、可选开放板块与底部解锁按钮显隐；留空沿用默认标准业务档案模式）"},
		{Key: "accessibility.maxFps", ValueType: "int", DefaultValue: "5", WiredSince: "2.0.0", Description: "无障碍远控截屏默认最高帧率（1~15）"},
		{Key: "accessibility.webpQuality", ValueType: "int", DefaultValue: "65", WiredSince: "2.0.0", Description: "无障碍远控 WebP 截屏压缩质量（20~95）"},
		{Key: "projection.autoConfirm", ValueType: "bool", DefaultValue: "true", WiredSince: "2.4.0", Description: "发起原生投屏或后台录屏 15 秒受控窗口期内，是否允许无障碍自动确认系统投屏弹窗"},
		{Key: "notification.titleTemplate", ValueType: "string", DefaultValue: "PhoneManager · {mode}", WiredSince: "2.2.0", Description: "Agent 下拉通知栏第一行标题模板（支持 {deviceName}/{assetCode}/{groupName}/{ownerName}/{wechatAccount}/{phoneNumber}/{remark}/{todayTraffic}/{mode}/{status}/{network}/{publicIp}/{version}）"},
		{Key: "notification.bodyTemplate", ValueType: "string", DefaultValue: "{status} · {network}", WiredSince: "2.2.0", Description: "Agent 下拉通知栏第二行状态文案模板（支持 {ownerName}/{wechatAccount}/{phoneNumber}/{remark}/{todayTraffic} 等变量，空字段自动折叠分隔符）"},
		{Key: "notification.subTextTemplate", ValueType: "string", DefaultValue: "", WiredSince: "2.5.0", Description: "Android 通知卡片顶部可选副标题头标模板（支持动态变量，留空不显示）"},
		{Key: "notification.channelName", ValueType: "string", DefaultValue: "PhoneManager 企业托管服务", WiredSince: "2.2.0", Description: "Android 系统通知渠道显示名称（支持热更新）"},
	}
}

func (s *Server) handleRemoteConfigCatalog(c *gin.Context) {
	OK(c, wiredRemoteConfigCatalog())
}

func (s *Server) handleListRemoteConfigs(c *gin.Context) {
	groupID, _ := strconv.Atoi(strings.TrimSpace(c.Query("groupId")))
	var list []model.AgentRemoteConfig
	if c.Query("groupId") != "" {
		s.db.Where("group_id = ?", groupID).Order("cfg_key ASC").Find(&list)
	} else {
		s.db.Order("group_id ASC, cfg_key ASC").Find(&list)
	}
	OK(c, list)
}

func isOpsPasswordKey(key string) bool {
	k := strings.TrimSpace(key)
	return k == "security.opsPassword" || k == "security.opsPasswordHash"
}

// hashOpsPasswordIfPlaintext guarantees plaintext ops passwords are NEVER persisted.
// Empty/whitespace clears the password; values already prefixed with "sha256$" are kept as-is;
// otherwise an 8-byte random hex salt is generated and formatted as sha256$<16hexSalt>$<64hexDigest>
// using SHA-256(salt + ":" + plain).
func hashOpsPasswordIfPlaintext(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "sha256$") {
		return trimmed, nil
	}
	var saltBytes [8]byte
	if _, err := rand.Read(saltBytes[:]); err != nil {
		return "", fmt.Errorf("生成运维密码随机盐失败: %w", err)
	}
	saltHex := hex.EncodeToString(saltBytes[:])
	sum := sha256.Sum256([]byte(saltHex + ":" + raw))
	return fmt.Sprintf("sha256$%s$%s", saltHex, hex.EncodeToString(sum[:])), nil
}

func validateRemoteConfigValue(cfgKey, value string) error {
	if strings.TrimSpace(cfgKey) != "ui.lockedScreenConfig" {
		return nil
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return fmt.Errorf("ui.lockedScreenConfig 必须是合法的 JSON 对象")
	}
	return nil
}

func defaultRemoteConfigValueType(cfgKey string) string {
	for _, item := range wiredRemoteConfigCatalog() {
		if item.Key == cfgKey && item.ValueType != "" {
			return item.ValueType
		}
	}
	if cfgKey == "ui.lockedScreenConfig" {
		return "json"
	}
	return "string"
}

func (s *Server) invalidateRemoteConfigCaches() {
	if s.cfgCache != nil {
		s.cfgCache.Invalidate()
	}
	if s.quotaGuard != nil {
		s.quotaGuard.InvalidateAll()
	}
}

// pushDeviceSync delivers a zero-RTT "sync_bundle" frame to capable online Agents, or falls back
// to an ephemeral (non-DB-persisted) "heartbeat" trigger command for older APKs so changes take
// effect immediately without polluting device_commands.
func (s *Server) pushDeviceSync(dev *model.Device, reason string) bool {
	if s.hub == nil || dev == nil {
		return false
	}
	var (
		sess *tunnel.AgentSession
		ok   bool
	)
	if dev.ID > 0 {
		sess, ok = s.hub.GetByDeviceID(dev.ID)
	}
	if !ok && strings.TrimSpace(dev.DeviceUUID) != "" {
		sess, ok = s.hub.GetByUUID(dev.DeviceUUID)
	}
	if !ok || sess == nil || sess.IsClosed() {
		return false
	}

	if sess.SupportsSyncBundle() && s.hbProc != nil {
		bundle := s.hbProc.BuildSyncBundle(dev, reason)
		if bundle != nil {
			return sess.SendRPC(tunnel.MsgSyncBundle, "", bundle) == nil
		}
	}
	return sess.SendRPC(tunnel.MsgCommand, "", map[string]any{
		"commandId":   "",
		"commandType": "heartbeat",
		"payload": map[string]any{
			"reason": reason,
		},
	}) == nil
}

// pushDevicesSyncBatch fans out pushDeviceSync concurrently across online devices in devices
// using a bounded worker pool (max 16 goroutines).
func (s *Server) pushDevicesSyncBatch(devices []model.Device, reason string) (pushed int, totalOnline int) {
	if s.hub == nil || len(devices) == 0 {
		return 0, 0
	}
	onlineTargets := make([]model.Device, 0, len(devices))
	for i := range devices {
		if s.isDeviceOnline(&devices[i]) {
			onlineTargets = append(onlineTargets, devices[i])
		}
	}
	totalOnline = len(onlineTargets)
	if totalOnline == 0 {
		return 0, 0
	}

	const maxWorkers = 16
	workerCount := totalOnline
	if workerCount > maxWorkers {
		workerCount = maxWorkers
	}

	jobs := make(chan model.Device, totalOnline)
	for _, d := range onlineTargets {
		jobs <- d
	}
	close(jobs)

	var pushedCount atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range jobs {
				if s.pushDeviceSync(&d, reason) {
					pushedCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	return int(pushedCount.Load()), totalOnline
}

// pushRemoteConfigUpdate queries online devices matching scopeGroupID (0 = all online devices;
// >0 = only online devices in that group) and pushes live tunnel sync updates concurrently.
func (s *Server) pushRemoteConfigUpdate(scopeGroupID uint, reason string) (pushed int, totalOnline int) {
	if s.hub == nil || s.db == nil {
		return 0, 0
	}
	onlineIDs := s.hub.OnlineDeviceIDs()
	if len(onlineIDs) == 0 {
		return 0, 0
	}

	const chunkSize = 500
	devices := make([]model.Device, 0, len(onlineIDs))
	for start := 0; start < len(onlineIDs); start += chunkSize {
		end := start + chunkSize
		if end > len(onlineIDs) {
			end = len(onlineIDs)
		}
		q := s.db.Where("id IN ? AND status >= 0", onlineIDs[start:end])
		if scopeGroupID > 0 {
			q = q.Where("group_id = ?", scopeGroupID)
		}
		var chunk []model.Device
		if err := q.Find(&chunk).Error; err == nil && len(chunk) > 0 {
			devices = append(devices, chunk...)
		}
	}
	if len(devices) == 0 {
		return 0, 0
	}
	return s.pushDevicesSyncBatch(devices, reason)
}

func (s *Server) triggerRemoteConfigPushAsync(scopeGroupID uint, reason string) {
	if s.hub == nil || s.hub.OnlineCount() == 0 {
		return
	}
	go s.pushRemoteConfigUpdate(scopeGroupID, reason)
}

func (s *Server) handleBatchRemoteConfigs(c *gin.Context) {
	type batchRemoteConfigItemReq struct {
		CfgKey      string `json:"cfgKey"`
		Value       string `json:"value"`
		ValueType   string `json:"valueType"`
		Description string `json:"description"`
	}
	var req struct {
		GroupID    uint                       `json:"groupId"`
		Items      []batchRemoteConfigItemReq `json:"items"`
		DeleteKeys []string                   `json:"deleteKeys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量远程配置参数格式错误: "+err.Error())
		return
	}

	type preparedItem struct {
		CfgKey      string
		Value       string
		ValueType   string
		Description string
	}
	prepared := make([]preparedItem, 0, len(req.Items))
	indexByKey := make(map[string]int, len(req.Items))

	for _, item := range req.Items {
		cfgKey := strings.TrimSpace(item.CfgKey)
		if cfgKey == "" {
			BadRequest(c, "配置项 cfgKey 不能为空")
			return
		}
		cfgValue := item.Value
		cfgType := strings.TrimSpace(item.ValueType)
		cfgDesc := item.Description

		if err := validateRemoteConfigValue(cfgKey, cfgValue); err != nil {
			BadRequest(c, err.Error())
			return
		}

		if isOpsPasswordKey(cfgKey) {
			hashed, err := hashOpsPasswordIfPlaintext(cfgValue)
			if err != nil {
				ServerError(c, err.Error())
				return
			}
			cfgKey = "security.opsPasswordHash"
			cfgValue = hashed
			cfgType = "string"
			if strings.TrimSpace(cfgDesc) == "" {
				cfgDesc = "客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（sha256$<salt>$<hex>，提交明文时服务端自动加盐哈希）"
			}
		}

		prep := preparedItem{
			CfgKey:      cfgKey,
			Value:       cfgValue,
			ValueType:   cfgType,
			Description: cfgDesc,
		}
		if prevIdx, dup := indexByKey[cfgKey]; dup {
			prepared[prevIdx] = prep
		} else {
			indexByKey[cfgKey] = len(prepared)
			prepared = append(prepared, prep)
		}
	}

	cleanDeleteSet := make(map[string]struct{}, len(req.DeleteKeys))
	cleanDeleteKeys := make([]string, 0, len(req.DeleteKeys))
	for _, rawKey := range req.DeleteKeys {
		k := strings.TrimSpace(rawKey)
		if k == "" {
			continue
		}
		if isOpsPasswordKey(k) {
			for _, ak := range []string{"security.opsPassword", "security.opsPasswordHash"} {
				if _, seen := cleanDeleteSet[ak]; !seen {
					cleanDeleteSet[ak] = struct{}{}
					cleanDeleteKeys = append(cleanDeleteKeys, ak)
				}
			}
			continue
		}
		if _, seen := cleanDeleteSet[k]; !seen {
			cleanDeleteSet[k] = struct{}{}
			cleanDeleteKeys = append(cleanDeleteKeys, k)
		}
	}

	if len(prepared) == 0 && len(cleanDeleteKeys) == 0 {
		BadRequest(c, "请至少提供一项待保存或待删除的配置")
		return
	}

	now := time.Now().UTC()
	saved := make([]model.AgentRemoteConfig, 0, len(prepared))
	var deletedCount int64

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if len(cleanDeleteKeys) > 0 {
			res := tx.Where("group_id = ? AND cfg_key IN ?", req.GroupID, cleanDeleteKeys).Delete(&model.AgentRemoteConfig{})
			if res.Error != nil {
				return res.Error
			}
			deletedCount = res.RowsAffected
		}

		for _, it := range prepared {
			var existing model.AgentRemoteConfig
			err := tx.Where("group_id = ? AND cfg_key = ?", req.GroupID, it.CfgKey).First(&existing).Error
			if err == nil {
				existing.Value = it.Value
				if it.ValueType != "" {
					existing.ValueType = it.ValueType
				} else if existing.ValueType == "" {
					existing.ValueType = defaultRemoteConfigValueType(it.CfgKey)
				}
				if it.Description != "" {
					existing.Description = it.Description
				}
				existing.UpdatedAt = now
				if err := tx.Save(&existing).Error; err != nil {
					return err
				}
				saved = append(saved, existing)
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}

			valType := it.ValueType
			if valType == "" {
				valType = defaultRemoteConfigValueType(it.CfgKey)
			}
			row := model.AgentRemoteConfig{
				GroupID:     req.GroupID,
				CfgKey:      it.CfgKey,
				Value:       it.Value,
				ValueType:   valType,
				Description: it.Description,
				UpdatedAt:   now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = append(saved, row)
		}
		return nil
	}); err != nil {
		BadRequest(c, "批量保存远程配置失败: "+err.Error())
		return
	}

	s.invalidateRemoteConfigCaches()
	pushed, total := s.pushRemoteConfigUpdate(req.GroupID, "remote_config_batch")
	OK(c, gin.H{
		"items":        saved,
		"deletedCount": deletedCount,
		"pushedOnline": pushed,
		"totalOnline":  total,
	})
}

func (s *Server) handleUpsertRemoteConfig(c *gin.Context) {
	var req struct {
		GroupID     uint   `json:"groupId"`
		CfgKey      string `json:"cfgKey" binding:"required"`
		Value       string `json:"value"`
		ValueType   string `json:"valueType"`
		Description string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "缺少配置项 key")
		return
	}
	cfgKey := strings.TrimSpace(req.CfgKey)
	cfgValue := req.Value
	cfgType := strings.TrimSpace(req.ValueType)
	cfgDesc := req.Description

	if err := validateRemoteConfigValue(cfgKey, cfgValue); err != nil {
		BadRequest(c, err.Error())
		return
	}

	if isOpsPasswordKey(cfgKey) {
		hashed, err := hashOpsPasswordIfPlaintext(cfgValue)
		if err != nil {
			ServerError(c, err.Error())
			return
		}
		cfgKey = "security.opsPasswordHash"
		cfgValue = hashed
		cfgType = "string"
		if strings.TrimSpace(cfgDesc) == "" {
			cfgDesc = "客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（sha256$<salt>$<hex>，提交明文时服务端自动加盐哈希）"
		}
	}
	if cfgType == "" {
		cfgType = defaultRemoteConfigValueType(cfgKey)
	}

	var existing model.AgentRemoteConfig
	err := s.db.Where("group_id = ? AND cfg_key = ?", req.GroupID, cfgKey).First(&existing).Error
	if err == nil {
		existing.Value = cfgValue
		existing.ValueType = cfgType
		if cfgDesc != "" {
			existing.Description = cfgDesc
		}
		existing.UpdatedAt = time.Now().UTC()
		_ = s.db.Save(&existing).Error
		s.invalidateRemoteConfigCaches()
		s.triggerRemoteConfigPushAsync(req.GroupID, "remote_config_update")
		OK(c, existing)
		return
	}

	row := model.AgentRemoteConfig{
		GroupID:     req.GroupID,
		CfgKey:      cfgKey,
		Value:       cfgValue,
		ValueType:   cfgType,
		Description: cfgDesc,
		UpdatedAt:   time.Now().UTC(),
	}
	if err := s.db.Create(&row).Error; err != nil {
		BadRequest(c, "保存远程配置失败: "+err.Error())
		return
	}
	s.invalidateRemoteConfigCaches()
	s.triggerRemoteConfigPushAsync(req.GroupID, "remote_config_update")
	OK(c, row)
}

func (s *Server) handleUpdateRemoteConfig(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的配置 ID")
		return
	}
	var row model.AgentRemoteConfig
	if err := s.db.First(&row, id).Error; err != nil {
		NotFound(c, "配置项不存在")
		return
	}
	var req struct {
		Value       *string `json:"value"`
		ValueType   *string `json:"valueType"`
		Description *string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}
	if req.Value != nil {
		if err := validateRemoteConfigValue(row.CfgKey, *req.Value); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	if isOpsPasswordKey(row.CfgKey) {
		if req.Value != nil {
			hashed, err := hashOpsPasswordIfPlaintext(*req.Value)
			if err != nil {
				ServerError(c, err.Error())
				return
			}
			row.Value = hashed
		}
		row.ValueType = "string"
		if req.Description != nil {
			row.Description = *req.Description
		}
		row.UpdatedAt = time.Now().UTC()
		if row.CfgKey == "security.opsPassword" {
			// Migrate legacy key to security.opsPasswordHash without colliding with unique index
			var target model.AgentRemoteConfig
			if err := s.db.Where("group_id = ? AND cfg_key = ?", row.GroupID, "security.opsPasswordHash").First(&target).Error; err == nil {
				target.Value = row.Value
				target.ValueType = "string"
				if row.Description != "" {
					target.Description = row.Description
				}
				target.UpdatedAt = row.UpdatedAt
				_ = s.db.Save(&target).Error
				_ = s.db.Delete(&model.AgentRemoteConfig{}, row.ID).Error
				s.invalidateRemoteConfigCaches()
				s.triggerRemoteConfigPushAsync(target.GroupID, "remote_config_update")
				OK(c, target)
				return
			}
			row.CfgKey = "security.opsPasswordHash"
		}
		_ = s.db.Save(&row).Error
		s.invalidateRemoteConfigCaches()
		s.triggerRemoteConfigPushAsync(row.GroupID, "remote_config_update")
		OK(c, row)
		return
	}

	if req.Value != nil {
		row.Value = *req.Value
	}
	if req.ValueType != nil && *req.ValueType != "" {
		row.ValueType = *req.ValueType
	}
	if req.Description != nil {
		row.Description = *req.Description
	}
	row.UpdatedAt = time.Now().UTC()
	_ = s.db.Save(&row).Error
	s.invalidateRemoteConfigCaches()
	s.triggerRemoteConfigPushAsync(row.GroupID, "remote_config_update")
	OK(c, row)
}

func (s *Server) handleDeleteRemoteConfig(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的配置 ID")
		return
	}
	var row model.AgentRemoteConfig
	found := s.db.First(&row, id).Error == nil
	s.db.Delete(&model.AgentRemoteConfig{}, id)
	s.invalidateRemoteConfigCaches()
	if found {
		s.triggerRemoteConfigPushAsync(row.GroupID, "remote_config_update")
	}
	OKMsg(c, "配置已删除", nil)
}

// ======================== Wallpapers ========================

func (s *Server) handleListWallpapers(c *gin.Context) {
	var list []model.WallpaperAsset
	s.db.Order("id DESC").Find(&list)
	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	out := make([]map[string]any, 0, len(list))
	for _, w := range list {
		out = append(out, map[string]any{
			"id":        w.ID,
			"name":      w.Name,
			"fileName":  w.FileName,
			"fileSize":  w.FileSize,
			"sha256":    w.Sha256,
			"mimeType":  w.MimeType,
			"url":       fmt.Sprintf("%s/api/v1/agent/wallpaper-download/%d", baseURL, w.ID),
			"createdBy": w.CreatedBy,
			"createdAt": w.CreatedAt,
		})
	}
	OK(c, out)
}

func (s *Server) handleUploadWallpaper(c *gin.Context) {
	ua := getUserAccess(c)
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		BadRequest(c, "请上传壁纸图片文件 (field=file)")
		return
	}
	defer file.Close()

	wpDir := filepath.Join(s.cfg.Server.DataDir, "wallpapers")
	_ = os.MkdirAll(wpDir, 0o755)

	ext := filepath.Ext(header.Filename)
	if ext == "" {
		ext = ".jpg"
	}
	saveName := fmt.Sprintf("wp-%d-%s%s", time.Now().UnixNano(), auth.RandomHex(4), ext)
	savePath := filepath.Join(wpDir, saveName)

	out, err := os.Create(savePath)
	if err != nil {
		ServerError(c, "创建壁纸文件失败")
		return
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), file)
	_ = out.Close()
	if err != nil {
		_ = os.Remove(savePath)
		ServerError(c, "写入壁纸文件失败")
		return
	}

	name := strings.TrimSpace(c.PostForm("name"))
	if name == "" {
		name = header.Filename
	}
	asset := model.WallpaperAsset{
		Name:      name,
		FileName:  header.Filename,
		FilePath:  savePath,
		FileSize:  n,
		Sha256:    hex.EncodeToString(h.Sum(nil)),
		MimeType:  header.Header.Get("Content-Type"),
		CreatedBy: ua.User.Username,
	}
	if err := s.db.Create(&asset).Error; err != nil {
		_ = os.Remove(savePath)
		ServerError(c, "保存壁纸记录失败")
		return
	}
	OK(c, asset)
}

func (s *Server) handleDeleteWallpaper(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的壁纸 ID")
		return
	}
	var asset model.WallpaperAsset
	if err := s.db.First(&asset, id).Error; err == nil && asset.FilePath != "" {
		_ = os.Remove(asset.FilePath)
	}
	s.db.Delete(&model.WallpaperAsset{}, id)
	OKMsg(c, "壁纸已删除", nil)
}

func (s *Server) handleDispatchWallpaper(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		AssetID   uint   `json:"assetId" binding:"required"`
		DeviceIDs []uint `json:"deviceIds"`
		GroupID   uint   `json:"groupId"`
		Target    string `json:"target"` // both | home | lock
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请选择壁纸")
		return
	}
	var asset model.WallpaperAsset
	if err := s.db.First(&asset, req.AssetID).Error; err != nil {
		NotFound(c, "壁纸不存在")
		return
	}
	if req.Target == "" {
		req.Target = "both"
	}

	q := s.db.Model(&model.Device{}).Where("status >= 0")
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	if len(req.DeviceIDs) > 0 {
		q = q.Where("id IN ?", req.DeviceIDs)
	} else if req.GroupID > 0 {
		q = q.Where("group_id = ?", req.GroupID)
	}
	var devices []model.Device
	q.Find(&devices)

	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	wpURL := fmt.Sprintf("%s/api/v1/agent/wallpaper-download/%d", baseURL, asset.ID)

	sentNow := 0
	now := time.Now().UTC()
	for i := range devices {
		dev := &devices[i]
		wt := model.WallpaperTask{
			AssetID:  asset.ID,
			DeviceID: dev.ID,
			Target:   req.Target,
			Status:   "pending",
		}
		_ = s.db.Create(&wt).Error

		_, ok := s.dispatchCommandToDevice(dev, "set_wallpaper", map[string]any{
			"taskId":   wt.ID,
			"assetId":  asset.ID,
			"url":      wpURL,
			"sha256":   asset.Sha256,
			"target":   req.Target,
		}, ua.User.Username)
		if ok {
			sentNow++
			_ = s.db.Model(&wt).Updates(map[string]any{"status": "sent", "dispatched_at": now}).Error
		}
	}
	OK(c, gin.H{
		"total":   len(devices),
		"sentNow": sentNow,
	})
}
