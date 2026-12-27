package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
)

// ======================== MCMS V5 Integration ========================

func (s *Server) handleGetMcmsConfig(c *gin.Context) {
	cfg := s.mcmsSvc.GetConfig()
	if cfg.SecretKey != "" {
		cfg.SecretKey = "********"
	}
	OK(c, cfg)
}

func (s *Server) handleSaveMcmsConfig(c *gin.Context) {
	var cfg mcms.Config
	if err := c.ShouldBindJSON(&cfg); err != nil {
		BadRequest(c, "MCMS 配置格式错误")
		return
	}
	if err := s.mcmsSvc.SaveConfig(cfg); err != nil {
		ServerError(c, "保存 MCMS 配置失败: "+err.Error())
		return
	}
	saved := s.mcmsSvc.GetConfig()
	if saved.SecretKey != "" {
		saved.SecretKey = "********"
	}
	OK(c, saved)
}

func (s *Server) handleTestMcmsConnection(c *gin.Context) {
	var override mcms.Config
	_ = c.ShouldBindJSON(&override)
	total, err := s.mcmsSvc.TestConnection(c.Request.Context(), &override)
	if err != nil {
		BadRequest(c, "连接 MCMS V5 失败: "+err.Error())
		return
	}
	OK(c, gin.H{
		"connected":   true,
		"remoteTotal": total,
	})
}

func (s *Server) handleSyncMcmsNow(c *gin.Context) {
	logEntry, err := s.mcmsSvc.SyncNow(c.Request.Context(), "manual")
	if err != nil {
		BadRequest(c, "MCMS 对账失败: "+err.Error())
		return
	}
	OK(c, logEntry)
}

func (s *Server) handleListMcmsLogs(c *gin.Context) {
	page, pageSize, offset := parsePagination(c)
	var total int64
	s.db.Model(&model.McmsSyncLog{}).Count(&total)
	var list []model.McmsSyncLog
	s.db.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

// ======================== OpenAPI Key Management ========================

func (s *Server) handleOpenApiPermissions(c *gin.Context) {
	OK(c, auth.OpenApiPermissionCatalog())
}

func (s *Server) handleListOpenApiKeys(c *gin.Context) {
	var list []model.OpenApiKey
	s.db.Order("id DESC").Find(&list)
	for i := range list {
		list[i].PermissionList = auth.ParsePermissions(list[i].Permissions)
	}
	OK(c, list)
}

func (s *Server) handleGetOpenApiKey(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的密钥 ID")
		return
	}
	var key model.OpenApiKey
	if err := s.db.First(&key, id).Error; err != nil {
		NotFound(c, "密钥不存在")
		return
	}
	key.PermissionList = auth.ParsePermissions(key.Permissions)
	OK(c, key)
}

func (s *Server) handleCreateOpenApiKey(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		Name        string     `json:"name" binding:"required"`
		Permissions []string   `json:"permissions"`
		Enabled     *bool      `json:"enabled"`
		ExpiresAt   *time.Time `json:"expiresAt"`
		Remark      string     `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写密钥名称")
		return
	}

	ak, sk := auth.GenerateAccessKeyPair()
	hash, err := auth.HashPassword(sk)
	if err != nil {
		ServerError(c, "生成密钥失败")
		return
	}
	permJSON, _ := json.Marshal(req.Permissions)
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	key := model.OpenApiKey{
		Name:        strings.TrimSpace(req.Name),
		AccessKeyID: ak,
		SecretHash:  hash,
		Permissions: string(permJSON),
		Enabled:     enabled,
		ExpiresAt:   req.ExpiresAt,
		CreatedBy:   ua.User.Username,
		Remark:      strings.TrimSpace(req.Remark),
	}
	if err := s.db.Create(&key).Error; err != nil {
		ServerError(c, "创建 OpenAPI 密钥失败: "+err.Error())
		return
	}
	key.PermissionList = req.Permissions

	// SecretKey is revealed ONCE upon creation (aligned with MCMS V5 security policy)
	OK(c, gin.H{
		"key":       key,
		"accessKey": ak,
		"secretKey": sk,
	})
}

func (s *Server) handleUpdateOpenApiKey(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的密钥 ID")
		return
	}
	var key model.OpenApiKey
	if err := s.db.First(&key, id).Error; err != nil {
		NotFound(c, "密钥不存在")
		return
	}
	var req struct {
		Name        *string    `json:"name"`
		Permissions *[]string  `json:"permissions"`
		Enabled     *bool      `json:"enabled"`
		ExpiresAt   *time.Time `json:"expiresAt"`
		Remark      *string    `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}
	if req.Name != nil {
		key.Name = strings.TrimSpace(*req.Name)
	}
	if req.Permissions != nil {
		b, _ := json.Marshal(*req.Permissions)
		key.Permissions = string(b)
	}
	if req.Enabled != nil {
		key.Enabled = *req.Enabled
	}
	if req.ExpiresAt != nil {
		key.ExpiresAt = req.ExpiresAt
	}
	if req.Remark != nil {
		key.Remark = strings.TrimSpace(*req.Remark)
	}
	_ = s.db.Save(&key).Error
	key.PermissionList = auth.ParsePermissions(key.Permissions)
	OK(c, key)
}

func (s *Server) handleRefreshOpenApiSecret(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的密钥 ID")
		return
	}
	var key model.OpenApiKey
	if err := s.db.First(&key, id).Error; err != nil {
		NotFound(c, "密钥不存在")
		return
	}
	_, sk := auth.GenerateAccessKeyPair()
	hash, err := auth.HashPassword(sk)
	if err != nil {
		ServerError(c, "刷新密钥失败")
		return
	}
	_ = s.db.Model(&key).Update("secret_hash", hash).Error
	OK(c, gin.H{
		"accessKey": key.AccessKeyID,
		"secretKey": sk,
	})
}

func (s *Server) handleDeleteOpenApiKey(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的密钥 ID")
		return
	}
	s.db.Delete(&model.OpenApiKey{}, id)
	OKMsg(c, "密钥已删除", nil)
}

func (s *Server) handleListOpenApiLogs(c *gin.Context) {
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.OpenApiLog{})
	if idStr := c.Param("id"); idStr != "" {
		if id, ok := parseUintParam(c, "id"); ok {
			var key model.OpenApiKey
			if err := s.db.First(&key, id).Error; err == nil {
				q = q.Where("access_key_id = ?", key.AccessKeyID)
			}
		}
	}
	if ak := strings.TrimSpace(c.Query("accessKeyId")); ak != "" {
		q = q.Where("access_key_id = ?", ak)
	}
	var total int64
	q.Count(&total)
	var list []model.OpenApiLog
	q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

// ======================== External OpenAPI /api/open/v1/* ========================

func (s *Server) handleOpenApiDevices(c *gin.Context) {
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.Device{}).Where("status >= 0")
	if grp := strings.TrimSpace(c.Query("groupId")); grp != "" {
		q = q.Where("group_id = ?", grp)
	}
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name LIKE ? OR asset_code LIKE ? OR mcms_asset_code LIKE ? OR imei LIKE ? OR serial_number LIKE ?",
			like, like, like, like, like)
	}

	var total int64
	q.Count(&total)
	var list []model.Device
	q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list)
	s.enrichDevices(list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

func (s *Server) handleOpenApiDeviceDetail(c *gin.Context) {
	ref := strings.TrimSpace(c.Param("id"))
	var dev model.Device
	var err error
	if num, parseErr := strconv.ParseUint(ref, 10, 64); parseErr == nil && num > 0 {
		err = s.db.First(&dev, uint(num)).Error
	} else {
		err = s.db.Where("device_uuid = ? OR asset_code = ? OR mcms_asset_code = ? OR imei = ?", ref, ref, ref, ref).First(&dev).Error
	}
	if err != nil {
		NotFound(c, "device not found")
		return
	}
	slice := []model.Device{dev}
	s.enrichDevices(slice)
	OK(c, slice[0])
}

func (s *Server) handleOpenApiProxies(c *gin.Context) {
	onlineIDs := s.hub.OnlineDeviceIDs()
	if len(onlineIDs) == 0 {
		OK(c, []any{})
		return
	}
	var devices []model.Device
	s.db.Where("id IN ? AND status >= 0", onlineIDs).Order("id ASC").Find(&devices)
	s.enrichDevices(devices)

	var ports []model.DeviceProxyPort
	s.db.Where("device_id IN ? AND enabled = ?", onlineIDs, true).Find(&ports)
	pMap := make(map[uint]model.DeviceProxyPort, len(ports))
	for _, p := range ports {
		pMap[p.DeviceID] = p
	}

	globalPolicy := socks5.DefaultDedicatedProxyPolicy()
	if s.portMgr != nil {
		globalPolicy = s.portMgr.GetPolicy()
	}

	effectiveSocksHost := s.effectiveSocks5Host(c)
	out := make([]map[string]any, 0, len(devices))
	for _, d := range devices {
		item := map[string]any{
			"deviceId":         d.ID,
			"deviceUuid":       d.DeviceUUID,
			"name":             d.Name,
			"assetCode":        d.AssetCode,
			"mcmsAssetCode":    d.McmsAssetCode,
			"groupId":          d.GroupID,
			"groupName":        d.GroupName,
			"isOnline":         true,
			"cellularReady":    d.CellularReady,
			"publicIp":         d.PublicIP,
			"publicIpLocation": d.PublicIPLocation,
			"publicIpIsp":      d.PublicIPIsp,
			"unifiedHost":      effectiveSocksHost,
			"unifiedAddr":      s.cfg.Socks5.UnifiedAddr,
			"routeSuffix":      fmt.Sprintf("__dev-%d", d.ID),
		}
		if p, ok := pMap[d.ID]; ok {
			resolved := socks5.ResolvePortAuth(p, globalPolicy)
			item["dedicatedPort"] = p.Port
			item["dedicatedAuthRequired"] = resolved.EffectiveAuthMode != socks5.AuthModeNoAuth
			item["dedicatedAuthMode"] = resolved.EffectiveAuthMode
			item["protocols"] = []string{"socks5", "http"}
			item["lastLatencyMs"] = p.LastLatencyMs
		}
		out = append(out, item)
	}
	OK(c, out)
}
