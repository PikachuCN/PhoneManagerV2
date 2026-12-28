package api

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
)

func (s *Server) handleProxyOverview(c *gin.Context) {
	ua := getUserAccess(c)
	activeConns, totalTx, totalRx := s.socksSrv.Stats()

	qDev := s.db.Model(&model.Device{}).Where("status >= 0 AND is_permanently_deleted = ?", false)
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	var devices []model.Device
	qDev.Find(&devices)

	var onlineCount, cellularReadyCount, activeListeningCount int
	var dedicatedConns int64
	devIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		devIDs = append(devIDs, d.ID)
		if s.hub.IsDeviceIDOnline(d.ID) || s.hub.IsOnline(d.DeviceUUID) {
			onlineCount++
			if d.CellularReady {
				cellularReadyCount++
			}
		}
		if listening, conns := s.portMgr.IsListening(d.ID); listening {
			activeListeningCount++
			dedicatedConns += conns
		}
	}
	if ua.Scope.All {
		activeListeningCount = s.portMgr.ActivePortCount()
		dedicatedConns = s.portMgr.TotalActiveConns()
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
		"totalDevices":         len(devices),
		"onlineDevices":        onlineCount,
		"cellularReadyDevices": cellularReadyCount,
		"dedicatedPortsTotal":  portCount,
		"dedicatedPortsActive": activeListeningCount,
		"enabledPortsCount":    enabledPortCount,
		"activeAccounts":       accountCount,
		"activeConns":          activeConns + dedicatedConns,
		"totalTxBytes":         totalTx,
		"totalRxBytes":         totalRx,
		"serverPublicIp":       s.portMgr.GetCachedServerPublicIP(),
		"policy":               s.portMgr.GetPolicy(),
	})
}

// ======================== Global Dedicated Port Policy ========================

func (s *Server) handleGetProxyPolicy(c *gin.Context) {
	OK(c, s.portMgr.GetPolicy())
}

func (s *Server) handleUpdateProxyPolicy(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		AutoAssignOnConnect *bool   `json:"autoAssignOnConnect"`
		DefaultEnabled      *bool   `json:"defaultEnabled"`
		AuthMode            *string `json:"authMode"`
		UnifiedUsername     *string `json:"unifiedUsername"`
		UnifiedPassword     *string `json:"unifiedPassword"`
		DefaultIPWhitelist  *string `json:"defaultIpWhitelist"`
		DefaultNetPolicy    *string `json:"defaultNetPolicy"`
		ApplyToExisting     bool    `json:"applyToExisting"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "全局代理策略参数格式无效")
		return
	}

	next := s.portMgr.GetPolicy()
	if req.AutoAssignOnConnect != nil {
		next.AutoAssignOnConnect = *req.AutoAssignOnConnect
	}
	if req.DefaultEnabled != nil {
		next.DefaultEnabled = *req.DefaultEnabled
	}
	if req.AuthMode != nil {
		next.AuthMode = *req.AuthMode
	}
	if req.UnifiedUsername != nil {
		next.UnifiedUsername = *req.UnifiedUsername
	}
	if req.UnifiedPassword != nil && *req.UnifiedPassword != "" {
		next.UnifiedPassword = *req.UnifiedPassword
	}
	if req.DefaultIPWhitelist != nil {
		next.DefaultIPWhitelist = *req.DefaultIPWhitelist
	}
	if req.DefaultNetPolicy != nil {
		next.DefaultNetPolicy = *req.DefaultNetPolicy
	}

	saved, err := s.portMgr.SavePolicy(next)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}

	updatedCount := 0
	if req.ApplyToExisting {
		qDev := s.db.Model(&model.Device{}).Where("status >= 0 AND is_permanently_deleted = ?", false)
		qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
		var devices []model.Device
		qDev.Order("id ASC").Find(&devices)

		for _, dev := range devices {
			var existing model.DeviceProxyPort
			if err := s.db.Where("device_id = ?", dev.ID).First(&existing).Error; err != nil {
				if saved.AutoAssignOnConnect {
					if _, eErr := s.portMgr.EnsureDevicePort(dev.ID); eErr == nil {
						updatedCount++
					}
				}
				continue
			}

			existing.AuthMode = socks5.AuthModeInherit
			existing.AuthRequired = saved.AuthMode != socks5.AuthModeNoAuth
			existing.NetworkPolicy = saved.DefaultNetPolicy
			if saved.AuthMode == socks5.AuthModeRandomPerPort {
				if strings.TrimSpace(existing.Username) == "" {
					existing.Username = fmt.Sprintf("dev%d", dev.ID)
				}
				if existing.Password == "" {
					existing.Password = socks5.GenerateReadablePassword(8)
				}
			}
			if err := s.db.Save(&existing).Error; err == nil {
				if existing.Enabled {
					_ = s.portMgr.StartPort(existing)
				} else {
					s.portMgr.StopPort(dev.ID)
				}
				updatedCount++
			}
		}
	}

	s.portMgr.RefreshListenerConfigsFromDB()

	OK(c, gin.H{
		"policy":       saved,
		"updatedCount": updatedCount,
	})
}

// ======================== Proxy Accounts (:1080 Unified Smart Routing) ========================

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

func (s *Server) enrichProxyPortItem(item *model.DeviceProxyPort, dev *model.Device, grpMap map[uint]string, globalPolicy socks5.DedicatedProxyPolicy) {
	if item == nil {
		return
	}
	if dev != nil {
		item.DeviceID = dev.ID
		item.DeviceName = dev.Name
		item.DeviceUUID = dev.DeviceUUID
		assetCode := strings.TrimSpace(dev.AssetCode)
		if assetCode == "" {
			assetCode = strings.TrimSpace(dev.McmsAssetCode)
		}
		item.AssetCode = assetCode
		item.GroupID = dev.GroupID
		if grpMap != nil {
			item.GroupName = grpMap[dev.GroupID]
		}
		item.IsOnline = s.hub.IsDeviceIDOnline(dev.ID) || s.hub.IsOnline(dev.DeviceUUID)
		item.CellularReady = dev.CellularReady
		carrier := strings.TrimSpace(dev.Carrier)
		if carrier == "" {
			carrier = strings.TrimSpace(dev.SimOperator)
		}
		if carrier == "" {
			carrier = strings.TrimSpace(dev.PublicIPIsp)
		}
		item.Carrier = carrier
		item.SimOperator = dev.SimOperator
		item.NetworkType = dev.NetworkType
		item.DevicePublicIP = dev.PublicIP
		item.DevicePublicIPLocation = dev.PublicIPLocation
		item.DevicePublicIPIsp = dev.PublicIPIsp
	}

	item.Protocols = []string{"socks5", "http"}
	resolved := socks5.ResolvePortAuth(*item, globalPolicy)
	item.EffectiveAuthMode = resolved.EffectiveAuthMode
	item.EffectiveUsername = resolved.EffectiveUsername
	item.EffectivePassword = resolved.EffectivePassword
	item.EffectiveIPWhitelist = resolved.EffectiveIPWhitelist
	item.AuthRequired = resolved.EffectiveAuthMode != socks5.AuthModeNoAuth

	if item.HasPort {
		item.Listening, item.ActiveConns = s.portMgr.IsListening(item.DeviceID)
	} else {
		item.Listening = false
		item.ActiveConns = 0
	}
}

func (s *Server) enrichSingleProxyPort(p *model.DeviceProxyPort) {
	if p == nil {
		return
	}
	p.HasPort = p.Port > 0
	var dev model.Device
	var devPtr *model.Device
	grpMap := map[uint]string{}
	if err := s.db.First(&dev, p.DeviceID).Error; err == nil {
		devPtr = &dev
		if dev.GroupID > 0 {
			var grp model.DeviceGroup
			if gErr := s.db.First(&grp, dev.GroupID).Error; gErr == nil {
				grpMap[grp.ID] = grp.Name
			}
		}
	}
	s.enrichProxyPortItem(p, devPtr, grpMap, s.portMgr.GetPolicy())
}

func (s *Server) handleListProxyPorts(c *gin.Context) {
	ua := getUserAccess(c)

	qDev := s.db.Model(&model.Device{}).Where("status >= 0 AND is_permanently_deleted = ?", false)
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	var devices []model.Device
	qDev.Find(&devices)
	if len(devices) == 0 {
		OK(c, []model.DeviceProxyPort{})
		return
	}

	devIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		devIDs = append(devIDs, d.ID)
	}

	var ports []model.DeviceProxyPort
	s.db.Where("device_id IN ?", devIDs).Find(&ports)
	portMap := make(map[uint]model.DeviceProxyPort, len(ports))
	for _, p := range ports {
		portMap[p.DeviceID] = p
	}

	var groups []model.DeviceGroup
	s.db.Find(&groups)
	grpMap := make(map[uint]string, len(groups))
	for _, g := range groups {
		grpMap[g.ID] = g.Name
	}

	globalPolicy := s.portMgr.GetPolicy()
	items := make([]model.DeviceProxyPort, 0, len(devices))
	for i := range devices {
		d := &devices[i]
		var item model.DeviceProxyPort
		if p, ok := portMap[d.ID]; ok {
			item = p
			item.HasPort = true
		} else {
			item = model.DeviceProxyPort{
				DeviceID:      d.ID,
				Port:          0,
				Enabled:       false,
				AuthMode:      socks5.AuthModeInherit,
				NetworkPolicy: globalPolicy.DefaultNetPolicy,
				HasPort:       false,
			}
		}
		s.enrichProxyPortItem(&item, d, grpMap, globalPolicy)
		items = append(items, item)
	}

	// Sort: isOnline DESC, hasPort DESC, port ASC, deviceId ASC
	sort.Slice(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		if a.IsOnline != b.IsOnline {
			return a.IsOnline
		}
		if a.HasPort != b.HasPort {
			return a.HasPort
		}
		if a.HasPort && b.HasPort && a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.DeviceID < b.DeviceID
	})

	OK(c, items)
}

func (s *Server) handleAssignProxyPorts(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceID      uint   `json:"deviceId"`
		DeviceIDs     []uint `json:"deviceIds"`
		Port          int    `json:"port"`
		AuthMode      string `json:"authMode"`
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

	globalPolicy := s.portMgr.GetPolicy()
	mode := strings.TrimSpace(req.AuthMode)
	authReq := true
	if req.AuthRequired != nil {
		authReq = *req.AuthRequired
	}
	if mode == "" {
		if req.AuthRequired == nil && strings.TrimSpace(req.Username) == "" && req.Password == "" {
			mode = socks5.AuthModeInherit
		} else if req.AuthRequired != nil && !*req.AuthRequired {
			mode = socks5.AuthModeNoAuth
		} else {
			mode = socks5.AuthModeCustomAuth
		}
	}

	enabled := globalPolicy.DefaultEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	netPolicy := strings.TrimSpace(req.NetworkPolicy)
	if netPolicy == "" {
		netPolicy = globalPolicy.DefaultNetPolicy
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
		if (mode == socks5.AuthModeCustomAuth || mode == socks5.AuthModeRandomPerPort) && pwd == "" {
			pwd = socks5.GenerateReadablePassword(8)
		}

		p, err := s.portMgr.AssignPortWithMode(devID, prefPort, mode, authReq, req.Username, pwd, req.IPWhitelist, netPolicy, enabled)
		if err != nil {
			errs = append(errs, fmt.Sprintf("设备 #%d: %v", devID, err))
			continue
		}
		s.enrichSingleProxyPort(p)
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
		Port          int     `json:"port"`
		Enabled       bool    `json:"enabled"`
		AuthMode      *string `json:"authMode"`
		AuthRequired  *bool   `json:"authRequired"`
		Username      string  `json:"username"`
		Password      string  `json:"password"`
		IPWhitelist   string  `json:"ipWhitelist"`
		NetworkPolicy string  `json:"networkPolicy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}

	var existing model.DeviceProxyPort
	hasExisting := s.db.Where("device_id = ?", deviceID).First(&existing).Error == nil

	mode := ""
	authReq := true
	if req.AuthMode != nil && strings.TrimSpace(*req.AuthMode) != "" {
		mode = strings.TrimSpace(*req.AuthMode)
	} else if req.AuthRequired != nil {
		authReq = *req.AuthRequired
		if !authReq {
			mode = socks5.AuthModeNoAuth
		} else if strings.TrimSpace(req.Username) != "" || req.Password != "" {
			mode = socks5.AuthModeCustomAuth
		} else if hasExisting && existing.AuthMode != "" {
			mode = existing.AuthMode
		} else {
			mode = socks5.AuthModeInherit
		}
	} else if hasExisting && existing.AuthMode != "" {
		mode = existing.AuthMode
		authReq = existing.AuthRequired
	} else {
		mode = socks5.AuthModeInherit
	}

	p, err := s.portMgr.AssignPortWithMode(deviceID, req.Port, mode, authReq, req.Username, req.Password, req.IPWhitelist, req.NetworkPolicy, req.Enabled)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	s.enrichSingleProxyPort(p)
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
	s.enrichSingleProxyPort(&portCfg)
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

func (s *Server) handleBatchProxyPorts(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs []uint `json:"deviceIds"`
		Action    string `json:"action"` // enable | disable | release
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量端口操作参数无效")
		return
	}

	targetIDs := dedupeUintIDs(req.DeviceIDs)
	if len(targetIDs) == 0 {
		BadRequest(c, "请选择至少一台设备")
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "enable" && action != "disable" && action != "release" {
		BadRequest(c, "action 仅支持 enable、disable 或 release")
		return
	}

	succeeded := 0
	skipped := 0
	errs := make([]string, 0)

	for _, devID := range targetIDs {
		dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID)
		if !allowed {
			skipped++
			errs = append(errs, fmt.Sprintf("设备 #%d 不存在或无权访问", devID))
			continue
		}

		var portCfg model.DeviceProxyPort
		if err := s.db.Where("device_id = ?", dev.ID).First(&portCfg).Error; err != nil {
			skipped++
			errs = append(errs, fmt.Sprintf("设备 #%d 尚未分配专属端口", dev.ID))
			continue
		}

		switch action {
		case "enable":
			if dev.Status < 0 || dev.IsPermanentlyDeleted {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 已停用，无法启用端口", dev.ID))
				continue
			}
			portCfg.Enabled = true
			if s.portMgr != nil {
				if err := s.portMgr.StartPort(portCfg); err != nil {
					skipped++
					errs = append(errs, fmt.Sprintf("设备 #%d 启动端口 %d 失败: %v", dev.ID, portCfg.Port, err))
					continue
				}
			}
			if err := s.db.Model(&portCfg).Update("enabled", true).Error; err != nil {
				if s.portMgr != nil {
					s.portMgr.StopPort(dev.ID)
				}
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 保存端口状态失败: %v", dev.ID, err))
				continue
			}
			succeeded++

		case "disable":
			if s.portMgr != nil {
				s.portMgr.StopPort(dev.ID)
			}
			if err := s.db.Model(&portCfg).Update("enabled", false).Error; err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 停用端口失败: %v", dev.ID, err))
				continue
			}
			succeeded++

		case "release":
			if s.portMgr != nil {
				s.portMgr.StopPort(dev.ID)
			}
			if err := s.db.Where("device_id = ?", dev.ID).Delete(&model.DeviceProxyPort{}).Error; err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 释放端口失败: %v", dev.ID, err))
				continue
			}
			succeeded++
		}
	}

	OK(c, gin.H{
		"requested": len(targetIDs),
		"succeeded": succeeded,
		"skipped":   skipped,
		"errors":    errs,
	})
}

// ======================== Closed-Loop 4-Step Diagnostics & Batch Testing ========================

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
		Protocol      string `json:"protocol"`
		NetworkPolicy string `json:"networkPolicy"`
		TargetURL     string `json:"targetUrl"`
	}
	_ = c.ShouldBindJSON(&req)

	if strings.TrimSpace(req.TargetURL) != "" {
		if _, vErr := socks5.ValidateTargetURL(req.TargetURL); vErr != nil {
			BadRequest(c, vErr.Error())
			return
		}
	}

	res, err := s.portMgr.TestDeviceProxy(c.Request.Context(), deviceID, socks5.ProxyTestOptions{
		Protocol:      req.Protocol,
		NetworkPolicy: req.NetworkPolicy,
		TargetURL:     req.TargetURL,
	})
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleTestBatchProxy(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs     []uint `json:"deviceIds"`
		OnlyOnline    *bool  `json:"onlyOnline"`
		Protocol      string `json:"protocol"`
		NetworkPolicy string `json:"networkPolicy"`
		TargetURL     string `json:"targetUrl"`
	}
	_ = c.ShouldBindJSON(&req)

	if strings.TrimSpace(req.TargetURL) != "" {
		if _, vErr := socks5.ValidateTargetURL(req.TargetURL); vErr != nil {
			BadRequest(c, vErr.Error())
			return
		}
	}

	onlyOnline := true
	if req.OnlyOnline != nil {
		onlyOnline = *req.OnlyOnline
	}

	qDev := s.db.Model(&model.Device{}).Where("status >= 0 AND is_permanently_deleted = ?", false)
	qDev = auth.ApplyDeviceScope(qDev, ua.Scope, "group_id")
	if len(req.DeviceIDs) > 0 {
		qDev = qDev.Where("id IN ?", req.DeviceIDs)
	}
	var devices []model.Device
	qDev.Order("id ASC").Find(&devices)

	targetIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		if onlyOnline && !(s.hub.IsDeviceIDOnline(d.ID) || s.hub.IsOnline(d.DeviceUUID)) {
			continue
		}
		targetIDs = append(targetIDs, d.ID)
	}

	batchRes := s.portMgr.TestBatchDevices(c.Request.Context(), targetIDs, socks5.ProxyTestOptions{
		Protocol:      req.Protocol,
		NetworkPolicy: req.NetworkPolicy,
		TargetURL:     req.TargetURL,
	})
	OK(c, batchRes)
}

// ======================== Proxy Access Troubleshooting Logs ========================

func (s *Server) handleListProxyLogs(c *gin.Context) {
	ua := getUserAccess(c)
	page, pageSize, offset := parsePagination(c)

	allowedIDs, unrestricted := auth.AllowedDeviceIDs(s.db, ua.Scope)
	if !unrestricted && len(allowedIDs) == 0 {
		OK(c, PageData{List: []model.ProxyAccessLog{}, Total: 0, Page: page, PageSize: pageSize})
		return
	}

	q := s.db.Model(&model.ProxyAccessLog{})
	if !unrestricted {
		q = q.Where("device_id IN ?", allowedIDs)
	}

	if devStr := strings.TrimSpace(c.Query("deviceId")); devStr != "" && devStr != "0" {
		devID, err := strconv.ParseUint(devStr, 10, 64)
		if err != nil || devID == 0 {
			BadRequest(c, "无效的 deviceId 参数")
			return
		}
		if !unrestricted {
			if _, ok := auth.CanAccessDevice(s.db, ua.Scope, uint(devID)); !ok {
				OK(c, PageData{List: []model.ProxyAccessLog{}, Total: 0, Page: page, PageSize: pageSize})
				return
			}
		}
		q = q.Where("device_id = ?", uint(devID))
	}

	if portStr := strings.TrimSpace(c.Query("port")); portStr != "" && portStr != "0" {
		if portNum, err := strconv.Atoi(portStr); err == nil && portNum > 0 {
			q = q.Where("port = ?", portNum)
		}
	}

	if statusStr := strings.TrimSpace(c.Query("status")); statusStr != "" {
		q = q.Where("status = ?", statusStr)
	}

	if protoStr := strings.ToLower(strings.TrimSpace(c.Query("protocol"))); protoStr != "" {
		switch protoStr {
		case "http":
			q = q.Where("protocol IN ?", []string{"http", "https_connect"})
		case "socks5":
			q = q.Where("protocol = ? OR protocol = ''", "socks5")
		default:
			q = q.Where("protocol = ?", protoStr)
		}
	}

	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		var matchedDevIDs []uint
		devQ := s.db.Model(&model.Device{}).Where("name LIKE ? OR asset_code LIKE ? OR mcms_asset_code LIKE ?", like, like, like)
		devQ = auth.ApplyDeviceScope(devQ, ua.Scope, "group_id")
		devQ.Pluck("id", &matchedDevIDs)

		if len(matchedDevIDs) > 0 {
			q = q.Where("target_host LIKE ? OR client_ip LIKE ? OR username LIKE ? OR error_msg LIKE ? OR device_id IN ?",
				like, like, like, like, matchedDevIDs)
		} else {
			q = q.Where("target_host LIKE ? OR client_ip LIKE ? OR username LIKE ? OR error_msg LIKE ?",
				like, like, like, like)
		}
	}

	var total int64
	q.Count(&total)

	var list []model.ProxyAccessLog
	if err := q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list).Error; err != nil {
		ServerError(c, "查询代理连接日志失败: "+err.Error())
		return
	}

	if len(list) > 0 {
		idSet := make(map[uint]struct{}, len(list))
		ids := make([]uint, 0, len(list))
		for _, item := range list {
			if item.DeviceID > 0 {
				if _, seen := idSet[item.DeviceID]; !seen {
					idSet[item.DeviceID] = struct{}{}
					ids = append(ids, item.DeviceID)
				}
			}
		}
		if len(ids) > 0 {
			var devs []model.Device
			s.db.Where("id IN ?", ids).Find(&devs)
			devMap := make(map[uint]model.Device, len(devs))
			for _, d := range devs {
				devMap[d.ID] = d
			}
			for i := range list {
				if d, ok := devMap[list[i].DeviceID]; ok {
					list[i].DeviceName = d.Name
					ac := strings.TrimSpace(d.AssetCode)
					if ac == "" {
						ac = strings.TrimSpace(d.McmsAssetCode)
					}
					list[i].AssetCode = ac
				}
			}
		}
	}

	OK(c, PageData{
		List:     list,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	})
}

func (s *Server) handleClearProxyLogs(c *gin.Context) {
	ua := getUserAccess(c)
	allowedIDs, unrestricted := auth.AllowedDeviceIDs(s.db, ua.Scope)
	if !unrestricted && len(allowedIDs) == 0 {
		OK(c, gin.H{"deleted": 0})
		return
	}

	var targetDeviceID uint
	if devStr := strings.TrimSpace(c.Query("deviceId")); devStr != "" && devStr != "0" {
		v, err := strconv.ParseUint(devStr, 10, 64)
		if err != nil || v == 0 {
			BadRequest(c, "无效的 deviceId 参数")
			return
		}
		targetDeviceID = uint(v)
	} else {
		var body struct {
			DeviceID uint `json:"deviceId"`
		}
		_ = c.ShouldBindJSON(&body)
		targetDeviceID = body.DeviceID
	}

	q := s.db.Model(&model.ProxyAccessLog{})
	if targetDeviceID > 0 {
		if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, targetDeviceID); !allowed {
			Forbidden(c, "无权清理该设备的代理日志")
			return
		}
		q = q.Where("device_id = ?", targetDeviceID)
	} else if !unrestricted {
		q = q.Where("device_id IN ?", allowedIDs)
	} else {
		q = q.Where("1 = 1")
	}

	res := q.Delete(&model.ProxyAccessLog{})
	if res.Error != nil {
		ServerError(c, "清理代理连接日志失败: "+res.Error.Error())
		return
	}
	OK(c, gin.H{
		"deleted": res.RowsAffected,
	})
}
