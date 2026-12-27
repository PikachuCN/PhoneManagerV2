package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
)

func (s *Server) handleProxyOverview(c *gin.Context) {
	ua := getUserAccess(c)
	activeConns, totalTx, totalRx := s.socksSrv.Stats()

	qDev := s.db.Model(&model.Device{}).Where("status >= 0")
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	var devices []model.Device
	qDev.Find(&devices)

	var onlineCount, cellularReadyCount int
	devIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		devIDs = append(devIDs, d.ID)
		if s.hub.IsOnline(d.DeviceUUID) {
			onlineCount++
			if d.CellularReady {
				cellularReadyCount++
			}
		}
	}

	var portCount, enabledPortCount int64
	if len(devIDs) > 0 {
		s.db.Model(&model.DeviceProxyPort{}).Where("device_id IN ?", devIDs).Count(&portCount)
		s.db.Model(&model.DeviceProxyPort{}).Where("device_id IN ? AND enabled = ?", devIDs, true).Count(&enabledPortCount)
	}

	var accountCount int64
	s.db.Model(&model.ProxyAccount{}).Where("enabled = ?", true).Count(&accountCount)

	OK(c, gin.H{
		"enabled":              s.cfg.Socks5.Enabled,
		"unifiedAddr":          s.cfg.Socks5.UnifiedAddr,
		"publicHost":           s.effectiveSocks5Host(c),
		"portPoolMin":          s.cfg.Socks5.PortPoolMin,
		"portPoolMax":          s.cfg.Socks5.PortPoolMax,
		"onlineDevices":        onlineCount,
		"cellularReadyDevices": cellularReadyCount,
		"dedicatedPortsTotal":  portCount,
		"dedicatedPortsActive": s.portMgr.ActivePortCount(),
		"enabledPortsCount":    enabledPortCount,
		"activeAccounts":       accountCount,
		"activeConns":          activeConns + s.portMgr.TotalActiveConns(),
		"totalTxBytes":         totalTx,
		"totalRxBytes":         totalRx,
	})
}

// ======================== Proxy Accounts ========================

func (s *Server) handleListProxyAccounts(c *gin.Context) {
	var list []model.ProxyAccount
	s.db.Order("id DESC").Find(&list)
	for i := range list {
		list[i].ActiveConns = s.socksSrv.AccountActiveConns(list[i].ID)
	}
	OK(c, list)
}

func (s *Server) handleGetProxyAccount(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的账号 ID")
		return
	}
	var acc model.ProxyAccount
	if err := s.db.First(&acc, id).Error; err != nil {
		NotFound(c, "代理账号不存在")
		return
	}
	acc.ActiveConns = s.socksSrv.AccountActiveConns(acc.ID)
	OK(c, acc)
}

func (s *Server) handleCreateProxyAccount(c *gin.Context) {
	var req struct {
		Username            string     `json:"username" binding:"required"`
		Password            string     `json:"password" binding:"required"`
		Enabled             *bool      `json:"enabled"`
		IPWhitelist         string     `json:"ipWhitelist"`
		GroupIDs            any        `json:"groupIds"`
		NetworkPolicy       string     `json:"networkPolicy"`
		MaxConcurrency      int        `json:"maxConcurrency"`
		DailyTrafficQuotaMB int64      `json:"dailyTrafficQuotaMb"`
		ExpiresAt           *time.Time `json:"expiresAt"`
		Remark              string     `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请填写用户名和密码")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.NetworkPolicy == "" {
		req.NetworkPolicy = "cellular_strict"
	}
	if req.MaxConcurrency <= 0 {
		req.MaxConcurrency = 100
	}

	acc := model.ProxyAccount{
		Username:            strings.TrimSpace(req.Username),
		Password:            req.Password,
		Enabled:             enabled,
		IPWhitelist:         strings.TrimSpace(req.IPWhitelist),
		GroupIDs:            normalizeGroupIDsJSON(req.GroupIDs),
		NetworkPolicy:       req.NetworkPolicy,
		MaxConcurrency:      req.MaxConcurrency,
		DailyTrafficQuotaMB: req.DailyTrafficQuotaMB,
		ExpiresAt:           req.ExpiresAt,
		Remark:              strings.TrimSpace(req.Remark),
	}
	if err := s.db.Create(&acc).Error; err != nil {
		BadRequest(c, "创建代理账号失败（用户名可能重复）: "+err.Error())
		return
	}
	OK(c, acc)
}

func (s *Server) handleUpdateProxyAccount(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的账号 ID")
		return
	}
	var acc model.ProxyAccount
	if err := s.db.First(&acc, id).Error; err != nil {
		NotFound(c, "代理账号不存在")
		return
	}
	var req struct {
		Password            *string    `json:"password"`
		Enabled             *bool      `json:"enabled"`
		IPWhitelist         *string    `json:"ipWhitelist"`
		GroupIDs            any        `json:"groupIds"`
		NetworkPolicy       *string    `json:"networkPolicy"`
		MaxConcurrency      *int       `json:"maxConcurrency"`
		DailyTrafficQuotaMB *int64     `json:"dailyTrafficQuotaMb"`
		ExpiresAt           *time.Time `json:"expiresAt"`
		Remark              *string    `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}
	if req.Password != nil && *req.Password != "" {
		acc.Password = *req.Password
	}
	if req.Enabled != nil {
		acc.Enabled = *req.Enabled
	}
	if req.IPWhitelist != nil {
		acc.IPWhitelist = strings.TrimSpace(*req.IPWhitelist)
	}
	if req.GroupIDs != nil {
		acc.GroupIDs = normalizeGroupIDsJSON(req.GroupIDs)
	}
	if req.NetworkPolicy != nil && *req.NetworkPolicy != "" {
		acc.NetworkPolicy = *req.NetworkPolicy
	}
	if req.MaxConcurrency != nil && *req.MaxConcurrency > 0 {
		acc.MaxConcurrency = *req.MaxConcurrency
	}
	if req.DailyTrafficQuotaMB != nil {
		acc.DailyTrafficQuotaMB = *req.DailyTrafficQuotaMB
	}
	if req.ExpiresAt != nil {
		acc.ExpiresAt = req.ExpiresAt
	}
	if req.Remark != nil {
		acc.Remark = strings.TrimSpace(*req.Remark)
	}
	if err := s.db.Save(&acc).Error; err != nil {
		ServerError(c, "更新代理账号失败")
		return
	}
	OK(c, acc)
}

func (s *Server) handleDeleteProxyAccount(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的账号 ID")
		return
	}
	s.db.Delete(&model.ProxyAccount{}, id)
	OKMsg(c, "代理账号已删除", nil)
}

func normalizeGroupIDsJSON(val any) string {
	if val == nil {
		return "[]"
	}
	switch v := val.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "[]"
		}
		return v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "[]"
		}
		return string(b)
	}
}

// ======================== Dedicated Device Proxy Ports ========================

func (s *Server) handleListProxyPorts(c *gin.Context) {
	ua := getUserAccess(c)
	allowedIDs, unrestricted := auth.AllowedDeviceIDs(s.db, ua.Scope)

	q := s.db.Model(&model.DeviceProxyPort{})
	if !unrestricted {
		if len(allowedIDs) == 0 {
			OK(c, []model.DeviceProxyPort{})
			return
		}
		q = q.Where("device_id IN ?", allowedIDs)
	}
	var ports []model.DeviceProxyPort
	q.Order("port ASC").Find(&ports)

	// Enrich with device/group info and live status
	var devices []model.Device
	s.db.Find(&devices)
	devMap := make(map[uint]model.Device, len(devices))
	for _, d := range devices {
		devMap[d.ID] = d
	}
	var groups []model.DeviceGroup
	s.db.Find(&groups)
	grpMap := make(map[uint]string, len(groups))
	for _, g := range groups {
		grpMap[g.ID] = g.Name
	}

	for i := range ports {
		p := &ports[i]
		if dev, ok := devMap[p.DeviceID]; ok {
			p.DeviceName = dev.Name
			p.DeviceUUID = dev.DeviceUUID
			p.AssetCode = dev.AssetCode
			p.GroupID = dev.GroupID
			p.GroupName = grpMap[dev.GroupID]
			p.IsOnline = s.hub.IsOnline(dev.DeviceUUID)
			p.CellularReady = dev.CellularReady
		}
		p.Listening, p.ActiveConns = s.portMgr.IsListening(p.DeviceID)
	}
	OK(c, ports)
}

func (s *Server) handleAssignProxyPorts(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceID      uint   `json:"deviceId"`
		DeviceIDs     []uint `json:"deviceIds"`
		Port          int    `json:"port"`
		AuthRequired  *bool  `json:"authRequired"`
		Username      string `json:"username"`
		Password      string `json:"password"`
		IPWhitelist   string `json:"ipWhitelist"`
		NetworkPolicy string `json:"networkPolicy"`
		Enabled       *bool  `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "端口分配参数无效")
		return
	}

	targets := req.DeviceIDs
	if len(targets) == 0 && req.DeviceID > 0 {
		targets = []uint{req.DeviceID}
	}
	if len(targets) == 0 {
		BadRequest(c, "请选择至少一台设备")
		return
	}

	authReq := true
	if req.AuthRequired != nil {
		authReq = *req.AuthRequired
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.NetworkPolicy == "" {
		req.NetworkPolicy = "cellular_strict"
	}

	assigned := make([]*model.DeviceProxyPort, 0, len(targets))
	var errs []string
	for idx, devID := range targets {
		if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID); !allowed {
			errs = append(errs, fmt.Sprintf("设备 #%d 无权访问", devID))
			continue
		}
		prefPort := 0
		if len(targets) == 1 && req.Port > 0 {
			prefPort = req.Port
		} else if req.Port > 0 {
			prefPort = req.Port + idx
		}
		pwd := req.Password
		if authReq && pwd == "" {
			pwd = auth.RandomHex(6)
		}
		p, err := s.portMgr.AssignPort(devID, prefPort, authReq, req.Username, pwd, req.IPWhitelist, req.NetworkPolicy, enabled)
		if err != nil {
			errs = append(errs, fmt.Sprintf("设备 #%d: %v", devID, err))
			continue
		}
		assigned = append(assigned, p)
	}
	if len(assigned) == 0 && len(errs) > 0 {
		BadRequest(c, strings.Join(errs, "; "))
		return
	}
	OK(c, gin.H{
		"assigned": assigned,
		"errors":   errs,
	})
}

func (s *Server) handleUpdateProxyPort(c *gin.Context) {
	ua := getUserAccess(c)
	deviceID, ok := parseUintParam(c, "deviceId")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, deviceID); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	var req struct {
		Port          int    `json:"port"`
		Enabled       bool   `json:"enabled"`
		AuthRequired  bool   `json:"authRequired"`
		Username      string `json:"username"`
		Password      string `json:"password"`
		IPWhitelist   string `json:"ipWhitelist"`
		NetworkPolicy string `json:"networkPolicy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}
	p, err := s.portMgr.AssignPort(deviceID, req.Port, req.AuthRequired, req.Username, req.Password, req.IPWhitelist, req.NetworkPolicy, req.Enabled)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, p)
}

func (s *Server) handleToggleProxyPort(c *gin.Context) {
	ua := getUserAccess(c)
	deviceID, ok := parseUintParam(c, "deviceId")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, deviceID); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	var portCfg model.DeviceProxyPort
	if err := s.db.Where("device_id = ?", deviceID).First(&portCfg).Error; err != nil {
		NotFound(c, "该设备尚未分配专属端口")
		return
	}

	var req struct {
		Enabled *bool `json:"enabled"`
	}
	_ = c.ShouldBindJSON(&req)
	nextState := !portCfg.Enabled
	if req.Enabled != nil {
		nextState = *req.Enabled
	}
	portCfg.Enabled = nextState
	_ = s.db.Model(&portCfg).Update("enabled", nextState).Error

	if nextState {
		if err := s.portMgr.StartPort(portCfg); err != nil {
			BadRequest(c, "启动端口监听失败: "+err.Error())
			return
		}
	} else {
		s.portMgr.StopPort(deviceID)
	}
	portCfg.Listening, portCfg.ActiveConns = s.portMgr.IsListening(deviceID)
	OK(c, portCfg)
}

func (s *Server) handleDeleteProxyPort(c *gin.Context) {
	ua := getUserAccess(c)
	deviceID, ok := parseUintParam(c, "deviceId")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, deviceID); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	s.portMgr.StopPort(deviceID)
	s.db.Where("device_id = ?", deviceID).Delete(&model.DeviceProxyPort{})
	OKMsg(c, "专属代理端口已释放", nil)
}

func (s *Server) handleTestDeviceProxy(c *gin.Context) {
	ua := getUserAccess(c)
	deviceID, ok := parseUintParam(c, "deviceId")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, deviceID); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	var req struct {
		NetworkPolicy string `json:"networkPolicy"`
	}
	_ = c.ShouldBindJSON(&req)
	res, err := s.portMgr.TestDeviceExit(c.Request.Context(), deviceID, req.NetworkPolicy)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}
