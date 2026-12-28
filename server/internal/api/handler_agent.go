package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"gorm.io/gorm"
)

var agentWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// authenticateAgentDevice verifies X-Device-UUID + X-Device-Secret (or ?uuid=&secret=) against bcrypt DeviceSecretHash.
func (s *Server) authenticateAgentDevice(uuid, secret string) (*model.Device, error) {
	uuid = strings.TrimSpace(uuid)
	secret = strings.TrimSpace(secret)
	if uuid == "" || secret == "" {
		return nil, errors.New("missing device credentials")
	}
	var dev model.Device
	if err := s.db.Where("device_uuid = ?", uuid).First(&dev).Error; err != nil {
		return nil, errors.New("device not enrolled")
	}
	if dev.Status < 0 || dev.IsPermanentlyDeleted {
		return nil, errors.New("device is disabled")
	}
	if !auth.VerifyPassword(secret, dev.DeviceSecretHash) {
		return nil, errors.New("invalid device secret")
	}
	return &dev, nil
}

func (s *Server) authenticateAgentRequest(c *gin.Context) (*model.Device, bool) {
	uuid := c.GetHeader("X-Device-UUID")
	if uuid == "" {
		uuid = c.Query("uuid")
	}
	secret := c.GetHeader("X-Device-Secret")
	if secret == "" {
		secret = c.Query("secret")
	}
	dev, err := s.authenticateAgentDevice(uuid, secret)
	if err != nil {
		Unauthorized(c, err.Error())
		return nil, false
	}
	return dev, true
}

// resolveMarketName looks up marketName and cpuMarketName from DeviceMarketName table.
func (s *Server) resolveMarketName(modelName string) (string, string) {
	if strings.TrimSpace(modelName) == "" {
		return "", ""
	}
	var mn model.DeviceMarketName
	if err := s.db.Where("model_key = ?", modelName).First(&mn).Error; err == nil {
		return mn.MarketName, mn.CpuMarketName
	}
	return "", ""
}

// handleAgentEnroll exchanges a valid EnrollmentToken for a one-device-one-secret credential.
func (s *Server) handleAgentEnroll(c *gin.Context) {
	var req struct {
		DeviceUUID       string `json:"deviceUuid" binding:"required"`
		EnrollmentToken  string `json:"enrollmentToken" binding:"required"`
		Name             string `json:"name"`
		Manufacturer     string `json:"manufacturer"`
		Brand            string `json:"brand"`
		Model            string `json:"model"`
		CpuModel         string `json:"cpuModel"`
		CpuAbi           string `json:"cpuAbi"`
		AndroidVersion   string `json:"androidVersion"`
		SdkInt           int    `json:"sdkInt"`
		OsName           string `json:"osName"`
		OsVersion        string `json:"osVersion"`
		OsBuild          string `json:"osBuild"`
		ImeEnabled       *bool  `json:"imeEnabled"`
		ImeActive        *bool  `json:"imeActive"`
		ImeAutoSwitch    *bool  `json:"imeAutoSwitch"`
		TotalRamMB       int64  `json:"totalRamMb"`
		TotalStorageGB   int64  `json:"totalStorageGb"`
		ScreenResolution string `json:"screenResolution"`
		IMEI             string `json:"imei"`
		IMEI2            string `json:"imei2"`
		MEID             string `json:"meid"`
		SerialNumber     string `json:"serialNumber"`
		MacAddress       string `json:"macAddress"`
		AgentVersionCode int    `json:"agentVersionCode"`
		AgentVersionName string `json:"agentVersionName"`
		IsEnterpriseMode bool   `json:"isEnterpriseMode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "注册参数无效: "+err.Error())
		return
	}

	req.DeviceUUID = strings.TrimSpace(req.DeviceUUID)
	req.EnrollmentToken = strings.TrimSpace(req.EnrollmentToken)

	// 1. Validate EnrollmentToken
	var tok model.EnrollmentToken
	if err := s.db.Where("token = ?", req.EnrollmentToken).First(&tok).Error; err != nil {
		Unauthorized(c, "注册口令无效")
		return
	}
	if !tok.Enabled {
		Unauthorized(c, "注册口令已停用")
		return
	}
	if tok.ExpiresAt != nil && time.Now().UTC().After(*tok.ExpiresAt) {
		Unauthorized(c, "注册口令已过期")
		return
	}
	if tok.MaxUses > 0 && tok.UsedCount >= tok.MaxUses {
		Forbidden(c, "注册口令使用次数已达上限")
		return
	}

	// 2. Match existing device by UUID and/or IMEI (supports automatic dedup merge on factory reset!)
	var byUUID, byIMEI model.Device
	foundUUID := s.db.Where("device_uuid = ?", req.DeviceUUID).First(&byUUID).Error == nil
	foundIMEI := false
	if req.IMEI != "" {
		foundIMEI = s.db.Where("imei = ? OR imei2 = ?", req.IMEI, req.IMEI).First(&byIMEI).Error == nil
	}

	var target *model.Device
	if foundIMEI && foundUUID && byIMEI.ID != byUUID.ID {
		// Merge UUID record into IMEI survivor and adopt new UUID
		_ = s.mergeDevicesInternal(byIMEI.ID, byUUID.ID, req.DeviceUUID)
		_ = s.db.First(&byIMEI, byIMEI.ID)
		target = &byIMEI
	} else if foundUUID {
		target = &byUUID
	} else if foundIMEI {
		byIMEI.DeviceUUID = req.DeviceUUID
		target = &byIMEI
	}

	if target != nil && target.IsPermanentlyDeleted {
		Forbidden(c, "该设备已被管理员停用，拒绝自动重连，请在后台手动恢复")
		return
	}

	// 3. Issue fresh one-device-one-secret
	plainSecret := "pms_" + auth.RandomHex(24)
	secretHash, err := auth.HashPassword(plainSecret)
	if err != nil {
		ServerError(c, "生成设备密钥失败")
		return
	}

	marketName, cpuMarketName := s.resolveMarketName(req.Model)
	now := time.Now().UTC()

	if target == nil {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			if marketName != "" {
				name = marketName
			} else if req.Model != "" {
				name = req.Model
			} else {
				name = "Android-" + req.DeviceUUID[:minInt(8, len(req.DeviceUUID))]
			}
		}
		groupID := tok.GroupID
		if groupID == 0 {
			var defGrp model.DeviceGroup
			if err := s.db.Where("code = ?", "default").First(&defGrp).Error; err == nil {
				groupID = defGrp.ID
			}
		}
		dev := model.Device{
			DeviceUUID:       req.DeviceUUID,
			DeviceSecretHash: secretHash,
			Name:             name,
			GroupID:          groupID,
			Status:           1,
			Manufacturer:     req.Manufacturer,
			Brand:            req.Brand,
			Model:            req.Model,
			MarketName:       marketName,
			CpuModel:         req.CpuModel,
			CpuMarketName:    cpuMarketName,
			CpuAbi:           req.CpuAbi,
			AndroidVersion:   req.AndroidVersion,
			SdkInt:           req.SdkInt,
			OsName:           strings.TrimSpace(req.OsName),
			OsVersion:        strings.TrimSpace(req.OsVersion),
			OsBuild:          strings.TrimSpace(req.OsBuild),
			ImeEnabled:       req.ImeEnabled != nil && *req.ImeEnabled,
			ImeActive:        req.ImeActive != nil && *req.ImeActive,
			ImeAutoSwitch:    req.ImeAutoSwitch != nil && *req.ImeAutoSwitch,
			TotalRamMB:       req.TotalRamMB,
			TotalStorageGB:   req.TotalStorageGB,
			ScreenResolution: req.ScreenResolution,
			IMEI:             req.IMEI,
			IMEI2:            req.IMEI2,
			MEID:             req.MEID,
			SerialNumber:     req.SerialNumber,
			MacAddress:       req.MacAddress,
			AgentVersionCode: req.AgentVersionCode,
			AgentVersionName: req.AgentVersionName,
			AgentChannel:     "stable",
			IsEnterpriseMode: req.IsEnterpriseMode,
			AdbdPort:         5555,
			LastOnlineAt:     &now,
		}
		if err := s.db.Create(&dev).Error; err != nil {
			ServerError(c, "创建设备记录失败: "+err.Error())
			return
		}
		target = &dev
	} else {
		updates := map[string]any{
			"device_uuid":        req.DeviceUUID,
			"device_secret_hash": secretHash,
			"status":             1,
			"last_online_at":     now,
			"is_enterprise_mode": req.IsEnterpriseMode,
		}
		if req.Manufacturer != "" {
			updates["manufacturer"] = req.Manufacturer
		}
		if req.Brand != "" {
			updates["brand"] = req.Brand
		}
		if req.Model != "" {
			updates["model"] = req.Model
		}
		if marketName != "" {
			updates["market_name"] = marketName
		}
		if req.CpuModel != "" {
			updates["cpu_model"] = req.CpuModel
		}
		if cpuMarketName != "" {
			updates["cpu_market_name"] = cpuMarketName
		}
		if req.CpuAbi != "" {
			updates["cpu_abi"] = req.CpuAbi
		}
		if req.AndroidVersion != "" {
			updates["android_version"] = req.AndroidVersion
		}
		if req.SdkInt > 0 {
			updates["sdk_int"] = req.SdkInt
		}
		if v := strings.TrimSpace(req.OsName); v != "" {
			updates["os_name"] = v
		}
		if v := strings.TrimSpace(req.OsVersion); v != "" {
			updates["os_version"] = v
		}
		if v := strings.TrimSpace(req.OsBuild); v != "" {
			updates["os_build"] = v
		}
		if req.ImeEnabled != nil {
			updates["ime_enabled"] = *req.ImeEnabled
		}
		if req.ImeActive != nil {
			updates["ime_active"] = *req.ImeActive
		}
		if req.ImeAutoSwitch != nil {
			updates["ime_auto_switch"] = *req.ImeAutoSwitch
		}
		if req.TotalRamMB > 0 {
			updates["total_ram_mb"] = req.TotalRamMB
		}
		if req.TotalStorageGB > 0 {
			updates["total_storage_gb"] = req.TotalStorageGB
		}
		if req.ScreenResolution != "" {
			updates["screen_resolution"] = req.ScreenResolution
		}
		if req.IMEI != "" {
			updates["imei"] = req.IMEI
		}
		if req.IMEI2 != "" {
			updates["imei2"] = req.IMEI2
		}
		if req.MEID != "" {
			updates["meid"] = req.MEID
		}
		if req.SerialNumber != "" {
			updates["serial_number"] = req.SerialNumber
		}
		if req.MacAddress != "" {
			updates["mac_address"] = req.MacAddress
		}
		if req.AgentVersionCode > 0 {
			updates["agent_version_code"] = req.AgentVersionCode
		}
		if req.AgentVersionName != "" {
			updates["agent_version_name"] = req.AgentVersionName
		}
		if target.GroupID == 0 && tok.GroupID > 0 {
			updates["group_id"] = tok.GroupID
		}
		if err := s.db.Model(&model.Device{}).Where("id = ?", target.ID).Updates(updates).Error; err != nil {
			ServerError(c, "更新设备信息失败: "+err.Error())
			return
		}
		_ = s.db.First(target, target.ID)
	}

	_ = s.db.Model(&model.EnrollmentToken{}).Where("id = ?", tok.ID).
		Update("used_count", gorm.Expr("used_count + 1")).Error

	if s.portMgr != nil && target != nil && target.ID > 0 {
		s.portMgr.EnsureDevicePortIfAuto(target.ID)
	}

	groupName := ""
	if target.GroupID > 0 {
		var grp model.DeviceGroup
		if err := s.db.First(&grp, target.GroupID).Error; err == nil {
			groupName = grp.Name
		}
	}
	assetCode := strings.TrimSpace(target.AssetCode)
	if assetCode == "" {
		assetCode = strings.TrimSpace(target.McmsAssetCode)
	}

	profile := worker.BuildDeviceProfile(s.db, target, groupName)
	var quotaSnap worker.TrafficQuotaSnapshot
	if s.quotaGuard != nil {
		quotaSnap = s.quotaGuard.EvaluateDevice(target)
	}
	var cfgSnap worker.RemoteConfigSnapshot
	if s.cfgCache != nil {
		cfgSnap = s.cfgCache.Snapshot(target.GroupID)
	}

	OK(c, gin.H{
		"deviceId":            target.ID,
		"deviceUuid":          target.DeviceUUID,
		"deviceSecret":        plainSecret,
		"name":                target.Name,
		"deviceName":          target.Name,
		"assetCode":           assetCode,
		"groupId":             target.GroupID,
		"groupName":           groupName,
		"deviceProfile":       profile,
		"trafficQuota":        quotaSnap,
		"remoteConfig":        cfgSnap,
		"serverTime":          now.UnixMilli(),
		"tunnelPath":          "/api/v1/agent/tunnel",
		"heartbeatIntervalMs": target.HeartbeatIntervalMs,
	})
}

// handleAgentTunnel upgrades an authenticated Agent connection to a Smux v2 reverse tunnel over WebSocket.
func (s *Server) handleAgentTunnel(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}

	ws, err := agentWSUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	_ = s.hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
}

// handleAgentHeartbeatHTTP provides an optional HTTP fallback heartbeat endpoint.
func (s *Server) handleAgentHeartbeatHTTP(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil {
		BadRequest(c, "读取心跳数据失败")
		return
	}
	fakeSess := &tunnel.AgentSession{
		DeviceID:   dev.ID,
		DeviceUUID: dev.DeviceUUID,
	}
	ack, err := s.hbProc.ProcessHeartbeat(fakeSess, json.RawMessage(raw))
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, ack)
}

// handleAgentReportApps receives a full installed-app list snapshot when appListHash changed.
func (s *Server) handleAgentReportApps(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}
	var req struct {
		AppListHash string                 `json:"appListHash"`
		Apps        []worker.AppReportItem `json:"apps"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "应用清单格式无效: "+err.Error())
		return
	}
	evCount, err := worker.ApplyAppListSnapshot(s.db, dev, req.AppListHash, req.Apps)
	if err != nil {
		ServerError(c, "保存应用清单失败: "+err.Error())
		return
	}
	OK(c, gin.H{
		"appCount":   len(req.Apps),
		"eventCount": evCount,
	})
}

// handleAgentLatestApk checks whether a newer active Agent APK release is available.
func (s *Server) handleAgentLatestApk(c *gin.Context) {
	channel := strings.TrimSpace(c.Query("channel"))
	abi := strings.TrimSpace(c.Query("abi"))
	curCode, _ := strconv.Atoi(c.Query("currentVersionCode"))

	// If authenticated device provided, default channel/abi from device record
	if uuid := c.GetHeader("X-Device-UUID"); uuid != "" {
		if dev, err := s.authenticateAgentDevice(uuid, c.GetHeader("X-Device-Secret")); err == nil {
			if channel == "" {
				channel = dev.AgentChannel
			}
			if abi == "" {
				abi = dev.CpuAbi
			}
			if curCode == 0 {
				curCode = dev.AgentVersionCode
			}
		}
	}
	if strings.EqualFold(channel, "manual") || channel == "" {
		channel = "stable"
	}

	rel, err := s.otaSvc.PickActiveRelease(channel, abi)
	if err != nil {
		OK(c, gin.H{
			"hasUpdate": false,
		})
		return
	}

	baseURL := externalBaseURL(c, s.effectiveExternalURL())
	urls := s.otaSvc.ResolveReleaseDownloadURLs(rel, baseURL)
	OK(c, gin.H{
		"hasUpdate":           rel.VersionCode > curCode,
		"releaseId":           rel.ID,
		"packageName":         rel.PackageName,
		"versionCode":         rel.VersionCode,
		"versionName":         rel.VersionName,
		"channel":             rel.Channel,
		"abi":                 rel.Abi,
		"fileSize":            rel.FileSize,
		"sha256":              rel.Sha256,
		"signatureChecksum":   rel.SignatureChecksum,
		"releaseNotes":        rel.ReleaseNotes,
		"downloadUrl":         urls.PrimaryURL,
		"fallbackDownloadUrl": urls.FallbackURL,
		"localDownloadUrl":    urls.LocalURL,
	})
}

// handleAgentDownloadLatest streams the latest active (or newest cached) Agent APK binary directly,
// or redirects (302) to the accelerated cloud storage URL unless ?source=local is specified.
// If no local APK exists yet, performs a fast one-shot sync from PikachuCN/PhoneManagerV2 (or configured repo),
// and falls back to a 302 redirect to GitHub Releases.
func (s *Server) handleAgentDownloadLatest(c *gin.Context) {
	channel := strings.TrimSpace(c.Query("channel"))
	if channel == "" {
		channel = "stable"
	}
	abi := strings.TrimSpace(c.Query("abi"))
	forceLocal := strings.EqualFold(strings.TrimSpace(c.Query("source")), "local")

	findLocal := func() (*model.ApkRelease, bool) {
		if rel, err := s.otaSvc.PickActiveRelease(channel, abi); err == nil && rel != nil {
			if _, statErr := os.Stat(rel.FilePath); statErr == nil {
				return rel, true
			}
		}
		var latest model.ApkRelease
		if err := s.db.Where("is_agent_package = ?", true).Order("version_code DESC").First(&latest).Error; err == nil {
			if _, statErr := os.Stat(latest.FilePath); statErr == nil {
				return &latest, true
			}
		}
		return nil, false
	}

	rel, ok := findLocal()
	if !ok {
		syncCtx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		_, _ = s.otaSvc.SyncFromGitHubAuto(syncCtx, "auto-download", externalBaseURL(c, s.effectiveExternalURL()))
		cancel()
		rel, ok = findLocal()
	}

	if ok && rel != nil {
		if !forceLocal {
			urls := s.otaSvc.ResolveReleaseDownloadURLs(rel, externalBaseURL(c, s.effectiveExternalURL()))
			if urls.IsCloudPrimary && urls.PrimaryURL != "" {
				c.Redirect(http.StatusFound, urls.PrimaryURL)
				return
			}
		}
		dlName := rel.FileName
		if dlName == "" {
			dlName = fmt.Sprintf("PhoneManager-Agent-v%s.apk", rel.VersionName)
		}
		c.Header("X-Apk-Sha256", rel.Sha256)
		c.Header("X-Apk-Version-Name", rel.VersionName)
		c.Header("X-Apk-Version-Code", strconv.Itoa(rel.VersionCode))
		c.Header("Content-Type", "application/vnd.android.package-archive")
		c.FileAttachment(rel.FilePath, dlName)
		return
	}

	repo := s.otaSvc.GetAutomationConfig().GitHubRepo
	if strings.TrimSpace(repo) == "" {
		repo = ota.DefaultGitHubRepo
	}
	c.Redirect(http.StatusFound, fmt.Sprintf("https://github.com/%s/releases/latest", repo))
}

// handleAgentApkDownload streams the APK binary file with SHA-256 verification header.
// Publicly readable by release ID so both enrolled Agents and Android Enterprise QR zero-touch
// provisioning (before enrollment) can download the Agent APK cleanly.
func (s *Server) handleAgentApkDownload(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	var rel model.ApkRelease
	if err := s.db.First(&rel, id).Error; err != nil {
		NotFound(c, "APK 文件不存在")
		return
	}
	if _, err := os.Stat(rel.FilePath); err != nil {
		NotFound(c, "APK 磁盘文件已丢失")
		return
	}
	if strings.EqualFold(c.Query("format"), "base64") {
		raw, err := os.ReadFile(rel.FilePath)
		if err != nil {
			ServerError(c, "读取 APK 文件失败: "+err.Error())
			return
		}
		OK(c, gin.H{
			"fileName": rel.FileName,
			"fileSize": len(raw),
			"sha256":   rel.Sha256,
			"base64":   base64.StdEncoding.EncodeToString(raw),
		})
		return
	}
	c.Header("X-Apk-Sha256", rel.Sha256)
	c.Header("Content-Type", "application/vnd.android.package-archive")
	c.FileAttachment(rel.FilePath, rel.FileName)
}

func (s *Server) handleAgentWallpaperDownload(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的壁纸 ID")
		return
	}
	var asset model.WallpaperAsset
	if err := s.db.First(&asset, id).Error; err != nil {
		NotFound(c, "壁纸不存在")
		return
	}
	if _, err := os.Stat(asset.FilePath); err != nil {
		NotFound(c, "壁纸文件已丢失")
		return
	}
	c.Header("X-Wallpaper-Sha256", asset.Sha256)
	c.File(asset.FilePath)
}

// handleAgentCommandAck receives HTTP command execution acknowledgements.
func (s *Server) handleAgentCommandAck(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil {
		BadRequest(c, "读取请求失败")
		return
	}
	s.hbProc.HandleCommandAck(dev.ID, json.RawMessage(raw))
	OKMsg(c, "ok", nil)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
