package api

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"gorm.io/gorm"
)

// ======================== Dashboard & System ========================

func (s *Server) handleSystemVersion(c *gin.Context) {
	brand := s.bootstrapSiteView()
	OK(c, gin.H{
		"name":                 "PhoneManager v2",
		"version":              s.buildInfo.Version,
		"commit":               s.buildInfo.Commit,
		"buildTime":            s.buildInfo.BuildTime,
		"goVersion":            runtime.Version(),
		"dbDriver":             s.store.Driver,
		"uptimeSec":            int64(time.Since(s.startedAt).Seconds()),
		"setupRequired":        false,
		"siteName":             brand.SiteName,
		"siteSubtitle":         brand.SiteSubtitle,
		"siteFooter":           brand.SiteFooter,
		"loginShowApkDownload": brand.LoginShowApkDownload,
	})
}

func (s *Server) handleServerInfo(c *gin.Context) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	activeSocks, totalTx, totalRx := s.socksSrv.Stats()

	OK(c, gin.H{
		"version":             s.buildInfo.Version,
		"commit":              s.buildInfo.Commit,
		"buildTime":           s.buildInfo.BuildTime,
		"goVersion":           runtime.Version(),
		"os":                  runtime.GOOS,
		"arch":                runtime.GOARCH,
		"numCpu":              runtime.NumCPU(),
		"goroutines":          runtime.NumGoroutine(),
		"memAllocMB":          float64(mem.Alloc) / (1024 * 1024),
		"memSysMB":            float64(mem.Sys) / (1024 * 1024),
		"numGC":               mem.NumGC,
		"dbDriver":            s.store.Driver,
		"uptimeSec":           int64(time.Since(s.startedAt).Seconds()),
		"startedAt":           s.startedAt,
		"onlineTunnels":       s.hub.OnlineCount(),
		"totalSmuxStreams":    s.hub.TotalActiveStreams(),
		"socks5UnifiedAddr":   s.cfg.Socks5.UnifiedAddr,
		"socks5ActivePorts":   s.portMgr.ActivePortCount(),
		"socks5ActiveConns":   activeSocks + s.portMgr.TotalActiveConns(),
		"socks5TotalTxBytes":  totalTx,
		"socks5TotalRxBytes":  totalRx,
	})
}

func (s *Server) handleDashboardOverview(c *gin.Context) {
	ua := getUserAccess(c)
	qDev := s.db.Model(&model.Device{}).Where("status >= 0")
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	var devices []model.Device
	qDev.Find(&devices)

	var onlineCount, cellularCount, enterpriseCount, mcmsBoundCount int
	verMap := make(map[string]int)
	mcmsStatusMap := make(map[string]int)
	devIDs := make([]uint, 0, len(devices))

	for _, d := range devices {
		devIDs = append(devIDs, d.ID)
		if s.hub.IsOnline(d.DeviceUUID) {
			onlineCount++
			if d.CellularReady {
				cellularCount++
			}
		}
		if d.IsEnterpriseMode {
			enterpriseCount++
		}
		if d.McmsPhoneID > 0 || d.McmsAssetCode != "" {
			mcmsBoundCount++
			st := d.McmsAssetStatus
			if st == "" {
				st = "bound"
			}
			mcmsStatusMap[st]++
		} else {
			mcmsStatusMap["unbound"]++
		}
		v := d.AgentVersionName
		if v == "" {
			v = "未知"
		}
		verMap[v]++
	}

	// 30-day traffic split chart
	sinceDate := time.Now().AddDate(0, 0, -29).Format("2006-01-02")
	todayStr := time.Now().Format("2006-01-02")
	type dailyAgg struct {
		Date        string `json:"date"`
		ProxyBytes  int64  `json:"proxyBytes"`
		SystemBytes int64  `json:"systemBytes"`
		MobileBytes int64  `json:"mobileBytes"`
	}
	var trafficTrend []dailyAgg
	var todayProxyBytes int64
	if len(devIDs) > 0 {
		s.db.Model(&model.DeviceTrafficDaily{}).
			Select("date, SUM(proxy_tx_bytes + proxy_rx_bytes) as proxy_bytes, SUM(apk_download_bytes + log_upload_bytes) as system_bytes, SUM(mobile_tx_bytes + mobile_rx_bytes) as mobile_bytes").
			Where("device_id IN ? AND date >= ?", devIDs, sinceDate).
			Group("date").
			Order("date ASC").
			Scan(&trafficTrend)
		for _, t := range trafficTrend {
			if t.Date == todayStr {
				todayProxyBytes = t.ProxyBytes
			}
		}
	}

	// Recent unacknowledged alerts & count
	alertQ := s.db.Model(&model.AlertHistory{})
	if !ua.Scope.All {
		if len(ua.Scope.AllowedGroupIDs) == 0 {
			alertQ = alertQ.Where("1 = 0")
		} else {
			alertQ = alertQ.Where("group_id IN ?", ua.Scope.AllowedGroupIDs)
		}
	}
	var unackAlerts int64
	alertQ.Session(&gormSession).Where("acknowledged = ?", false).Count(&unackAlerts)
	var recentAlerts []model.AlertHistory
	alertQ.Session(&gormSession).Order("id DESC").Limit(10).Find(&recentAlerts)

	verDist := make([]map[string]any, 0, len(verMap))
	for k, v := range verMap {
		verDist = append(verDist, map[string]any{"version": k, "count": v})
	}
	mcmsDist := make([]map[string]any, 0, len(mcmsStatusMap))
	for k, v := range mcmsStatusMap {
		mcmsDist = append(mcmsDist, map[string]any{"status": k, "count": v})
	}

	OK(c, gin.H{
		"totalDevices":        len(devices),
		"onlineDevices":       onlineCount,
		"offlineDevices":      len(devices) - onlineCount,
		"cellularReady":       cellularCount,
		"enterpriseDevices":   enterpriseCount,
		"mcmsBoundDevices":    mcmsBoundCount,
		"todayProxyBytes":     todayProxyBytes,
		"unacknowledgedAlert": unackAlerts,
		"activeProxyPorts":    s.portMgr.ActivePortCount(),
		"trafficTrend":        trafficTrend,
		"versionDistribution": verDist,
		"mcmsDistribution":    mcmsDist,
		"recentAlerts":        recentAlerts,
	})
}

func (s *Server) handleGlobalPurge(c *gin.Context) {
	var req struct {
		Confirm       string `json:"confirm" binding:"required"`
		RetentionDays int    `json:"retentionDays"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Confirm) != "PURGE" {
		BadRequest(c, "请输入确认词 PURGE 后再执行全局清理")
		return
	}
	stats, err := worker.PurgeGlobalData(s.db, req.RetentionDays)
	if err != nil {
		ServerError(c, "执行数据清理失败: "+err.Error())
		return
	}
	OK(c, stats)
}

// ======================== Users ========================

func (s *Server) handleListUsers(c *gin.Context) {
	var users []model.SysUser
	s.db.Order("id DESC").Find(&users)

	var userRoles []model.SysUserRole
	s.db.Find(&userRoles)
	var roles []model.SysRole
	s.db.Find(&roles)
	roleMap := make(map[uint]model.SysRole, len(roles))
	for _, r := range roles {
		roleMap[r.ID] = r
	}
	urMap := make(map[uint][]uint)
	for _, ur := range userRoles {
		urMap[ur.UserID] = append(urMap[ur.UserID], ur.RoleID)
	}
	for i := range users {
		users[i].RoleIDs = urMap[users[i].ID]
		for _, rid := range users[i].RoleIDs {
			if r, ok := roleMap[rid]; ok {
				users[i].Roles = append(users[i].Roles, r)
			}
		}
	}
	OK(c, users)
}

func (s *Server) handleGetUser(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的用户 ID")
		return
	}
	access, err := auth.LoadUserAccess(s.db, id)
	if err != nil {
		NotFound(c, "用户不存在")
		return
	}
	OK(c, s.buildUserProfile(access))
}

func (s *Server) handleCreateUser(c *gin.Context) {
	var req struct {
		Username     string `json:"username" binding:"required"`
		Password     string `json:"password" binding:"required"`
		DisplayName  string `json:"displayName"`
		Email        string `json:"email"`
		Phone        string `json:"phone"`
		Status       *int   `json:"status"`
		IsSuperAdmin bool   `json:"isSuperAdmin"`
		RoleIDs      []uint `json:"roleIds"`
		Remark       string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写用户名和密码")
		return
	}
	if len(req.Password) < 6 {
		BadRequest(c, "密码长度至少 6 位")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		ServerError(c, "密码加密失败")
		return
	}
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	user := model.SysUser{
		Username:     strings.TrimSpace(req.Username),
		PasswordHash: hash,
		DisplayName:  strings.TrimSpace(req.DisplayName),
		Email:        strings.TrimSpace(req.Email),
		Phone:        strings.TrimSpace(req.Phone),
		Status:       status,
		IsSuperAdmin: req.IsSuperAdmin,
		Remark:       strings.TrimSpace(req.Remark),
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		for _, rid := range req.RoleIDs {
			_ = tx.Create(&model.SysUserRole{UserID: user.ID, RoleID: rid}).Error
		}
		return nil
	}); err != nil {
		BadRequest(c, "创建用户失败（用户名可能重复）: "+err.Error())
		return
	}
	user.RoleIDs = req.RoleIDs
	OK(c, user)
}

func (s *Server) handleUpdateUser(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的用户 ID")
		return
	}
	var user model.SysUser
	if err := s.db.First(&user, id).Error; err != nil {
		NotFound(c, "用户不存在")
		return
	}
	var req struct {
		DisplayName  *string `json:"displayName"`
		Email        *string `json:"email"`
		Phone        *string `json:"phone"`
		Status       *int    `json:"status"`
		IsSuperAdmin *bool   `json:"isSuperAdmin"`
		Password     *string `json:"password"`
		RoleIDs      *[]uint `json:"roleIds"`
		Remark       *string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	if req.DisplayName != nil {
		user.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	if req.Email != nil {
		user.Email = strings.TrimSpace(*req.Email)
	}
	if req.Phone != nil {
		user.Phone = strings.TrimSpace(*req.Phone)
	}
	if req.Status != nil {
		if user.Username == "admin" && *req.Status != 1 {
			BadRequest(c, "内置 admin 账号不可停用")
			return
		}
		user.Status = *req.Status
	}
	if req.IsSuperAdmin != nil && user.Username != "admin" {
		user.IsSuperAdmin = *req.IsSuperAdmin
	}
	if req.Password != nil && len(*req.Password) >= 6 {
		if hash, err := auth.HashPassword(*req.Password); err == nil {
			user.PasswordHash = hash
		}
	}
	if req.Remark != nil {
		user.Remark = strings.TrimSpace(*req.Remark)
	}

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&user).Error; err != nil {
			return err
		}
		if req.RoleIDs != nil {
			tx.Where("user_id = ?", user.ID).Delete(&model.SysUserRole{})
			for _, rid := range *req.RoleIDs {
				_ = tx.Create(&model.SysUserRole{UserID: user.ID, RoleID: rid}).Error
			}
		}
		return nil
	}); err != nil {
		ServerError(c, "更新用户失败")
		return
	}
	access, _ := auth.LoadUserAccess(s.db, user.ID)
	OK(c, s.buildUserProfile(access))
}

func (s *Server) handleResetUserPassword(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的用户 ID")
		return
	}
	var req struct {
		NewPassword string `json:"newPassword" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.NewPassword) < 6 {
		BadRequest(c, "新密码长度至少 6 位")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		ServerError(c, "密码加密失败")
		return
	}
	s.db.Model(&model.SysUser{}).Where("id = ?", id).Update("password_hash", hash)
	OKMsg(c, "密码已重置", nil)
}

func (s *Server) handleDeleteUser(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的用户 ID")
		return
	}
	var user model.SysUser
	if err := s.db.First(&user, id).Error; err != nil {
		NotFound(c, "用户不存在")
		return
	}
	if user.Username == "admin" {
		BadRequest(c, "内置 admin 账号不可删除")
		return
	}
	s.db.Where("user_id = ?", id).Delete(&model.SysUserRole{})
	s.db.Where("user_id = ?", id).Delete(&model.SysPasskey{})
	s.db.Delete(&model.SysUser{}, id)
	OKMsg(c, "用户已删除", nil)
}

// ======================== Roles & Permissions ========================

func (s *Server) handleListPermissions(c *gin.Context) {
	var perms []model.SysPermission
	s.db.Order("sort_order ASC, id ASC").Find(&perms)
	OK(c, perms)
}

func (s *Server) hydrateRoles(roles []model.SysRole) {
	var rps []model.SysRolePermission
	s.db.Find(&rps)
	var rgs []model.SysRoleGroup
	s.db.Find(&rgs)

	pMap := make(map[uint][]string)
	for _, rp := range rps {
		pMap[rp.RoleID] = append(pMap[rp.RoleID], rp.PermissionCode)
	}
	gMap := make(map[uint][]uint)
	for _, rg := range rgs {
		gMap[rg.RoleID] = append(gMap[rg.RoleID], rg.GroupID)
	}
	for i := range roles {
		roles[i].PermissionCodes = pMap[roles[i].ID]
		roles[i].GroupIDs = gMap[roles[i].ID]
	}
}

func (s *Server) handleListRoles(c *gin.Context) {
	var roles []model.SysRole
	s.db.Order("id ASC").Find(&roles)
	s.hydrateRoles(roles)
	OK(c, roles)
}

func (s *Server) handleGetRole(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的角色 ID")
		return
	}
	var role model.SysRole
	if err := s.db.First(&role, id).Error; err != nil {
		NotFound(c, "角色不存在")
		return
	}
	slice := []model.SysRole{role}
	s.hydrateRoles(slice)
	OK(c, slice[0])
}

func (s *Server) handleCreateRole(c *gin.Context) {
	var req struct {
		Code            string   `json:"code" binding:"required"`
		Name            string   `json:"name" binding:"required"`
		Description     string   `json:"description"`
		DataScope       string   `json:"dataScope"`
		PermissionCodes []string `json:"permissionCodes"`
		GroupIDs        []uint   `json:"groupIds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写角色编码与名称")
		return
	}
	if req.DataScope != "custom_groups" {
		req.DataScope = "all"
	}
	role := model.SysRole{
		Code:        strings.TrimSpace(req.Code),
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		DataScope:   req.DataScope,
		Status:      1,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		for _, code := range req.PermissionCodes {
			_ = tx.Create(&model.SysRolePermission{RoleID: role.ID, PermissionCode: code}).Error
		}
		if role.DataScope == "custom_groups" {
			for _, gid := range req.GroupIDs {
				_ = tx.Create(&model.SysRoleGroup{RoleID: role.ID, GroupID: gid}).Error
			}
		}
		return nil
	}); err != nil {
		BadRequest(c, "创建角色失败（编码可能重复）: "+err.Error())
		return
	}
	role.PermissionCodes = req.PermissionCodes
	role.GroupIDs = req.GroupIDs
	OK(c, role)
}

func (s *Server) handleUpdateRole(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的角色 ID")
		return
	}
	var role model.SysRole
	if err := s.db.First(&role, id).Error; err != nil {
		NotFound(c, "角色不存在")
		return
	}
	var req struct {
		Name            *string   `json:"name"`
		Description     *string   `json:"description"`
		DataScope       *string   `json:"dataScope"`
		Status          *int      `json:"status"`
		PermissionCodes *[]string `json:"permissionCodes"`
		GroupIDs        *[]uint   `json:"groupIds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	if req.Name != nil {
		role.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		role.Description = strings.TrimSpace(*req.Description)
	}
	if req.DataScope != nil && (*req.DataScope == "all" || *req.DataScope == "custom_groups") {
		role.DataScope = *req.DataScope
	}
	if req.Status != nil {
		role.Status = *req.Status
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&role).Error; err != nil {
			return err
		}
		if req.PermissionCodes != nil {
			tx.Where("role_id = ?", role.ID).Delete(&model.SysRolePermission{})
			for _, code := range *req.PermissionCodes {
				_ = tx.Create(&model.SysRolePermission{RoleID: role.ID, PermissionCode: code}).Error
			}
		}
		if req.GroupIDs != nil {
			tx.Where("role_id = ?", role.ID).Delete(&model.SysRoleGroup{})
			if role.DataScope == "custom_groups" {
				for _, gid := range *req.GroupIDs {
					_ = tx.Create(&model.SysRoleGroup{RoleID: role.ID, GroupID: gid}).Error
				}
			}
		}
		return nil
	}); err != nil {
		ServerError(c, "更新角色失败")
		return
	}
	slice := []model.SysRole{role}
	s.hydrateRoles(slice)
	OK(c, slice[0])
}

func (s *Server) handleDeleteRole(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的角色 ID")
		return
	}
	var role model.SysRole
	if err := s.db.First(&role, id).Error; err != nil {
		NotFound(c, "角色不存在")
		return
	}
	if role.IsSystem {
		BadRequest(c, "系统内置角色不可删除")
		return
	}
	s.db.Where("role_id = ?", id).Delete(&model.SysUserRole{})
	s.db.Where("role_id = ?", id).Delete(&model.SysRolePermission{})
	s.db.Where("role_id = ?", id).Delete(&model.SysRoleGroup{})
	s.db.Delete(&model.SysRole{}, id)
	OKMsg(c, "角色已删除", nil)
}

// ======================== Alerts ========================

func (s *Server) handleListAlertRules(c *gin.Context) {
	var list []model.AlertRule
	s.db.Order("id DESC").Find(&list)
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

func (s *Server) handleGetAlertRule(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的规则 ID")
		return
	}
	var rule model.AlertRule
	if err := s.db.First(&rule, id).Error; err != nil {
		NotFound(c, "告警规则不存在")
		return
	}
	OK(c, rule)
}

func (s *Server) handleCreateAlertRule(c *gin.Context) {
	var req model.AlertRule
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" || req.RuleType == "" {
		BadRequest(c, "请填写告警规则名称和类型")
		return
	}
	if req.CooldownMinutes <= 0 {
		req.CooldownMinutes = 30
	}
	if req.Channel == "" {
		req.Channel = "webhook"
	}
	if err := s.db.Create(&req).Error; err != nil {
		ServerError(c, "创建告警规则失败")
		return
	}
	OK(c, req)
}

func (s *Server) handleUpdateAlertRule(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的规则 ID")
		return
	}
	var existing model.AlertRule
	if err := s.db.First(&existing, id).Error; err != nil {
		NotFound(c, "告警规则不存在")
		return
	}
	var req model.AlertRule
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	req.ID = existing.ID
	req.CreatedAt = existing.CreatedAt
	if req.CooldownMinutes <= 0 {
		req.CooldownMinutes = 30
	}
	_ = s.db.Save(&req).Error
	OK(c, req)
}

func (s *Server) handleDeleteAlertRule(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的规则 ID")
		return
	}
	s.db.Delete(&model.AlertRule{}, id)
	OKMsg(c, "告警规则已删除", nil)
}

func (s *Server) handleTestAlertRule(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的规则 ID")
		return
	}
	var rule model.AlertRule
	if err := s.db.First(&rule, id).Error; err != nil {
		NotFound(c, "告警规则不存在")
		return
	}
	if err := s.alertEval.SendWebhook(c.Request.Context(), rule.Channel, rule.WebhookURL, rule.WebhookSecret, rule.Name, "warning", "这是一条来自 PhoneManager v2 的告警通道连通性测试消息。"); err != nil {
		BadRequest(c, "Webhook 测试推送失败: "+err.Error())
		return
	}
	OKMsg(c, "测试通知已发送", nil)
}

func (s *Server) handleListAlertHistory(c *gin.Context) {
	ua := getUserAccess(c)
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.AlertHistory{})
	if !ua.Scope.All {
		if len(ua.Scope.AllowedGroupIDs) == 0 {
			OK(c, PageData{List: []model.AlertHistory{}, Total: 0, Page: page, PageSize: pageSize})
			return
		}
		q = q.Where("group_id IN ?", ua.Scope.AllowedGroupIDs)
	}
	if rt := strings.TrimSpace(c.Query("ruleType")); rt != "" {
		q = q.Where("rule_type = ?", rt)
	}
	if ack := strings.ToLower(strings.TrimSpace(c.Query("acknowledged"))); ack == "true" || ack == "false" {
		q = q.Where("acknowledged = ?", ack == "true")
	}
	var total int64
	q.Count(&total)
	var list []model.AlertHistory
	q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

func (s *Server) handleAckAlertHistory(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的告警记录 ID")
		return
	}
	var hist model.AlertHistory
	if err := s.db.First(&hist, id).Error; err != nil {
		NotFound(c, "告警记录不存在")
		return
	}
	if !ua.Scope.CanAccessGroup(hist.GroupID) {
		Forbidden(c, "无权确认该分组的告警记录")
		return
	}
	now := time.Now().UTC()
	s.db.Model(&model.AlertHistory{}).Where("id = ?", id).Updates(map[string]any{
		"acknowledged":    true,
		"acknowledged_by": ua.User.Username,
		"acknowledged_at": now,
	})
	OKMsg(c, "告警已确认", nil)
}

// ======================== Market Names ========================

func (s *Server) handleListMarketNames(c *gin.Context) {
	q := s.db.Model(&model.DeviceMarketName{})
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("model_key LIKE ? OR market_name LIKE ? OR cpu_market_name LIKE ? OR brand LIKE ?", like, like, like, like)
	}
	var list []model.DeviceMarketName
	q.Order("id DESC").Find(&list)
	OK(c, list)
}

func (s *Server) handleGetMarketName(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的 ID")
		return
	}
	var mn model.DeviceMarketName
	if err := s.db.First(&mn, id).Error; err != nil {
		NotFound(c, "记录不存在")
		return
	}
	OK(c, mn)
}

func (s *Server) handleCreateMarketName(c *gin.Context) {
	var req model.DeviceMarketName
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ModelKey) == "" {
		BadRequest(c, "请填写内部型号 modelKey")
		return
	}
	req.ModelKey = strings.TrimSpace(req.ModelKey)
	if err := s.db.Create(&req).Error; err != nil {
		BadRequest(c, "新增机型映射失败（modelKey 可能已存在）: "+err.Error())
		return
	}
	// Backfill matching devices
	s.db.Model(&model.Device{}).Where("model = ?", req.ModelKey).Updates(map[string]any{
		"market_name":     req.MarketName,
		"cpu_market_name": req.CpuMarketName,
	})
	OK(c, req)
}

func (s *Server) handleUpdateMarketName(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的 ID")
		return
	}
	var existing model.DeviceMarketName
	if err := s.db.First(&existing, id).Error; err != nil {
		NotFound(c, "记录不存在")
		return
	}
	var req model.DeviceMarketName
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数无效")
		return
	}
	existing.ModelKey = strings.TrimSpace(req.ModelKey)
	existing.MarketName = strings.TrimSpace(req.MarketName)
	existing.CpuMarketName = strings.TrimSpace(req.CpuMarketName)
	existing.Brand = strings.TrimSpace(req.Brand)
	_ = s.db.Save(&existing).Error
	s.db.Model(&model.Device{}).Where("model = ?", existing.ModelKey).Updates(map[string]any{
		"market_name":     existing.MarketName,
		"cpu_market_name": existing.CpuMarketName,
	})
	OK(c, existing)
}

func (s *Server) handleDeleteMarketName(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的 ID")
		return
	}
	s.db.Delete(&model.DeviceMarketName{}, id)
	OKMsg(c, "已删除", nil)
}

// ======================== Backups ========================

func (s *Server) backupDir() string {
	return filepath.Join(s.cfg.Server.DataDir, "backups")
}

func (s *Server) handleListBackups(c *gin.Context) {
	list, err := store.ListBackups(s.backupDir())
	if err != nil {
		ServerError(c, "读取备份列表失败: "+err.Error())
		return
	}
	OK(c, list)
}

func (s *Server) handleCreateBackup(c *gin.Context) {
	info, err := s.store.CreateBackup(s.backupDir())
	if err != nil {
		ServerError(c, "创建在线备份失败: "+err.Error())
		return
	}
	OK(c, info)
}

func (s *Server) handleDownloadBackup(c *gin.Context) {
	name := filepath.Base(strings.TrimSpace(c.Param("fileName")))
	if name == "" || name == "." || strings.Contains(name, "..") {
		BadRequest(c, "无效的备份文件名")
		return
	}
	fullPath := filepath.Join(s.backupDir(), name)
	if _, err := os.Stat(fullPath); err != nil {
		NotFound(c, "备份文件不存在")
		return
	}
	c.FileAttachment(fullPath, name)
}

func (s *Server) handleDeleteBackup(c *gin.Context) {
	name := filepath.Base(strings.TrimSpace(c.Param("fileName")))
	if name == "" || name == "." || strings.Contains(name, "..") {
		BadRequest(c, "无效的备份文件名")
		return
	}
	fullPath := filepath.Join(s.backupDir(), name)
	if err := os.Remove(fullPath); err != nil {
		NotFound(c, fmt.Sprintf("删除失败: %v", err))
		return
	}
	OKMsg(c, "备份文件已删除", nil)
}

// ======================== Offline GeoIP / ASN / QQWry ========================

func (s *Server) handleGeoStatus(c *gin.Context) {
	OK(c, s.geo.Status())
}

func (s *Server) handleGeoDownload(c *gin.Context) {
	var req struct {
		Target string `json:"target"` // all | country | asn | qqwry
	}
	_ = c.ShouldBindJSON(&req)
	status, err := s.geo.DownloadDatabase(c.Request.Context(), req.Target)
	if err != nil {
		BadRequest(c, "下载离线 IP 数据库失败: "+err.Error())
		return
	}
	OK(c, status)
}

func (s *Server) handleGeoUpload(c *gin.Context) {
	kind := strings.TrimSpace(c.PostForm("kind"))
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		BadRequest(c, "请选择数据库文件 (field=file)")
		return
	}
	defer file.Close()

	status, importErr := s.geo.ImportDatabaseReader(kind, file)
	if importErr != nil {
		BadRequest(c, "导入离线 IP 数据库失败: "+importErr.Error())
		return
	}
	OK(c, status)
}

// ======================== Audit Logs ========================

func (s *Server) handleListAuditLogs(c *gin.Context) {
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.SysAuditLog{})
	if user := strings.TrimSpace(c.Query("username")); user != "" {
		q = q.Where("username LIKE ?", "%"+user+"%")
	}
	if res := strings.TrimSpace(c.Query("resource")); res != "" {
		q = q.Where("resource = ?", res)
	}
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("action LIKE ? OR path LIKE ? OR detail LIKE ?", like, like, like)
	}
	var total int64
	q.Count(&total)
	var list []model.SysAuditLog
	q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}
