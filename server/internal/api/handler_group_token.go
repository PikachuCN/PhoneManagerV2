package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
)

const enterpriseAdminComponent = "com.mcms.phonemanager.agent/.enterprise.EnterpriseAdminReceiver"

// ======================== Device Groups ========================

func (s *Server) handleListDeviceGroups(c *gin.Context) {
	ua := getUserAccess(c)
	q := s.db.Model(&model.DeviceGroup{})
	if !ua.Scope.All {
		if len(ua.Scope.AllowedGroupIDs) == 0 {
			OK(c, []model.DeviceGroup{})
			return
		}
		q = q.Where("id IN ?", ua.Scope.AllowedGroupIDs)
	}
	var list []model.DeviceGroup
	q.Order("sort_order ASC, id ASC").Find(&list)

	// Populate active device count per group
	type cntRow struct {
		GroupID uint
		Cnt     int64
	}
	var counts []cntRow
	s.db.Model(&model.Device{}).Select("group_id, COUNT(*) as cnt").Where("status >= 0").Group("group_id").Scan(&counts)
	cntMap := make(map[uint]int64, len(counts))
	for _, r := range counts {
		cntMap[r.GroupID] = r.Cnt
	}
	for i := range list {
		list[i].DeviceCount = cntMap[list[i].ID]
	}
	OK(c, list)
}

func (s *Server) handleGetDeviceGroup(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的分组 ID")
		return
	}
	if !ua.Scope.CanAccessGroup(id) {
		Forbidden(c, "无权访问该分组")
		return
	}
	var grp model.DeviceGroup
	if err := s.db.First(&grp, id).Error; err != nil {
		NotFound(c, "分组不存在")
		return
	}
	s.db.Model(&model.Device{}).Where("group_id = ? AND status >= 0", grp.ID).Count(&grp.DeviceCount)
	OK(c, grp)
}

func (s *Server) handleCreateDeviceGroup(c *gin.Context) {
	var req struct {
		Code        string `json:"code" binding:"required"`
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		Color       string `json:"color"`
		SortOrder   int    `json:"sortOrder"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写分组编码和名称")
		return
	}
	color := strings.TrimSpace(req.Color)
	if color == "" {
		color = "#1677ff"
	}
	grp := model.DeviceGroup{
		Code:        strings.TrimSpace(req.Code),
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		Color:       color,
		SortOrder:   req.SortOrder,
	}
	if err := s.db.Create(&grp).Error; err != nil {
		BadRequest(c, "创建分组失败（编码可能重复）: "+err.Error())
		return
	}
	OK(c, grp)
}

func (s *Server) handleUpdateDeviceGroup(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的分组 ID")
		return
	}
	var grp model.DeviceGroup
	if err := s.db.First(&grp, id).Error; err != nil {
		NotFound(c, "分组不存在")
		return
	}
	var req struct {
		Code        *string `json:"code"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Color       *string `json:"color"`
		SortOrder   *int    `json:"sortOrder"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	if req.Code != nil && strings.TrimSpace(*req.Code) != "" {
		grp.Code = strings.TrimSpace(*req.Code)
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		grp.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		grp.Description = strings.TrimSpace(*req.Description)
	}
	if req.Color != nil {
		grp.Color = strings.TrimSpace(*req.Color)
	}
	if req.SortOrder != nil {
		grp.SortOrder = *req.SortOrder
	}
	if err := s.db.Save(&grp).Error; err != nil {
		BadRequest(c, "更新分组失败: "+err.Error())
		return
	}
	OK(c, grp)
}

func (s *Server) handleDeleteDeviceGroup(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的分组 ID")
		return
	}
	var grp model.DeviceGroup
	if err := s.db.First(&grp, id).Error; err != nil {
		NotFound(c, "分组不存在")
		return
	}
	if grp.Code == "default" {
		BadRequest(c, "默认分组不可删除")
		return
	}
	var devCount int64
	s.db.Model(&model.Device{}).Where("group_id = ? AND status >= 0", id).Count(&devCount)
	if devCount > 0 {
		BadRequest(c, fmt.Sprintf("分组下仍有 %d 台设备，请先移出后再删除", devCount))
		return
	}
	s.db.Where("group_id = ?", id).Delete(&model.SysRoleGroup{})
	s.db.Delete(&model.DeviceGroup{}, id)
	OKMsg(c, "分组已删除", nil)
}

// ======================== Enrollment Tokens & Enterprise QR ========================

func (s *Server) handleListEnrollmentTokens(c *gin.Context) {
	ua := getUserAccess(c)
	q := s.db.Model(&model.EnrollmentToken{})
	if !ua.Scope.All {
		if len(ua.Scope.AllowedGroupIDs) == 0 {
			OK(c, []model.EnrollmentToken{})
			return
		}
		q = q.Where("group_id IN ?", ua.Scope.AllowedGroupIDs)
	}
	var list []model.EnrollmentToken
	q.Order("id DESC").Find(&list)

	var groups []model.DeviceGroup
	s.db.Find(&groups)
	gMap := make(map[uint]string, len(groups))
	for _, g := range groups {
		gMap[g.ID] = g.Name
	}
	for i := range list {
		list[i].GroupName = gMap[list[i].GroupID]
	}
	OK(c, list)
}

func (s *Server) handleGetEnrollmentToken(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的口令 ID")
		return
	}
	var row model.EnrollmentToken
	if err := s.db.First(&row, id).Error; err != nil {
		NotFound(c, "注册口令不存在")
		return
	}
	if !ua.Scope.CanAccessGroup(row.GroupID) {
		Forbidden(c, "无权访问该分组的注册口令")
		return
	}
	if row.GroupID > 0 {
		var grp model.DeviceGroup
		if err := s.db.First(&grp, row.GroupID).Error; err == nil {
			row.GroupName = grp.Name
		}
	}
	OK(c, row)
}

func (s *Server) handleCreateEnrollmentToken(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		Name      string     `json:"name" binding:"required"`
		Token     string     `json:"token"`
		GroupID   uint       `json:"groupId"`
		MaxUses   int        `json:"maxUses"`
		ExpiresAt *time.Time `json:"expiresAt"`
		Enabled   *bool      `json:"enabled"`
		Remark    string     `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写注册口令名称")
		return
	}
	if req.GroupID > 0 && !ua.Scope.CanAccessGroup(req.GroupID) {
		Forbidden(c, "无权为目标分组签发注册口令")
		return
	}
	tokenStr := strings.TrimSpace(req.Token)
	if tokenStr == "" {
		tokenStr = "PM-" + strings.ToUpper(auth.RandomHex(12))
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	row := model.EnrollmentToken{
		Name:      strings.TrimSpace(req.Name),
		Token:     tokenStr,
		GroupID:   req.GroupID,
		MaxUses:   req.MaxUses,
		ExpiresAt: req.ExpiresAt,
		Enabled:   enabled,
		Remark:    strings.TrimSpace(req.Remark),
		CreatedBy: ua.User.Username,
	}
	if err := s.db.Create(&row).Error; err != nil {
		BadRequest(c, "创建注册口令失败: "+err.Error())
		return
	}
	OK(c, row)
}

func (s *Server) handleUpdateEnrollmentToken(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的口令 ID")
		return
	}
	var row model.EnrollmentToken
	if err := s.db.First(&row, id).Error; err != nil {
		NotFound(c, "注册口令不存在")
		return
	}
	if !ua.Scope.CanAccessGroup(row.GroupID) {
		Forbidden(c, "无权修改该分组的注册口令")
		return
	}
	var req struct {
		Name      *string    `json:"name"`
		GroupID   *uint      `json:"groupId"`
		MaxUses   *int       `json:"maxUses"`
		ExpiresAt *time.Time `json:"expiresAt"`
		Enabled   *bool      `json:"enabled"`
		Remark    *string    `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	if req.GroupID != nil && !ua.Scope.CanAccessGroup(*req.GroupID) {
		Forbidden(c, "无权将注册口令调整到目标分组")
		return
	}
	if req.Name != nil {
		row.Name = strings.TrimSpace(*req.Name)
	}
	if req.GroupID != nil {
		row.GroupID = *req.GroupID
	}
	if req.MaxUses != nil {
		row.MaxUses = *req.MaxUses
	}
	if req.ExpiresAt != nil {
		row.ExpiresAt = req.ExpiresAt
	}
	if req.Enabled != nil {
		row.Enabled = *req.Enabled
	}
	if req.Remark != nil {
		row.Remark = strings.TrimSpace(*req.Remark)
	}
	if err := s.db.Save(&row).Error; err != nil {
		ServerError(c, "更新口令失败")
		return
	}
	OK(c, row)
}

func (s *Server) handleDeleteEnrollmentToken(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的口令 ID")
		return
	}
	var row model.EnrollmentToken
	if err := s.db.First(&row, id).Error; err != nil {
		NotFound(c, "注册口令不存在")
		return
	}
	if !ua.Scope.CanAccessGroup(row.GroupID) {
		Forbidden(c, "无权删除该分组的注册口令")
		return
	}
	s.db.Delete(&model.EnrollmentToken{}, id)
	OKMsg(c, "注册口令已删除", nil)
}

// handleEnterpriseQR generates the standard Android Enterprise Zero-Touch Provisioning QR JSON payload.
// Scanning this QR after tapping 6 times on the Android Welcome screen downloads & installs the Agent APK,
// activates Device Owner (EnterpriseAdminReceiver), connects WiFi, and passes serverUrl + enrollmentToken.
func (s *Server) handleEnterpriseQR(c *gin.Context) {
	var req struct {
		ServerURL         string   `json:"serverUrl"`
		ServerURLs        []string `json:"serverUrls"`
		EnrollmentToken   string   `json:"enrollmentToken"`
		TokenID           uint     `json:"tokenId"`
		ReleaseID         uint     `json:"releaseId"`
		DownloadSource    string   `json:"downloadSource"` // auto | cloud | local
		DownloadURL       string   `json:"downloadUrl"`
		SignatureChecksum string   `json:"signatureChecksum"`
		WifiSsid          string   `json:"wifiSsid"`
		WifiPassword      string   `json:"wifiPassword"`
		WifiSecurityType  string   `json:"wifiSecurityType"` // WPA | WEP | NONE | EAP
		WifiHidden        bool     `json:"wifiHidden"`
		TimeZone          string   `json:"timeZone"`
		Locale            string   `json:"locale"`
		SkipEncryption    *bool    `json:"skipEncryption"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}

	reqServerURLs := ota.NormalizeServerURLList(req.ServerURLs)
	serverURL := strings.TrimRight(strings.TrimSpace(req.ServerURL), "/")
	if serverURL == "" && len(reqServerURLs) > 0 {
		serverURL = reqServerURLs[0]
	}
	if serverURL == "" {
		serverURL = externalBaseURL(c, s.effectiveExternalURL())
	}
	effectiveServerURLs := []string{}
	if len(reqServerURLs) > 0 {
		combined := make([]string, 0, len(reqServerURLs)+1)
		if serverURL != "" {
			hasPrimary := false
			for _, u := range reqServerURLs {
				if strings.EqualFold(u, serverURL) {
					hasPrimary = true
					break
				}
			}
			if !hasPrimary {
				combined = append(combined, serverURL)
			}
		}
		combined = append(combined, reqServerURLs...)
		effectiveServerURLs = ota.NormalizeServerURLList(combined)
	}

	enrollToken := strings.TrimSpace(req.EnrollmentToken)
	if enrollToken == "" && req.TokenID > 0 {
		var tok model.EnrollmentToken
		if err := s.db.First(&tok, req.TokenID).Error; err == nil {
			enrollToken = tok.Token
		}
	}
	if enrollToken == "" {
		var tok model.EnrollmentToken
		if err := s.db.Where("enabled = ?", true).Order("id ASC").First(&tok).Error; err == nil {
			enrollToken = tok.Token
		}
	}
	if enrollToken == "" {
		BadRequest(c, "请选择或填写有效的注册口令")
		return
	}

	downloadURL := strings.TrimSpace(req.DownloadURL)
	sigChecksum := strings.TrimSpace(req.SignatureChecksum)
	downloadSource := strings.ToLower(strings.TrimSpace(req.DownloadSource))
	if downloadSource == "" {
		downloadSource = "auto"
	}

	var rel model.ApkRelease
	var hasRel bool
	if req.ReleaseID > 0 {
		hasRel = s.db.First(&rel, req.ReleaseID).Error == nil
	} else if activeRel, err := s.otaSvc.PickActiveRelease("stable", "universal"); err == nil {
		rel = *activeRel
		hasRel = true
	} else {
		hasRel = s.db.Where("is_agent_package = ?", true).Order("version_code DESC").First(&rel).Error == nil
	}

	localDownloadURL := ""
	cloudDownloadURL := ""
	downloadSourceUsed := "local"
	if hasRel {
		urls := s.otaSvc.ResolveReleaseDownloadURLs(&rel, serverURL)
		localDownloadURL = urls.LocalURL
		cloudDownloadURL = urls.CloudURL
		if downloadURL != "" {
			downloadSourceUsed = "custom"
		} else {
			switch downloadSource {
			case "local":
				downloadURL = localDownloadURL
				downloadSourceUsed = "local"
			case "cloud":
				if cloudDownloadURL != "" {
					downloadURL = cloudDownloadURL
					downloadSourceUsed = "cloud"
				} else {
					downloadURL = localDownloadURL
					downloadSourceUsed = "local"
				}
			default: // auto
				if urls.IsCloudPrimary && cloudDownloadURL != "" {
					downloadURL = cloudDownloadURL
					downloadSourceUsed = "cloud"
				} else {
					downloadURL = localDownloadURL
					downloadSourceUsed = "local"
				}
			}
		}
	} else if downloadURL != "" {
		downloadSourceUsed = "custom"
	}

	ksInfo := s.otaSvc.GetKeystoreInfo()
	if sigChecksum == "" && hasRel {
		sigChecksum = rel.SignatureChecksum
	}
	if sigChecksum == "" && ksInfo.Configured && ksInfo.SignatureChecksum != "" {
		sigChecksum = ksInfo.SignatureChecksum
	}
	signatureMatched := ksInfo.Configured && ksInfo.SignatureChecksum != "" && sigChecksum != "" && sigChecksum == ksInfo.SignatureChecksum

	skipEnc := true
	if req.SkipEncryption != nil {
		skipEnc = *req.SkipEncryption
	}
	tz := strings.TrimSpace(req.TimeZone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	locale := strings.TrimSpace(req.Locale)
	if locale == "" {
		locale = "zh_CN"
	}

	adminExtras := map[string]any{
		"serverUrl":       serverURL,
		"enrollmentToken": enrollToken,
	}
	if len(effectiveServerURLs) > 0 {
		adminExtras["serverUrls"] = strings.Join(effectiveServerURLs, ",")
	}

	qrPayload := map[string]any{
		"android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME":            enterpriseAdminComponent,
		"android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION": downloadURL,
		"android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM":        sigChecksum,
		"android.app.extra.PROVISIONING_SKIP_ENCRYPTION":                        skipEnc,
		"android.app.extra.PROVISIONING_LEAVE_ALL_SYSTEM_APPS_ENABLED":          true,
		"android.app.extra.PROVISIONING_TIME_ZONE":                              tz,
		"android.app.extra.PROVISIONING_LOCALE":                                 locale,
		"android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE":                    adminExtras,
	}

	if strings.TrimSpace(req.WifiSsid) != "" {
		qrPayload["android.app.extra.PROVISIONING_WIFI_SSID"] = strings.TrimSpace(req.WifiSsid)
		sec := strings.ToUpper(strings.TrimSpace(req.WifiSecurityType))
		if sec == "" {
			if req.WifiPassword != "" {
				sec = "WPA"
			} else {
				sec = "NONE"
			}
		}
		qrPayload["android.app.extra.PROVISIONING_WIFI_SECURITY_TYPE"] = sec
		if req.WifiPassword != "" {
			qrPayload["android.app.extra.PROVISIONING_WIFI_PASSWORD"] = req.WifiPassword
		}
		if req.WifiHidden {
			qrPayload["android.app.extra.PROVISIONING_WIFI_HIDDEN"] = true
		}
	}

	rawBytes, _ := json.Marshal(qrPayload)
	resp := gin.H{
		"qrJson":             string(rawBytes),
		"payload":            qrPayload,
		"componentName":      enterpriseAdminComponent,
		"downloadUrl":        downloadURL,
		"downloadSourceUsed": downloadSourceUsed,
		"cloudDownloadUrl":   cloudDownloadURL,
		"localDownloadUrl":   localDownloadURL,
		"signatureChecksum":  sigChecksum,
		"signatureMatched":   signatureMatched,
		"serverUrl":          serverURL,
		"serverUrls":         effectiveServerURLs,
		"enrollmentToken":    enrollToken,
	}
	if hasRel {
		resp["releaseId"] = rel.ID
		resp["versionName"] = rel.VersionName
	}
	OK(c, resp)
}
