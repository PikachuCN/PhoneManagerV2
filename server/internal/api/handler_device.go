package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"gorm.io/gorm"
)

func (s *Server) enrichDevices(devices []model.Device) {
	if len(devices) == 0 {
		return
	}

	// Group names lookup
	var groups []model.DeviceGroup
	s.db.Find(&groups)
	grpMap := make(map[uint]string, len(groups))
	for _, g := range groups {
		grpMap[g.ID] = g.Name
	}

	// Proxy ports lookup
	ids := make([]uint, 0, len(devices))
	for _, d := range devices {
		ids = append(ids, d.ID)
	}
	var ports []model.DeviceProxyPort
	s.db.Where("device_id IN ?", ids).Find(&ports)
	portMap := make(map[uint]model.DeviceProxyPort, len(ports))
	for _, p := range ports {
		portMap[p.DeviceID] = p
	}

	var quotaMap map[uint]worker.TrafficQuotaSnapshot
	if s.quotaGuard != nil {
		quotaMap = s.quotaGuard.EvaluateDevicesBatch(devices)
	}

	for i := range devices {
		d := &devices[i]
		if sess, ok := s.hub.GetByDeviceID(d.ID); ok {
			d.IsOnline = true
			t := sess.ConnectedAt
			d.TunnelConnectedAt = &t
		} else if sess, ok := s.hub.GetByUUID(d.DeviceUUID); ok {
			d.IsOnline = true
			t := sess.ConnectedAt
			d.TunnelConnectedAt = &t
		}
		if gName, ok := grpMap[d.GroupID]; ok {
			d.GroupName = gName
		}
		if p, ok := portMap[d.ID]; ok {
			d.ProxyPort = p.Port
			d.ProxyPortEnabled = p.Enabled
		}
		if snap, ok := quotaMap[d.ID]; ok {
			d.TodayAgentBytes = snap.TodayAgentBytes
			d.TodayProxyBytes = snap.TodayProxyBytes
			d.TodayCellularBytes = snap.TodayCellularBytes
			d.MonthAgentBytes = snap.MonthAgentBytes
			d.MonthProxyBytes = snap.MonthProxyBytes
			d.MonthCellularBytes = snap.MonthCellularBytes
			d.EffectiveDailyQuotaMB = snap.DailyQuotaMB
			d.EffectiveMonthlyQuotaMB = snap.MonthlyQuotaMB
			d.QuotaExceeded = snap.QuotaExceeded
			d.QuotaReason = snap.QuotaReason
		}
		if s.snapshots != nil {
			if meta, ok := s.snapshots.GetMeta(d.ID); ok {
				t := meta.UpdatedAt
				d.HasSnapshot = true
				d.SnapshotAt = &t
			}
		}
	}
}

func (s *Server) handleListDevices(c *gin.Context) {
	ua := getUserAccess(c)
	page, pageSize, offset := parsePagination(c)

	list, total, err := s.queryDevicesPaginated(c, ua, page, pageSize, offset)
	if err != nil {
		ServerError(c, "查询设备列表失败: "+err.Error())
		return
	}
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

func (s *Server) handleGetDevice(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	slice := []model.Device{*dev}
	s.enrichDevices(slice)
	OK(c, slice[0])
}

func normalizeDeviceCustomFieldsInput(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "[]", nil
	}
	var items []model.DeviceCustomField
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		asStr = strings.TrimSpace(asStr)
		if asStr == "" {
			return "[]", nil
		}
		if err := json.Unmarshal([]byte(asStr), &items); err != nil {
			return "", fmt.Errorf("自定义字段 JSON 格式无效: %w", err)
		}
	} else {
		if err := json.Unmarshal(raw, &items); err != nil {
			return "", fmt.Errorf("自定义字段格式无效，需为 [{\"label\",\"value\"}] 数组")
		}
	}

	cleaned := make([]model.DeviceCustomField, 0, len(items))
	for _, it := range items {
		lbl := strings.TrimSpace(it.Label)
		val := strings.TrimSpace(it.Value)
		if lbl == "" && val == "" {
			continue
		}
		if lbl == "" {
			return "", fmt.Errorf("自定义字段标签不能为空")
		}
		if len([]rune(lbl)) > 64 {
			return "", fmt.Errorf("自定义字段标签长度不能超过 64 个字符")
		}
		if len([]rune(val)) > 256 {
			return "", fmt.Errorf("自定义字段内容长度不能超过 256 个字符")
		}
		cleaned = append(cleaned, model.DeviceCustomField{Label: lbl, Value: val})
	}
	if len(cleaned) > 12 {
		return "", fmt.Errorf("自定义展示字段最多支持 12 项")
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func validateQuotaBypassPeriod(period string) error {
	p := strings.TrimSpace(period)
	if p == "" {
		return nil
	}
	if len(p) == 10 {
		if _, err := time.Parse("2006-01-02", p); err == nil {
			return nil
		}
	}
	if len(p) == 7 {
		if _, err := time.Parse("2006-01", p); err == nil {
			return nil
		}
	}
	return fmt.Errorf("quotaBypassPeriod 格式须为 YYYY-MM-DD、YYYY-MM 或空")
}

func (s *Server) handleUpdateDevice(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		Name                *string         `json:"name"`
		AssetCode           *string         `json:"assetCode"`
		GroupID             *uint           `json:"groupId"`
		OwnerName           *string         `json:"ownerName"`
		WechatAccount       *string         `json:"wechatAccount"`
		CustomFields        json.RawMessage `json:"customFields"`
		PhoneNumber         *string         `json:"phoneNumber"`
		Tags                *string         `json:"tags"`
		Remark              *string         `json:"remark"`
		AgentChannel        *string         `json:"agentChannel"`
		HeartbeatIntervalMs *int64          `json:"heartbeatIntervalMs"`
		DailyQuotaMB        *int64          `json:"dailyQuotaMb"`
		MonthlyQuotaMB      *int64          `json:"monthlyQuotaMb"`
		QuotaBypassPeriod   *string         `json:"quotaBypassPeriod"`
		AdbdPort            *int            `json:"adbdPort"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数格式错误")
		return
	}

	updates := map[string]any{}
	if req.Name != nil {
		updates["name"] = strings.TrimSpace(*req.Name)
	}
	if req.AssetCode != nil {
		updates["asset_code"] = strings.TrimSpace(*req.AssetCode)
	}
	if req.GroupID != nil {
		if !ua.Scope.CanAccessGroup(*req.GroupID) {
			Forbidden(c, "无权将设备移动到目标分组")
			return
		}
		updates["group_id"] = *req.GroupID
	}
	if req.OwnerName != nil {
		updates["owner_name"] = strings.TrimSpace(*req.OwnerName)
	}
	if req.WechatAccount != nil {
		updates["wechat_account"] = strings.TrimSpace(*req.WechatAccount)
	}
	if len(req.CustomFields) > 0 {
		normalized, err := normalizeDeviceCustomFieldsInput(req.CustomFields)
		if err != nil {
			BadRequest(c, err.Error())
			return
		}
		updates["custom_fields"] = normalized
	}
	if req.PhoneNumber != nil {
		updates["phone_number"] = strings.TrimSpace(*req.PhoneNumber)
	}
	if req.Tags != nil {
		updates["tags"] = strings.TrimSpace(*req.Tags)
	}
	if req.Remark != nil {
		updates["remark"] = strings.TrimSpace(*req.Remark)
	}
	if req.AgentChannel != nil && (*req.AgentChannel == "stable" || *req.AgentChannel == "beta" || *req.AgentChannel == "manual") {
		updates["agent_channel"] = *req.AgentChannel
	}
	if req.HeartbeatIntervalMs != nil {
		iv := *req.HeartbeatIntervalMs
		if iv > 0 && iv < 30000 {
			iv = 30000
		}
		if iv > 1800000 {
			iv = 1800000
		}
		updates["heartbeat_interval_ms"] = iv
	}
	if req.DailyQuotaMB != nil {
		if *req.DailyQuotaMB < 0 {
			BadRequest(c, "日流量上限不能为负数")
			return
		}
		updates["daily_quota_mb"] = *req.DailyQuotaMB
	}
	if req.MonthlyQuotaMB != nil {
		if *req.MonthlyQuotaMB < 0 {
			BadRequest(c, "月流量上限不能为负数")
			return
		}
		updates["monthly_quota_mb"] = *req.MonthlyQuotaMB
	}
	if req.QuotaBypassPeriod != nil {
		bp := strings.TrimSpace(*req.QuotaBypassPeriod)
		if err := validateQuotaBypassPeriod(bp); err != nil {
			BadRequest(c, err.Error())
			return
		}
		updates["quota_bypass_period"] = bp
	}
	if req.AdbdPort != nil && *req.AdbdPort > 0 && *req.AdbdPort <= 65535 {
		updates["adbd_port"] = *req.AdbdPort
	}

	if len(updates) > 0 {
		if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(updates).Error; err != nil {
			ServerError(c, "更新设备失败: "+err.Error())
			return
		}
		if s.quotaGuard != nil {
			s.quotaGuard.InvalidateDevice(dev.ID)
		}
	}
	_ = s.db.First(dev, dev.ID)
	if len(updates) > 0 && s.isDeviceOnline(dev) {
		devCopy := *dev
		go s.pushDeviceSync(&devCopy, "device_updated")
	}
	slice := []model.Device{*dev}
	s.enrichDevices(slice)
	OK(c, slice[0])
}

// handleDeviceQuotaBypass toggles temporary daily/monthly traffic quota circuit-break exemption
// and immediately pushes a heartbeat trigger command when the device is online.
func (s *Server) handleDeviceQuotaBypass(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		Mode string `json:"mode" binding:"required"` // today | month | clear
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请提供 mode 参数（today / month / clear）")
		return
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	var period string
	switch mode {
	case "today":
		period = time.Now().Format("2006-01-02")
	case "month":
		period = time.Now().Format("2006-01")
	case "clear":
		period = ""
	default:
		BadRequest(c, "mode 仅支持 today、month 或 clear")
		return
	}

	if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Update("quota_bypass_period", period).Error; err != nil {
		ServerError(c, "更新流量限流豁免状态失败: "+err.Error())
		return
	}
	if s.quotaGuard != nil {
		s.quotaGuard.InvalidateDevice(dev.ID)
	}

	syncedNow := false
	if s.hub != nil && (s.hub.IsDeviceIDOnline(dev.ID) || s.hub.IsOnline(dev.DeviceUUID)) {
		_, syncedNow = s.dispatchCommandToDevice(dev, "heartbeat", map[string]any{
			"reason":            "quota_bypass",
			"mode":              mode,
			"quotaBypassPeriod": period,
		}, ua.User.Username)
	}

	_ = s.db.First(dev, dev.ID)
	slice := []model.Device{*dev}
	s.enrichDevices(slice)
	OK(c, struct {
		model.Device
		Mode      string `json:"mode"`
		SyncedNow bool   `json:"syncedNow"`
	}{
		Device:    slice[0],
		Mode:      mode,
		SyncedNow: syncedNow,
	})
}

// handleDeleteDevice supports dual-mode delete:
//   - permanent=false (default): soft-disable (status=-1, isPermanentlyDeleted=true) & disconnect tunnel
//   - permanent=true: hard-delete device + all child tables
func (s *Server) handleDeleteDevice(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	permanent := strings.EqualFold(c.Query("permanent"), "true") || c.Query("permanent") == "1"

	// Stop dedicated SOCKS5 port and disconnect active tunnel
	s.portMgr.StopPort(dev.ID)
	if sess, ok := s.hub.GetByUUID(dev.DeviceUUID); ok {
		_ = sess.Close()
	}

	if permanent {
		if s.quotaGuard != nil {
			s.quotaGuard.InvalidateDevice(dev.ID)
		}
		if err := s.hardDeleteDevice(dev.ID); err != nil {
			ServerError(c, "永久删除设备失败: "+err.Error())
			return
		}
		OKMsg(c, "设备已永久删除", nil)
		return
	}

	if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
		"status":                 -1,
		"is_permanently_deleted": true,
	}).Error; err != nil {
		ServerError(c, "停用设备失败: "+err.Error())
		return
	}
	OKMsg(c, "设备已停用", nil)
}

func (s *Server) hardDeleteDevice(deviceID uint) error {
	if s.snapshots != nil {
		s.snapshots.Delete(deviceID)
	}
	var recs []model.DeviceRecording
	if err := s.db.Select("id", "file_path").Where("device_id = ?", deviceID).Find(&recs).Error; err == nil {
		recDir := s.recordingsDir()
		for _, rec := range recs {
			if rec.FilePath != "" && isPathWithinDir(recDir, rec.FilePath) {
				_ = os.Remove(rec.FilePath)
			}
		}
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceProxyPort{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceStatusSnapshot{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceTrafficDaily{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceApp{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceAppEvent{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceLog{})
		tx.Where("device_id = ?", deviceID).Delete(&model.OtaTask{})
		tx.Where("device_id = ?", deviceID).Delete(&model.WallpaperTask{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceCommand{})
		tx.Where("device_id = ?", deviceID).Delete(&model.DeviceRecording{})
		tx.Where("device_id = ?", deviceID).Delete(&model.AlertHistory{})
		tx.Where("device_id = ?", deviceID).Delete(&model.ProxyAccessLog{})
		return tx.Delete(&model.Device{}, deviceID).Error
	})
}

func (s *Server) handleReactivateDevice(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
		"status":                 1,
		"is_permanently_deleted": false,
	}).Error; err != nil {
		ServerError(c, "恢复设备失败")
		return
	}
	if s.portMgr != nil {
		s.portMgr.EnsureDevicePortIfAuto(dev.ID)
	}
	OKMsg(c, "设备已恢复激活", nil)
}

func (s *Server) handleResetDeviceSecret(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	plain := "pms_" + auth.RandomHex(24)
	hash, err := auth.HashPassword(plain)
	if err != nil {
		ServerError(c, "生成密钥失败")
		return
	}
	if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Update("device_secret_hash", hash).Error; err != nil {
		ServerError(c, "重置密钥失败")
		return
	}
	if sess, ok := s.hub.GetByUUID(dev.DeviceUUID); ok {
		_ = sess.Close()
	}
	OK(c, gin.H{
		"deviceId":     dev.ID,
		"deviceUuid":   dev.DeviceUUID,
		"deviceSecret": plain,
	})
}

func (s *Server) handleDeviceLocations(c *gin.Context) {
	ua := getUserAccess(c)
	q := s.db.Model(&model.Device{}).Where("status >= 0 AND (latitude <> 0 OR longitude <> 0)")
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	if grpStr := strings.TrimSpace(c.Query("groupId")); grpStr != "" && grpStr != "0" {
		q = q.Where("group_id = ?", grpStr)
	}
	var list []model.Device
	q.Order("location_updated_at DESC").Find(&list)
	s.enrichDevices(list)
	OK(c, list)
}

func (s *Server) handleDeviceDuplicates(c *gin.Context) {
	ua := getUserAccess(c)
	q := s.db.Model(&model.Device{}).Where("status >= 0")
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	var devices []model.Device
	q.Order("id ASC").Find(&devices)
	s.enrichDevices(devices)

	type dupGroup struct {
		MatchType string         `json:"matchType"`
		MatchKey  string         `json:"matchKey"`
		Devices   []model.Device `json:"devices"`
	}

	buckets := make(map[string][]model.Device)
	bucketType := make(map[string]string)
	add := func(kind, val string, d model.Device) {
		val = strings.ToUpper(strings.TrimSpace(val))
		if val == "" || val == "UNKNOWN" {
			return
		}
		k := kind + ":" + val
		for _, ex := range buckets[k] {
			if ex.ID == d.ID {
				return
			}
		}
		buckets[k] = append(buckets[k], d)
		bucketType[k] = kind
	}

	for _, d := range devices {
		add("IMEI", d.IMEI, d)
		add("IMEI", d.IMEI2, d)
		add("SN", d.SerialNumber, d)
	}

	var result []dupGroup
	for k, list := range buckets {
		if len(list) >= 2 {
			parts := strings.SplitN(k, ":", 2)
			result = append(result, dupGroup{
				MatchType: bucketType[k],
				MatchKey:  parts[1],
				Devices:   list,
			})
		}
	}
	OK(c, result)
}

func (s *Server) handleMergeDevices(c *gin.Context) {
	ua := getUserAccess(c)
	survivorID, ok1 := parseUintParam(c, "id")
	loserID, ok2 := parseUintParam(c, "loserId")
	if !ok1 || !ok2 || survivorID == loserID {
		BadRequest(c, "无效的设备合并参数")
		return
	}
	if _, ok := auth.CanAccessDevice(s.db, ua.Scope, survivorID); !ok {
		NotFound(c, "主设备不存在或无权访问")
		return
	}
	if _, ok := auth.CanAccessDevice(s.db, ua.Scope, loserID); !ok {
		NotFound(c, "待合并设备不存在或无权访问")
		return
	}
	if err := s.mergeDevicesInternal(survivorID, loserID, ""); err != nil {
		ServerError(c, "合并设备失败: "+err.Error())
		return
	}
	var survivor model.Device
	s.db.First(&survivor, survivorID)
	slice := []model.Device{survivor}
	s.enrichDevices(slice)
	OK(c, slice[0])
}

func (s *Server) mergeDevicesInternal(survivorID, loserID uint, adoptUUID string) error {
	s.portMgr.StopPort(loserID)
	var loser model.Device
	if err := s.db.First(&loser, loserID).Error; err != nil {
		return err
	}
	if sess, ok := s.hub.GetByUUID(loser.DeviceUUID); ok {
		_ = sess.Close()
	}

	return s.db.Transaction(func(tx *gorm.DB) error {
		var survivor model.Device
		if err := tx.First(&survivor, survivorID).Error; err != nil {
			return err
		}

		// Migrate non-unique child tables to survivor
		tx.Model(&model.DeviceStatusSnapshot{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.DeviceAppEvent{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.DeviceLog{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.OtaTask{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.WallpaperTask{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.DeviceCommand{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.DeviceRecording{}).Where("device_id = ?", loserID).Updates(map[string]any{
			"device_id": survivorID,
			"group_id":  survivor.GroupID,
		})
		tx.Model(&model.AlertHistory{}).Where("device_id = ?", loserID).Update("device_id", survivorID)
		tx.Model(&model.ProxyAccessLog{}).Where("device_id = ?", loserID).Update("device_id", survivorID)

		// Delete loser's unique-keyed rows to avoid constraint conflicts, then delete loser
		tx.Where("device_id = ?", loserID).Delete(&model.DeviceProxyPort{})
		tx.Where("device_id = ?", loserID).Delete(&model.DeviceApp{})
		tx.Where("device_id = ?", loserID).Delete(&model.DeviceTrafficDaily{})
		if err := tx.Delete(&model.Device{}, loserID).Error; err != nil {
			return err
		}

		// Fill missing hardware fields from loser
		updates := map[string]any{}
		if adoptUUID != "" {
			updates["device_uuid"] = adoptUUID
		}
		if survivor.IMEI == "" && loser.IMEI != "" {
			updates["imei"] = loser.IMEI
		}
		if survivor.IMEI2 == "" && loser.IMEI2 != "" {
			updates["imei2"] = loser.IMEI2
		}
		if survivor.SerialNumber == "" && loser.SerialNumber != "" {
			updates["serial_number"] = loser.SerialNumber
		}
		if survivor.AssetCode == "" && loser.AssetCode != "" {
			updates["asset_code"] = loser.AssetCode
		}
		if survivor.OwnerName == "" && loser.OwnerName != "" {
			updates["owner_name"] = loser.OwnerName
		}
		if survivor.WechatAccount == "" && loser.WechatAccount != "" {
			updates["wechat_account"] = loser.WechatAccount
		}
		if (survivor.CustomFields == "" || survivor.CustomFields == "[]") && loser.CustomFields != "" {
			updates["custom_fields"] = loser.CustomFields
		}
		if strings.TrimSpace(survivor.OsName) == "" && strings.TrimSpace(loser.OsName) != "" {
			updates["os_name"] = strings.TrimSpace(loser.OsName)
		}
		if strings.TrimSpace(survivor.OsVersion) == "" && strings.TrimSpace(loser.OsVersion) != "" {
			updates["os_version"] = strings.TrimSpace(loser.OsVersion)
		}
		if strings.TrimSpace(survivor.OsBuild) == "" && strings.TrimSpace(loser.OsBuild) != "" {
			updates["os_build"] = strings.TrimSpace(loser.OsBuild)
		}
		if len(updates) > 0 {
			if err := tx.Model(&model.Device{}).Where("id = ?", survivorID).Updates(updates).Error; err != nil {
				return err
			}
		}
		if s.quotaGuard != nil {
			s.quotaGuard.InvalidateDevice(survivorID)
			s.quotaGuard.InvalidateDevice(loserID)
		}
		return nil
	})
}

// handleSyncFromUSB upserts device hardware details captured by the browser USB WebADB Provisioning Workbench.
func (s *Server) handleSyncFromUSB(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceUUID           string `json:"deviceUuid"`
		Name                 string `json:"name"`
		AssetCode            string `json:"assetCode"`
		GroupID              uint   `json:"groupId"`
		Manufacturer         string `json:"manufacturer"`
		Brand                string `json:"brand"`
		Model                string `json:"model"`
		CpuModel             string `json:"cpuModel"`
		CpuAbi               string `json:"cpuAbi"`
		AndroidVersion       string `json:"androidVersion"`
		SdkInt               int    `json:"sdkInt"`
		OsName               string `json:"osName"`
		OsVersion            string `json:"osVersion"`
		OsBuild              string `json:"osBuild"`
		ImeEnabled           *bool  `json:"imeEnabled"`
		ImeActive            *bool  `json:"imeActive"`
		ImeAutoSwitch        *bool  `json:"imeAutoSwitch"`
		TotalRamMB           int64  `json:"totalRamMb"`
		TotalStorageGB       int64  `json:"totalStorageGb"`
		ScreenResolution     string `json:"screenResolution"`
		IMEI                 string `json:"imei"`
		IMEI2                string `json:"imei2"`
		MEID                 string `json:"meid"`
		SerialNumber         string `json:"serialNumber"`
		PhoneNumber          string `json:"phoneNumber"`
		AdbdPort             int    `json:"adbdPort"`
		IsEnterpriseMode     bool   `json:"isEnterpriseMode"`
		AccessibilityEnabled bool   `json:"accessibilityEnabled"`
		Remark               string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "USB 同步参数格式错误")
		return
	}

	req.DeviceUUID = strings.TrimSpace(req.DeviceUUID)
	if req.DeviceUUID == "" {
		if req.SerialNumber != "" {
			req.DeviceUUID = "usb-" + req.SerialNumber
		} else {
			req.DeviceUUID = "usb-" + auth.RandomHex(8)
		}
	}

	if req.GroupID > 0 && !ua.Scope.CanAccessGroup(req.GroupID) {
		Forbidden(c, "无权写入目标设备分组")
		return
	}

	// Match by UUID or IMEI/SN (IMEI wins in case of split records)
	var byUUID, byHW model.Device
	foundUUID := s.db.Where("device_uuid = ?", req.DeviceUUID).First(&byUUID).Error == nil
	foundHW := false
	if req.IMEI != "" {
		foundHW = s.db.Where("imei = ? OR imei2 = ?", req.IMEI, req.IMEI).First(&byHW).Error == nil
	}
	if !foundHW && req.SerialNumber != "" {
		foundHW = s.db.Where("serial_number = ?", req.SerialNumber).First(&byHW).Error == nil
	}

	var dev *model.Device
	if foundUUID && foundHW && byUUID.ID != byHW.ID {
		if !ua.Scope.CanAccessGroup(byHW.GroupID) || !ua.Scope.CanAccessGroup(byUUID.GroupID) {
			Forbidden(c, "无权合并或更新其他分组下的设备")
			return
		}
		if byHW.IsPermanentlyDeleted || byUUID.IsPermanentlyDeleted {
			Forbidden(c, "该设备已被停用，请先在已停用列表中恢复激活后再同步")
			return
		}
		_ = s.mergeDevicesInternal(byHW.ID, byUUID.ID, req.DeviceUUID)
		_ = s.db.First(&byHW, byHW.ID)
		dev = &byHW
	} else if foundHW {
		dev = &byHW
	} else if foundUUID {
		dev = &byUUID
	}

	if dev != nil && !ua.Scope.CanAccessGroup(dev.GroupID) {
		Forbidden(c, "无权更新该分组下的设备")
		return
	}

	if dev != nil && dev.IsPermanentlyDeleted {
		Forbidden(c, "该设备已被停用，请先在已停用列表中恢复激活后再同步")
		return
	}

	marketName, cpuMarket := s.resolveMarketName(req.Model)
	if req.AdbdPort <= 0 {
		req.AdbdPort = 5555
	}

	if dev == nil {
		groupID := req.GroupID
		if groupID == 0 {
			var defGrp model.DeviceGroup
			if err := s.db.Where("code = ?", "default").First(&defGrp).Error; err == nil {
				groupID = defGrp.ID
			}
		}
		if !ua.Scope.CanAccessGroup(groupID) {
			Forbidden(c, "无权写入目标设备分组")
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			if marketName != "" {
				name = marketName
			} else if req.Model != "" {
				name = req.Model
			} else {
				name = req.DeviceUUID
			}
		}
		created := model.Device{
			DeviceUUID:           req.DeviceUUID,
			Name:                 name,
			AssetCode:            req.AssetCode,
			GroupID:              groupID,
			Status:               1,
			Manufacturer:         req.Manufacturer,
			Brand:                req.Brand,
			Model:                req.Model,
			MarketName:           marketName,
			CpuModel:             req.CpuModel,
			CpuMarketName:        cpuMarket,
			CpuAbi:               req.CpuAbi,
			AndroidVersion:       req.AndroidVersion,
			SdkInt:               req.SdkInt,
			OsName:               strings.TrimSpace(req.OsName),
			OsVersion:            strings.TrimSpace(req.OsVersion),
			OsBuild:              strings.TrimSpace(req.OsBuild),
			ImeEnabled:           req.ImeEnabled != nil && *req.ImeEnabled,
			ImeActive:            req.ImeActive != nil && *req.ImeActive,
			ImeAutoSwitch:        req.ImeAutoSwitch != nil && *req.ImeAutoSwitch,
			TotalRamMB:           req.TotalRamMB,
			TotalStorageGB:       req.TotalStorageGB,
			ScreenResolution:     req.ScreenResolution,
			IMEI:                 req.IMEI,
			IMEI2:                req.IMEI2,
			MEID:                 req.MEID,
			SerialNumber:         req.SerialNumber,
			PhoneNumber:          req.PhoneNumber,
			AdbdPort:             req.AdbdPort,
			AdbdListening:        true,
			IsEnterpriseMode:     req.IsEnterpriseMode,
			AccessibilityEnabled: req.AccessibilityEnabled,
			AgentChannel:         "stable",
			Remark:               req.Remark,
		}
		if err := s.db.Create(&created).Error; err != nil {
			ServerError(c, "创建设备记录失败: "+err.Error())
			return
		}
		dev = &created
	} else {
		if !ua.Scope.CanAccessGroup(dev.GroupID) {
			Forbidden(c, "无权更新该分组下的设备")
			return
		}
		updates := map[string]any{
			"status":                1,
			"is_enterprise_mode":    req.IsEnterpriseMode,
			"accessibility_enabled": req.AccessibilityEnabled,
			"adbd_port":             req.AdbdPort,
			"adbd_listening":        true,
		}
		if req.DeviceUUID != "" && !strings.HasPrefix(req.DeviceUUID, "usb-") {
			updates["device_uuid"] = req.DeviceUUID
		}
		if req.Name != "" {
			updates["name"] = req.Name
		}
		if req.AssetCode != "" {
			updates["asset_code"] = req.AssetCode
		}
		if req.GroupID > 0 {
			updates["group_id"] = req.GroupID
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
		if cpuMarket != "" {
			updates["cpu_market_name"] = cpuMarket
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
		if req.PhoneNumber != "" {
			updates["phone_number"] = req.PhoneNumber
		}
		if req.Remark != "" {
			updates["remark"] = req.Remark
		}
		if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(updates).Error; err != nil {
			ServerError(c, "更新 USB 设备失败: "+err.Error())
			return
		}
		_ = s.db.First(dev, dev.ID)
	}

	slice := []model.Device{*dev}
	s.enrichDevices(slice)
	OK(c, slice[0])
}

func (s *Server) dispatchCommandToDevice(dev *model.Device, cmdType string, payload any, operator string) (*model.DeviceCommand, bool) {
	cmdID := "cmd-" + auth.RandomHex(8)
	payloadJSON := ""
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			payloadJSON = string(raw)
		}
	}
	cmd := &model.DeviceCommand{
		CommandID:   cmdID,
		DeviceID:    dev.ID,
		CommandType: cmdType,
		Payload:     payloadJSON,
		Status:      "pending",
		CreatedBy:   operator,
	}
	_ = s.db.Create(cmd).Error

	sentNow := false
	if s.hub.IsOnline(dev.DeviceUUID) {
		err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgCommand, cmdID, map[string]any{
			"commandId":   cmdID,
			"commandType": cmdType,
			"payload":     payload,
		})
		if err == nil {
			now := time.Now().UTC()
			cmd.Status = "sent"
			cmd.SentAt = &now
			_ = s.db.Model(cmd).Updates(map[string]any{"status": "sent", "sent_at": now}).Error
			sentNow = true
		}
	}
	return cmd, sentNow
}

func (s *Server) handleDeviceCommand(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		CommandType string `json:"commandType"`
		Type        string `json:"type"`
		Payload     any    `json:"payload"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "命令格式无效")
		return
	}
	cmdType := strings.TrimSpace(req.CommandType)
	if cmdType == "" {
		cmdType = strings.TrimSpace(req.Type)
	}
	if cmdType == "" {
		BadRequest(c, "缺少 commandType")
		return
	}

	cmd, sentNow := s.dispatchCommandToDevice(dev, cmdType, req.Payload, ua.User.Username)
	OK(c, gin.H{
		"commandId":   cmd.CommandID,
		"commandType": cmd.CommandType,
		"sentNow":     sentNow,
		"status":      cmd.Status,
	})
}

// handleDeviceClipboard pushes clipboard text directly over the live Smux Control RPC stream
// without persisting plaintext to device_commands or sys_audit_logs.
func (s *Server) handleDeviceClipboard(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		Text      string `json:"text"`
		Sensitive bool   `json:"sensitive"`
		AutoPaste bool   `json:"autoPaste"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "剪贴板推送参数格式错误")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		BadRequest(c, "剪贴板文本不能为空")
		return
	}
	if len(req.Text) > maxClipboardTextBytes {
		BadRequest(c, "剪贴板文本长度不能超过 64 KiB")
		return
	}

	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		Fail(c, http.StatusConflict, 409, "设备当前离线，剪贴板推送仅支持在线设备实时内存直传（不落库暂存）")
		return
	}

	if err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgClipboardPush, "", clipboardPushPayload{
		Text:      req.Text,
		Sensitive: req.Sensitive,
		AutoPaste: req.AutoPaste,
	}); err != nil {
		Fail(c, http.StatusConflict, 409, "设备当前离线，剪贴板推送仅支持在线设备实时内存直传（不落库暂存）")
		return
	}

	_ = s.db.Create(&model.SysAuditLog{
		UserID:     ua.User.ID,
		Username:   ua.User.Username,
		Action:     "device_clipboard_push",
		Resource:   "device",
		ResourceID: fmt.Sprintf("%d", dev.ID),
		Method:     http.MethodPost,
		Path:       c.Request.URL.Path,
		StatusCode: http.StatusOK,
		ClientIP:   c.ClientIP(),
		Detail: fmt.Sprintf(
			"device=%s length=%d sensitive=%v autoPaste=%v",
			dev.Name, utf8.RuneCountInString(req.Text), req.Sensitive, req.AutoPaste,
		),
		CreatedAt: time.Now().UTC(),
	}).Error
	c.Set(ctxSkipAuditMiddlewareKey, true)

	OK(c, gin.H{
		"dispatched": true,
		"deviceId":   dev.ID,
	})
}

func (s *Server) handleDeviceQueryApps(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	cmd, sentNow := s.dispatchCommandToDevice(dev, "query_installed_apps", map[string]any{}, ua.User.Username)
	OK(c, gin.H{"commandId": cmd.CommandID, "sentNow": sentNow, "status": cmd.Status})
}

func (s *Server) handleBatchDeviceCommand(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs   []uint `json:"deviceIds" binding:"required"`
		CommandType string `json:"commandType"`
		Type        string `json:"type"`
		Payload     any    `json:"payload"`
		GroupID     uint   `json:"groupId"` // used when commandType == "assign_group"
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量操作参数无效")
		return
	}
	cmdType := strings.TrimSpace(req.CommandType)
	if cmdType == "" {
		cmdType = strings.TrimSpace(req.Type)
	}
	if cmdType == "" {
		BadRequest(c, "缺少 commandType")
		return
	}

	var devices []model.Device
	q := s.db.Where("id IN ? AND status >= 0", req.DeviceIDs)
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	q.Find(&devices)

	if cmdType == "assign_group" {
		if !ua.HasPerm("device:edit") {
			Forbidden(c, "缺少 device:edit 权限")
			return
		}
		if !ua.Scope.CanAccessGroup(req.GroupID) {
			Forbidden(c, "无权分配到目标分组")
			return
		}
		ids := make([]uint, 0, len(devices))
		for _, d := range devices {
			ids = append(ids, d.ID)
		}
		if len(ids) > 0 {
			_ = s.db.Model(&model.Device{}).Where("id IN ?", ids).Update("group_id", req.GroupID).Error
			if s.quotaGuard != nil {
				for _, devID := range ids {
					s.quotaGuard.InvalidateDevice(devID)
				}
			}
			for i := range devices {
				devices[i].GroupID = req.GroupID
			}
			s.pushDevicesSyncBatch(devices, "assign_group")
		}
		OK(c, gin.H{"updated": len(ids)})
		return
	}

	sentCount := 0
	queuedCount := 0
	for i := range devices {
		_, sentNow := s.dispatchCommandToDevice(&devices[i], cmdType, req.Payload, ua.User.Username)
		if sentNow {
			sentCount++
		} else {
			queuedCount++
		}
	}
	OK(c, gin.H{
		"total":  len(devices),
		"sent":   sentCount,
		"queued": queuedCount,
	})
}

func (s *Server) handleUpdateEnterprisePolicy(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var policy map[string]any
	if err := c.ShouldBindJSON(&policy); err != nil {
		BadRequest(c, "企业策略 JSON 无效")
		return
	}
	raw, _ := json.Marshal(policy)
	if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Update("enterprise_policy", string(raw)).Error; err != nil {
		ServerError(c, "保存企业策略失败")
		return
	}
	cmd, sentNow := s.dispatchCommandToDevice(dev, "apply_enterprise_policy", policy, ua.User.Username)
	OK(c, gin.H{
		"policy":    policy,
		"commandId": cmd.CommandID,
		"sentNow":   sentNow,
	})
}

func (s *Server) handleDeviceStatusHistory(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	hours := 24
	if hStr := c.Query("hours"); hStr != "" {
		_, _ = fmt.Sscanf(hStr, "%d", &hours)
		if hours <= 0 || hours > 720 {
			hours = 24
		}
	}
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	var list []model.DeviceStatusSnapshot
	s.db.Where("device_id = ? AND report_time >= ?", id, since).Order("report_time ASC").Limit(500).Find(&list)
	OK(c, list)
}

func (s *Server) handleDeviceTraffic(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	days := 30
	if dStr := c.Query("days"); dStr != "" {
		_, _ = fmt.Sscanf(dStr, "%d", &days)
		if days <= 0 || days > 365 {
			days = 30
		}
	}
	since := time.Now().AddDate(0, 0, -days).Format("2006-01-02")
	var list []model.DeviceTrafficDaily
	s.db.Where("device_id = ? AND date >= ?", id, since).Order("date ASC").Find(&list)

	var totalProxy, totalSystem, totalMobile, totalWifi, totalAgent, totalAgentCellular int64
	for _, r := range list {
		totalProxy += r.ProxyTxBytes + r.ProxyRxBytes
		totalSystem += r.ApkDownloadBytes + r.LogUploadBytes
		totalMobile += r.MobileTxBytes + r.MobileRxBytes
		totalWifi += r.WifiTxBytes + r.WifiRxBytes
		totalAgent += r.AgentTxBytes + r.AgentRxBytes
		totalAgentCellular += r.AgentCellularBytes
	}

	var snap worker.TrafficQuotaSnapshot
	if s.quotaGuard != nil {
		snap = s.quotaGuard.EvaluateDevice(dev)
	}

	OK(c, gin.H{
		"daily": list,
		"summary": gin.H{
			"proxyBytes":              totalProxy,
			"systemBytes":             totalSystem,
			"mobileBytes":             totalMobile,
			"wifiBytes":               totalWifi,
			"agentBytes":              totalAgent,
			"agentCellularBytes":      totalAgentCellular,
			"todayAgentBytes":         snap.TodayAgentBytes,
			"todayCellularBytes":      snap.TodayCellularBytes,
			"todayProxyBytes":         snap.TodayProxyBytes,
			"monthAgentBytes":         snap.MonthAgentBytes,
			"monthCellularBytes":      snap.MonthCellularBytes,
			"monthProxyBytes":         snap.MonthProxyBytes,
			"effectiveDailyQuotaMb":   snap.DailyQuotaMB,
			"effectiveMonthlyQuotaMb": snap.MonthlyQuotaMB,
			"autoCircuitBreak":        snap.AutoCircuitBreak,
			"quotaMetric":             snap.QuotaMetric,
			"quotaBypassPeriod":       snap.QuotaBypassPeriod,
			"quotaExceeded":           snap.QuotaExceeded,
			"quotaReason":             snap.QuotaReason,
		},
	})
}

func (s *Server) handleDeviceApps(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	q := s.db.Where("device_id = ?", id)
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("package_name LIKE ? OR app_name LIKE ?", like, like)
	}
	if thirdParty := strings.ToLower(strings.TrimSpace(c.Query("thirdPartyOnly"))); thirdParty == "true" || thirdParty == "1" {
		q = q.Where("is_system = ?", false)
	}
	var list []model.DeviceApp
	q.Order("is_system ASC, app_name ASC").Find(&list)
	OK(c, list)
}

func (s *Server) handleDeviceAppEvents(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.DeviceAppEvent{}).Where("device_id = ?", id)
	var total int64
	q.Count(&total)
	var list []model.DeviceAppEvent
	q.Order("event_time DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

func (s *Server) handleDeviceLogs(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.DeviceLog{}).Where("device_id = ?", id)
	if lvl := strings.ToUpper(strings.TrimSpace(c.Query("level"))); lvl != "" {
		q = q.Where("level = ?", lvl)
	}
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("tag LIKE ? OR message LIKE ?", like, like)
	}
	var total int64
	q.Count(&total)
	var list []model.DeviceLog
	q.Order("log_time DESC").Limit(pageSize).Offset(offset).Find(&list)
	OK(c, PageData{List: list, Total: total, Page: page, PageSize: pageSize})
}

func (s *Server) handleDevicePurge(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	var req struct {
		RetentionDays int `json:"retentionDays"`
	}
	_ = c.ShouldBindJSON(&req)
	stats, err := worker.PurgeDeviceData(s.db, id, req.RetentionDays)
	if err != nil {
		ServerError(c, "清理设备数据失败: "+err.Error())
		return
	}
	OK(c, stats)
}

func (s *Server) handleDeviceWebAdbWS(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	s.webAdbGW.ServeWS(c, dev, ua.User.ID, ua.User.Username)
}

func sanitizeWebAdbAuditAction(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '_' || r == '-' || r == ':' || r == '.' {
			b.WriteRune(r)
			if b.Len() >= 64 {
				break
			}
		}
	}
	return b.String()
}

func normalizeWebAdbAuditResult(raw string) string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	switch cleaned {
	case "", "success":
		return "success"
	case "failed":
		return "failed"
	case "warning":
		return "warning"
	default:
		cleaned = strings.NewReplacer("\r", " ", "\n", " ").Replace(cleaned)
		return truncateRunes(cleaned, 32)
	}
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

// handleDeviceWebAdbAudit records fine-grained sensitive remote WebADB operations into SysAuditLog.
func (s *Server) handleDeviceWebAdbAudit(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		Action string `json:"action"`
		Target string `json:"target"`
		Result string `json:"result"`
		Detail string `json:"detail"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "审计参数格式错误")
		return
	}

	action := sanitizeWebAdbAuditAction(req.Action)
	if action == "" {
		BadRequest(c, "审计操作类型 action 不能为空")
		return
	}

	result := normalizeWebAdbAuditResult(req.Result)
	lineCleaner := strings.NewReplacer("\r", " ", "\n", " ")
	target := truncateRunes(lineCleaner.Replace(req.Target), 256)
	detail := truncateRunes(lineCleaner.Replace(req.Detail), 1024)

	detailParts := []string{
		fmt.Sprintf("device=%s", strings.TrimSpace(dev.Name)),
		fmt.Sprintf("uuid=%s", strings.TrimSpace(dev.DeviceUUID)),
		fmt.Sprintf("result=%s", result),
	}
	if target != "" {
		detailParts = append(detailParts, fmt.Sprintf("target=%s", target))
	}
	if detail != "" {
		detailParts = append(detailParts, fmt.Sprintf("detail=%s", detail))
	}

	if err := s.db.Create(&model.SysAuditLog{
		UserID:     ua.User.ID,
		Username:   ua.User.Username,
		Action:     "webadb:" + action,
		Resource:   "device",
		ResourceID: fmt.Sprintf("%d", dev.ID),
		Method:     "ADB",
		Path:       c.Request.URL.Path,
		StatusCode: http.StatusOK,
		ClientIP:   c.ClientIP(),
		Detail:     strings.Join(detailParts, " | "),
		CreatedAt:  time.Now().UTC(),
	}).Error; err != nil {
		ServerError(c, "写入 WebADB 审计日志失败: "+err.Error())
		return
	}

	c.Set(ctxAuditHandledKey, true)
	OK(c, gin.H{"recorded": true})
}

func (s *Server) handleDeviceAccessibilityWS(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	s.accHub.ServeWS(c, dev, ua.User.ID, ua.User.Username)
}

// ======================== Device Wall & Low-Bandwidth Snapshots ========================

type deviceWallCard struct {
	model.Device
	ActiveStreams  int        `json:"activeStreams"`
	HasSnapshot    bool       `json:"hasSnapshot"`
	SnapshotAt     *time.Time `json:"snapshotAt,omitempty"`
	SnapshotWidth  int        `json:"snapshotWidth,omitempty"`
	SnapshotHeight int        `json:"snapshotHeight,omitempty"`
	SnapshotURL    string     `json:"snapshotUrl,omitempty"`
}

func (s *Server) handleDevicesWall(c *gin.Context) {
	ua := getUserAccess(c)

	// First compute summary across ALL active devices visible to the caller's DataScope
	baseQ := auth.ApplyDeviceScope(s.db.Model(&model.Device{}).Where("status >= 0"), ua.Scope, "group_id")
	var allScoped []model.Device
	baseQ.Order("id DESC").Find(&allScoped)

	totalCount := len(allScoped)
	onlineTotal := 0
	withSnapshotTotal := 0
	cellularTotal := 0
	for _, d := range allScoped {
		if s.hub.IsOnline(d.DeviceUUID) {
			onlineTotal++
			if d.CellularReady {
				cellularTotal++
			}
		} else if d.CellularReady {
			cellularTotal++
		}
		if s.snapshots != nil {
			if _, ok := s.snapshots.GetMeta(d.ID); ok {
				withSnapshotTotal++
			}
		}
	}

	// Apply interactive wall toolbar filters
	q := auth.ApplyDeviceScope(s.db.Model(&model.Device{}).Where("status >= 0"), ua.Scope, "group_id")
	if grpStr := strings.TrimSpace(c.Query("groupId")); grpStr != "" && grpStr != "0" {
		q = q.Where("group_id = ?", grpStr)
	}
	if cellStr := strings.ToLower(strings.TrimSpace(c.Query("cellularReady"))); cellStr == "true" || cellStr == "1" {
		q = q.Where("cellular_ready = ?", true)
	} else if cellStr == "false" || cellStr == "0" {
		q = q.Where("cellular_ready = ?", false)
	}
	if osFamily := strings.TrimSpace(c.Query("osFamily")); osFamily != "" {
		q = applyOsFamilyFilter(q, osFamily)
	}
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		like := "%" + strings.ToLower(kw) + "%"
		q = q.Where("LOWER(name) LIKE ? OR LOWER(device_uuid) LIKE ? OR LOWER(asset_code) LIKE ? OR LOWER(mcms_asset_code) LIKE ? OR LOWER(owner_name) LIKE ? OR LOWER(mcms_custodian_name) LIKE ? OR LOWER(wechat_account) LIKE ? OR LOWER(custom_fields) LIKE ? OR LOWER(model) LIKE ? OR LOWER(market_name) LIKE ? OR LOWER(os_name) LIKE ? OR LOWER(os_version) LIKE ? OR LOWER(public_ip) LIKE ? OR LOWER(public_ip_location) LIKE ? OR LOWER(carrier) LIKE ?",
			like, like, like, like, like, like, like, like, like, like, like, like, like, like, like)
	}

	onlineParam := strings.ToLower(strings.TrimSpace(c.Query("online")))
	if onlineParam == "true" || onlineParam == "1" {
		onlineIDs := s.hub.OnlineDeviceIDs()
		if len(onlineIDs) == 0 {
			OK(c, gin.H{
				"list": []deviceWallCard{},
				"summary": gin.H{
					"total":         totalCount,
					"online":        onlineTotal,
					"withSnapshot":  withSnapshotTotal,
					"cellularReady": cellularTotal,
				},
			})
			return
		}
		q = q.Where("id IN ?", onlineIDs)
	} else if onlineParam == "false" || onlineParam == "0" {
		onlineIDs := s.hub.OnlineDeviceIDs()
		if len(onlineIDs) > 0 {
			q = q.Where("id NOT IN ?", onlineIDs)
		}
	}

	var devices []model.Device
	q.Order("id DESC").Find(&devices)
	s.enrichDevices(devices)

	cards := make([]deviceWallCard, 0, len(devices))
	for _, d := range devices {
		card := deviceWallCard{Device: d}
		if sess, ok := s.hub.GetByUUID(d.DeviceUUID); ok {
			card.ActiveStreams = sess.ActiveStreams()
		}
		if s.snapshots != nil {
			if meta, ok := s.snapshots.GetMeta(d.ID); ok {
				t := meta.UpdatedAt
				card.HasSnapshot = true
				card.SnapshotAt = &t
				card.SnapshotWidth = meta.Width
				card.SnapshotHeight = meta.Height
				card.SnapshotURL = fmt.Sprintf("/api/v1/devices/%d/snapshot?v=%d", d.ID, t.UnixMilli())
			}
		}
		cards = append(cards, card)
	}

	OK(c, gin.H{
		"list": cards,
		"summary": gin.H{
			"total":         totalCount,
			"online":        onlineTotal,
			"withSnapshot":  withSnapshotTotal,
			"cellularReady": cellularTotal,
		},
	})
}

func (s *Server) handleGetDeviceSnapshot(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	if _, allowed := auth.CanAccessDevice(s.db, ua.Scope, id); !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.snapshots == nil {
		NotFound(c, "快照存储未初始化")
		return
	}

	raw, meta, err := s.snapshots.Read(id)
	if err != nil {
		NotFound(c, "暂无该设备的屏幕快照")
		return
	}

	if inm := strings.TrimSpace(c.GetHeader("If-None-Match")); inm != "" && inm == meta.ETag {
		c.Status(http.StatusNotModified)
		return
	}

	c.Header("ETag", meta.ETag)
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "image/webp", raw)
}

func normalizeSnapshotParams(maxWidth, quality int) (int, int) {
	if maxWidth <= 0 {
		maxWidth = 360
	} else if maxWidth < 180 {
		maxWidth = 180
	} else if maxWidth > 1080 {
		maxWidth = 1080
	}
	if quality <= 0 {
		quality = 55
	} else if quality < 20 {
		quality = 20
	} else if quality > 90 {
		quality = 90
	}
	return maxWidth, quality
}

func (s *Server) handleCaptureWallSnapshots(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs []uint `json:"deviceIds"`
		GroupID   uint   `json:"groupId"`
		MaxWidth  int    `json:"maxWidth"`
		Quality   int    `json:"quality"`
	}
	_ = c.ShouldBindJSON(&req)
	maxWidth, quality := normalizeSnapshotParams(req.MaxWidth, req.Quality)

	q := auth.ApplyDeviceScope(s.db.Model(&model.Device{}).Where("status >= 0"), ua.Scope, "group_id")
	if len(req.DeviceIDs) > 0 {
		q = q.Where("id IN ?", req.DeviceIDs)
	} else if req.GroupID > 0 {
		q = q.Where("group_id = ?", req.GroupID)
	}

	var devices []model.Device
	q.Find(&devices)

	dispatched := 0
	skippedOffline := 0
	throttled := 0

	for _, dev := range devices {
		if !s.hub.IsOnline(dev.DeviceUUID) {
			skippedOffline++
			continue
		}
		if s.snapshots != nil && !s.snapshots.AllowCapture(dev.ID, 5*time.Second) {
			throttled++
			continue
		}
		cmdID := "snap-" + auth.RandomHex(6)
		err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgCommand, cmdID, map[string]any{
			"commandId":   cmdID,
			"commandType": "capture_snapshot",
			"payload": map[string]any{
				"maxWidth": maxWidth,
				"quality":  quality,
			},
		})
		if err == nil {
			dispatched++
		} else {
			skippedOffline++
		}
	}

	OK(c, gin.H{
		"requested":      len(devices),
		"dispatched":     dispatched,
		"skippedOffline": skippedOffline,
		"throttled":      throttled,
	})
}

func (s *Server) handleCaptureDeviceSnapshot(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	if !s.hub.IsOnline(dev.DeviceUUID) {
		BadRequest(c, "设备当前不在线，无法抓拍实时画面")
		return
	}

	var req struct {
		MaxWidth int `json:"maxWidth"`
		Quality  int `json:"quality"`
	}
	_ = c.ShouldBindJSON(&req)
	maxWidth, quality := normalizeSnapshotParams(req.MaxWidth, req.Quality)

	if s.snapshots != nil && !s.snapshots.AllowCapture(dev.ID, 2*time.Second) {
		OK(c, gin.H{
			"deviceId":   dev.ID,
			"dispatched": false,
			"throttled":  true,
		})
		return
	}

	cmdID := "snap-" + auth.RandomHex(6)
	if err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgCommand, cmdID, map[string]any{
		"commandId":   cmdID,
		"commandType": "capture_snapshot",
		"payload": map[string]any{
			"maxWidth": maxWidth,
			"quality":  quality,
		},
	}); err != nil {
		BadRequest(c, "下发抓拍指令失败: "+err.Error())
		return
	}

	OK(c, gin.H{
		"deviceId":   dev.ID,
		"commandId":  cmdID,
		"dispatched": true,
	})
}
