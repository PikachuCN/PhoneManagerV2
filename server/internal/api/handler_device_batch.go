package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"gorm.io/gorm"
)

const (
	maxDeviceSelectIDs    = 5000
	csvBytesPerMB         = 1024.0 * 1024.0
	maxClipboardTextBytes = 65536 // 64 KiB
)

type clipboardPushPayload struct {
	Text      string `json:"text"`
	Sensitive bool   `json:"sensitive"`
	AutoPaste bool   `json:"autoPaste"`
}

type deviceSortSpec struct {
	Field     string
	DBColumn  string
	InMemory  bool
	Ascending bool
}

func parseDeviceSort(c *gin.Context) deviceSortSpec {
	rawField := strings.TrimSpace(c.Query("sortField"))
	rawOrder := strings.ToLower(strings.TrimSpace(c.Query("sortOrder")))
	asc := rawOrder == "ascend" || rawOrder == "asc"

	switch rawField {
	case "id":
		return deviceSortSpec{Field: "id", DBColumn: "id", Ascending: asc}
	case "name":
		return deviceSortSpec{Field: "name", DBColumn: "name", Ascending: asc}
	case "assetCode", "asset_code":
		return deviceSortSpec{Field: "assetCode", DBColumn: "asset_code", Ascending: asc}
	case "batteryLevel", "battery_level":
		return deviceSortSpec{Field: "batteryLevel", DBColumn: "battery_level", Ascending: asc}
	case "memoryUsedMb", "memory_used_mb":
		return deviceSortSpec{Field: "memoryUsedMb", DBColumn: "memory_used_mb", Ascending: asc}
	case "agentVersionCode", "agent_version_code":
		return deviceSortSpec{Field: "agentVersionCode", DBColumn: "agent_version_code", Ascending: asc}
	case "lastHeartbeatAt", "last_heartbeat_at":
		return deviceSortSpec{Field: "lastHeartbeatAt", DBColumn: "last_heartbeat_at", Ascending: asc}
	case "createdAt", "created_at":
		return deviceSortSpec{Field: "createdAt", DBColumn: "created_at", Ascending: asc}
	case "todayTraffic", "today_traffic":
		return deviceSortSpec{Field: "todayTraffic", InMemory: true, Ascending: asc}
	case "monthTraffic", "month_traffic":
		return deviceSortSpec{Field: "monthTraffic", InMemory: true, Ascending: asc}
	default:
		return deviceSortSpec{Field: "id", DBColumn: "id", Ascending: false}
	}
}

func (sp deviceSortSpec) sqlOrderClause() string {
	dir := "DESC"
	if sp.Ascending {
		dir = "ASC"
	}
	if sp.DBColumn == "" || sp.DBColumn == "id" {
		return "id " + dir
	}
	return sp.DBColumn + " " + dir + ", id DESC"
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseCommaUintIDs(raw string) []uint {
	parts := strings.Split(raw, ",")
	seen := make(map[uint]struct{}, len(parts))
	out := make([]uint, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		v, err := strconv.ParseUint(trimmed, 10, 64)
		if err != nil || v == 0 {
			continue
		}
		id := uint(v)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func dedupeUintIDs(ids []uint) []uint {
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *Server) onlineDeviceIDs() []uint {
	if s.hub == nil {
		return nil
	}
	return s.hub.OnlineDeviceIDs()
}

func (s *Server) isDeviceOnline(dev *model.Device) bool {
	if s.hub == nil || dev == nil {
		return false
	}
	return s.hub.IsDeviceIDOnline(dev.ID) || s.hub.IsOnline(dev.DeviceUUID)
}

func (s *Server) disconnectDeviceTunnel(dev *model.Device) {
	if s.hub == nil || dev == nil {
		return
	}
	if sess, ok := s.hub.GetByDeviceID(dev.ID); ok {
		_ = sess.Close()
	}
	if dev.DeviceUUID != "" {
		if sess, ok := s.hub.GetByUUID(dev.DeviceUUID); ok {
			_ = sess.Close()
		}
	}
}

func (s *Server) applyKeywordFuzzy(q *gorm.DB, kw string, portMatch int) *gorm.DB {
	like := "%" + strings.ToLower(kw) + "%"
	cols := []string{
		"name",
		"device_uuid",
		"asset_code",
		"mcms_asset_code",
		"owner_name",
		"mcms_custodian_name",
		"wechat_account",
		"custom_fields",
		"brand",
		"model",
		"market_name",
		"os_name",
		"os_version",
		"imei",
		"imei2",
		"serial_number",
		"phone_number",
		"public_ip",
		"public_ip_location",
		"carrier",
		"tags",
		"remark",
	}
	conds := make([]string, 0, len(cols)+1)
	args := make([]any, 0, len(cols)+1)
	for _, col := range cols {
		conds = append(conds, "LOWER("+col+") LIKE ?")
		args = append(args, like)
	}
	if portMatch > 0 {
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("port = ?", portMatch)
		conds = append(conds, "id IN (?)")
		args = append(args, sub)
	}
	return q.Where("("+strings.Join(conds, " OR ")+")", args...)
}

func applyCarrierFilter(q *gorm.DB, rawCarrier string) *gorm.DB {
	key := strings.ToLower(strings.TrimSpace(rawCarrier))
	if key == "" {
		return q
	}
	var tokens []string
	switch key {
	case "cmcc":
		tokens = []string{"移动", "cmcc", "china mobile", "cmnet", "cmin2", "cmi"}
	case "cucc":
		tokens = []string{"联通", "cucc", "china unicom", "unicom", "china169", "9929", "cuii"}
	case "ctcc":
		tokens = []string{"电信", "ctcc", "china telecom", "telecom", "chinanet", "ctgnet", "cn2"}
	case "cbn":
		tokens = []string{"广电", "cbn", "broadnet"}
	default:
		tokens = []string{key}
	}
	conds := make([]string, 0, len(tokens)*2)
	args := make([]any, 0, len(tokens)*2)
	for _, tok := range tokens {
		like := "%" + tok + "%"
		conds = append(conds, "LOWER(carrier) LIKE ?", "LOWER(public_ip_isp) LIKE ?")
		args = append(args, like, like)
	}
	return q.Where("("+strings.Join(conds, " OR ")+")", args...)
}

func applyOsFamilyFilter(q *gorm.DB, rawOsFamily string) *gorm.DB {
	osFam := strings.ToLower(strings.TrimSpace(rawOsFamily))
	if osFam == "" {
		return q
	}
	compact := strings.ReplaceAll(osFam, " ", "")
	if compact == "android" {
		return q.Where("(LOWER(os_name) = ? OR os_name = '' OR os_name IS NULL)", "android")
	}
	spacedAliases := map[string][]string{
		"hyperos":    {"hyperos", "hyper os"},
		"harmonyos":  {"harmonyos", "harmony os"},
		"magicos":    {"magicos", "magic os"},
		"coloros":    {"coloros", "color os"},
		"realmeui":   {"realmeui", "realme ui"},
		"oxygenos":   {"oxygenos", "oxygen os"},
		"originos":   {"originos", "origin os"},
		"funtouchos": {"funtouchos", "funtouch os"},
		"oneui":      {"oneui", "one ui"},
		"redmagicos": {"redmagicos", "redmagic os"},
	}
	if variants, ok := spacedAliases[compact]; ok {
		return q.Where("LOWER(os_name) IN ?", variants)
	}
	return q.Where("LOWER(os_name) = ?", osFam)
}

// buildDeviceListQuery constructs a dialect-portable GORM v2 query for devices strictly scoped to ua.Scope.
// It returns (query, quotaStateFilter, emptyShortCircuit).
func (s *Server) buildDeviceListQuery(c *gin.Context, ua *auth.UserAccess) (*gorm.DB, string, bool) {
	q := s.db.Model(&model.Device{})
	if ua != nil {
		q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	}

	// Status filter: default active (status >= 0); supports "disabled" / "-1" / "all"
	statusParam := strings.ToLower(strings.TrimSpace(c.Query("status")))
	switch statusParam {
	case "disabled", "-1":
		q = q.Where("status < 0")
	case "all":
		// no status filter
	default:
		q = q.Where("status >= 0")
	}

	// Explicit single deviceId or comma-separated deviceIds
	if devIDRaw := strings.TrimSpace(c.Query("deviceId")); devIDRaw != "" {
		v, err := strconv.ParseUint(devIDRaw, 10, 64)
		if err != nil || v == 0 {
			return q.Where("1 = 0"), "", true
		}
		q = q.Where("id = ?", uint(v))
	}
	if devIDsRaw := strings.TrimSpace(c.Query("deviceIds")); devIDsRaw != "" {
		ids := parseCommaUintIDs(devIDsRaw)
		if len(ids) == 0 {
			return q.Where("1 = 0"), "", true
		}
		q = q.Where("id IN ?", ids)
	}

	// Group filter: supports "0" / "ungrouped" for ungrouped devices
	if grpRaw := strings.ToLower(strings.TrimSpace(c.Query("groupId"))); grpRaw != "" && grpRaw != "all" {
		if grpRaw == "0" || grpRaw == "ungrouped" {
			q = q.Where("group_id = ?", 0)
		} else {
			gid, err := strconv.ParseUint(grpRaw, 10, 64)
			if err != nil || gid == 0 {
				return q.Where("1 = 0"), "", true
			}
			q = q.Where("group_id = ?", uint(gid))
		}
	}

	// Online filter uses live Tunnel Hub active device IDs
	onlineParam := strings.ToLower(strings.TrimSpace(c.Query("online")))
	if onlineParam == "true" || onlineParam == "1" {
		onlineIDs := s.onlineDeviceIDs()
		if len(onlineIDs) == 0 {
			return q.Where("1 = 0"), "", true
		}
		q = q.Where("id IN ?", onlineIDs)
	} else if onlineParam == "false" || onlineParam == "0" {
		onlineIDs := s.onlineDeviceIDs()
		if len(onlineIDs) > 0 {
			q = q.Where("id NOT IN ?", onlineIDs)
		}
	}

	// Enterprise Mode
	if entStr := strings.ToLower(strings.TrimSpace(c.Query("enterpriseMode"))); entStr == "true" || entStr == "1" {
		q = q.Where("is_enterprise_mode = ?", true)
	} else if entStr == "false" || entStr == "0" {
		q = q.Where("is_enterprise_mode = ?", false)
	}

	// MCMS Asset Status
	if mcmsStatus := strings.TrimSpace(c.Query("mcmsStatus")); mcmsStatus != "" {
		if mcmsStatus == "unbound" {
			q = q.Where("(mcms_phone_id = 0 OR mcms_phone_id IS NULL)")
		} else {
			q = q.Where("mcms_asset_status = ?", mcmsStatus)
		}
	}

	// Cellular Ready
	if cellStr := strings.ToLower(strings.TrimSpace(c.Query("cellularReady"))); cellStr == "true" || cellStr == "1" {
		q = q.Where("cellular_ready = ?", true)
	} else if cellStr == "false" || cellStr == "0" {
		q = q.Where("cellular_ready = ?", false)
	}

	// Carrier / Public IP ISP
	if carrier := strings.TrimSpace(c.Query("carrier")); carrier != "" {
		q = applyCarrierFilter(q, carrier)
	}

	// Public IP or Location
	if pubIP := strings.TrimSpace(c.Query("publicIp")); pubIP != "" {
		like := "%" + strings.ToLower(pubIP) + "%"
		q = q.Where("(LOWER(public_ip) LIKE ? OR LOWER(public_ip_location) LIKE ?)", like, like)
	}

	// Dedicated Proxy Port State
	switch strings.ToLower(strings.TrimSpace(c.Query("proxyState"))) {
	case "enabled":
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("enabled = ?", true)
		q = q.Where("id IN (?)", sub)
	case "assigned":
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("port > ?", 0)
		q = q.Where("id IN (?)", sub)
	case "disabled":
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("enabled = ?", false)
		q = q.Where("id IN (?)", sub)
	case "unassigned":
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("device_id IS NOT NULL")
		q = q.Where("id NOT IN (?)", sub)
	}

	// Exact Dedicated Proxy Port
	if portRaw := strings.TrimSpace(c.Query("proxyPort")); portRaw != "" {
		clean := strings.TrimPrefix(portRaw, ":")
		p, err := strconv.Atoi(clean)
		if err != nil || p <= 0 || p > 65535 {
			return q.Where("1 = 0"), "", true
		}
		sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("port = ?", p)
		q = q.Where("id IN (?)", sub)
	}

	// Remote Control Channel
	switch strings.ToLower(strings.TrimSpace(c.Query("remoteChannel"))) {
	case "accessibility":
		q = q.Where("accessibility_enabled = ?", true)
	case "adb":
		q = q.Where("adbd_listening = ?", true)
	case "ime":
		q = q.Where("(ime_enabled = ? OR ime_auto_switch = ?)", true, true)
	case "any":
		q = q.Where("(accessibility_enabled = ? OR adbd_listening = ?)", true, true)
	case "none":
		q = q.Where("(accessibility_enabled = ? AND adbd_listening = ?)", false, false)
	}

	// OS / ROM Family
	if osFamily := strings.TrimSpace(c.Query("osFamily")); osFamily != "" {
		q = applyOsFamilyFilter(q, osFamily)
	}

	// Battery / Charging State
	switch strings.ToLower(strings.TrimSpace(c.Query("batteryState"))) {
	case "low":
		q = q.Where("battery_level >= ? AND battery_level <= ?", 1, 20)
	case "medium":
		q = q.Where("battery_level >= ? AND battery_level <= ?", 21, 50)
	case "charging":
		q = q.Where("is_charging = ?", true)
	case "not_charging":
		q = q.Where("is_charging = ?", false)
	}

	// OTA Agent Channel
	switch strings.ToLower(strings.TrimSpace(c.Query("agentChannel"))) {
	case "stable":
		q = q.Where("(agent_channel = ? OR agent_channel = '')", "stable")
	case "beta":
		q = q.Where("agent_channel = ?", "beta")
	case "manual":
		q = q.Where("agent_channel = ?", "manual")
	}

	// Agent Version ("outdated" compares against active stable Agent release VersionCode)
	if verRaw := strings.TrimSpace(c.Query("agentVersion")); verRaw != "" {
		if strings.EqualFold(verRaw, "outdated") {
			var rel model.ApkRelease
			err := s.db.Model(&model.ApkRelease{}).
				Where("is_agent_package = ? AND is_active = ? AND channel = ?", true, true, "stable").
				Order("version_code DESC").
				First(&rel).Error
			if err != nil || rel.VersionCode <= 0 {
				return q.Where("1 = 0"), "", true
			}
			q = q.Where("agent_version_code < ?", rel.VersionCode)
		} else {
			like := "%" + strings.ToLower(verRaw) + "%"
			if code, err := strconv.Atoi(verRaw); err == nil && code > 0 {
				q = q.Where("(LOWER(agent_version_name) LIKE ? OR agent_version_code = ?)", like, code)
			} else {
				q = q.Where("LOWER(agent_version_name) LIKE ?", like)
			}
		}
	}

	// Brand / Manufacturer
	if brand := strings.TrimSpace(c.Query("brand")); brand != "" {
		like := "%" + strings.ToLower(brand) + "%"
		q = q.Where("(LOWER(brand) LIKE ? OR LOWER(manufacturer) LIKE ?)", like, like)
	}

	// Tag substring match
	if tag := strings.TrimSpace(c.Query("tag")); tag != "" {
		like := "%" + strings.ToLower(tag) + "%"
		q = q.Where("LOWER(tags) LIKE ?", like)
	}

	// Security / Compliance Risk
	switch strings.ToLower(strings.TrimSpace(c.Query("securityRisk"))) {
	case "any":
		q = q.Where("(root_likely = ? OR vpn_active = ? OR LOWER(public_ip_risk_level) = ?)", true, true, "high")
	case "root":
		q = q.Where("root_likely = ?", true)
	case "vpn":
		q = q.Where("vpn_active = ?", true)
	case "high_ip":
		q = q.Where("LOWER(public_ip_risk_level) = ?", "high")
	}

	// Universal Keyword Search (#id, :port, pure-digit port + 20-column fuzzy match)
	if kw := strings.TrimSpace(c.Query("keyword")); kw != "" {
		if strings.HasPrefix(kw, "#") {
			if idVal, err := strconv.ParseUint(strings.TrimSpace(kw[1:]), 10, 64); err == nil && idVal > 0 {
				q = q.Where("id = ?", uint(idVal))
			} else {
				q = s.applyKeywordFuzzy(q, kw, 0)
			}
		} else if strings.HasPrefix(kw, ":") {
			if portVal, err := strconv.Atoi(strings.TrimSpace(kw[1:])); err == nil && portVal > 0 && portVal <= 65535 {
				sub := s.db.Model(&model.DeviceProxyPort{}).Select("device_id").Where("port = ?", portVal)
				q = q.Where("id IN (?)", sub)
			} else {
				q = s.applyKeywordFuzzy(q, kw, 0)
			}
		} else {
			portMatch := 0
			if isAllASCIIDigits(kw) {
				if portVal, err := strconv.Atoi(kw); err == nil && portVal > 0 && portVal <= 65535 {
					portMatch = portVal
				}
			}
			q = s.applyKeywordFuzzy(q, kw, portMatch)
		}
	}

	// Quota State (computed in memory via TrafficQuotaGuard)
	quotaState := strings.ToLower(strings.TrimSpace(c.Query("quotaState")))
	switch quotaState {
	case "exceeded", "bypassed", "normal":
		// valid
	default:
		quotaState = ""
	}

	return q, quotaState, false
}

func deviceTodayTrafficBytes(snap worker.TrafficQuotaSnapshot) int64 {
	if snap.TodayAgentBytes > 0 {
		return snap.TodayAgentBytes
	}
	if snap.TodayCellularBytes >= snap.TodayProxyBytes {
		return snap.TodayCellularBytes
	}
	return snap.TodayProxyBytes
}

func deviceMonthTrafficBytes(snap worker.TrafficQuotaSnapshot) int64 {
	if snap.MonthAgentBytes > 0 {
		return snap.MonthAgentBytes
	}
	if snap.MonthCellularBytes >= snap.MonthProxyBytes {
		return snap.MonthCellularBytes
	}
	return snap.MonthProxyBytes
}

func matchesQuotaState(snap worker.TrafficQuotaSnapshot, quotaState string) bool {
	switch quotaState {
	case "exceeded":
		return snap.QuotaExceeded
	case "bypassed":
		return snap.BypassActive
	case "normal":
		return !snap.QuotaExceeded && !snap.BypassActive
	default:
		return true
	}
}

func (s *Server) filterAndSortDevicesInMemory(candidates []model.Device, quotaState string, sortSpec deviceSortSpec) []model.Device {
	if len(candidates) == 0 {
		return []model.Device{}
	}

	var quotaMap map[uint]worker.TrafficQuotaSnapshot
	if s.quotaGuard != nil {
		quotaMap = s.quotaGuard.EvaluateDevicesBatch(candidates)
	} else {
		quotaMap = make(map[uint]worker.TrafficQuotaSnapshot, len(candidates))
	}

	filtered := candidates
	if quotaState != "" {
		filtered = make([]model.Device, 0, len(candidates))
		for _, d := range candidates {
			if matchesQuotaState(quotaMap[d.ID], quotaState) {
				filtered = append(filtered, d)
			}
		}
	}

	if sortSpec.InMemory {
		sort.SliceStable(filtered, func(i, j int) bool {
			si := quotaMap[filtered[i].ID]
			sj := quotaMap[filtered[j].ID]
			var vi, vj int64
			if sortSpec.Field == "monthTraffic" {
				vi = deviceMonthTrafficBytes(si)
				vj = deviceMonthTrafficBytes(sj)
			} else {
				vi = deviceTodayTrafficBytes(si)
				vj = deviceTodayTrafficBytes(sj)
			}
			if vi != vj {
				if sortSpec.Ascending {
					return vi < vj
				}
				return vi > vj
			}
			return filtered[i].ID > filtered[j].ID
		})
	}

	return filtered
}

// queryDevicesPaginated runs the unified multi-filter & sort pipeline for GET /api/v1/devices.
func (s *Server) queryDevicesPaginated(c *gin.Context, ua *auth.UserAccess, page, pageSize, offset int) ([]model.Device, int64, error) {
	q, quotaState, empty := s.buildDeviceListQuery(c, ua)
	if empty {
		return []model.Device{}, 0, nil
	}
	sortSpec := parseDeviceSort(c)

	if quotaState == "" && !sortSpec.InMemory {
		var total int64
		if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			return nil, 0, err
		}
		var list []model.Device
		if err := q.Session(&gorm.Session{}).Order(sortSpec.sqlOrderClause()).Limit(pageSize).Offset(offset).Find(&list).Error; err != nil {
			return nil, 0, err
		}
		if list == nil {
			list = []model.Device{}
		}
		s.enrichDevices(list)
		return list, total, nil
	}

	// Quota-filtered or traffic-sorted: fetch candidates in deterministic DB order,
	// evaluate quotas in one batch query, filter/sort in Go memory, then slice page.
	orderClause := "id DESC"
	if !sortSpec.InMemory {
		orderClause = sortSpec.sqlOrderClause()
	}
	var candidates []model.Device
	if err := q.Order(orderClause).Find(&candidates).Error; err != nil {
		return nil, 0, err
	}
	filtered := s.filterAndSortDevicesInMemory(candidates, quotaState, sortSpec)
	total := int64(len(filtered))

	if offset >= len(filtered) {
		return []model.Device{}, total, nil
	}
	end := offset + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	pageList := make([]model.Device, end-offset)
	copy(pageList, filtered[offset:end])
	s.enrichDevices(pageList)
	return pageList, total, nil
}

// ======================== Summary, Filtered IDs & CSV Export ========================

// handleDeviceListSummary returns live status pill counts scoped to the caller's DataScope.
func (s *Server) handleDeviceListSummary(c *gin.Context) {
	ua := getUserAccess(c)

	var disabledCount int64
	disabledQ := auth.ApplyDeviceScope(s.db.Model(&model.Device{}).Where("status < 0"), ua.Scope, "group_id")
	if err := disabledQ.Count(&disabledCount).Error; err != nil {
		ServerError(c, "统计已停用设备失败: "+err.Error())
		return
	}

	var activeDevices []model.Device
	activeQ := auth.ApplyDeviceScope(s.db.Model(&model.Device{}).Where("status >= 0"), ua.Scope, "group_id")
	if err := activeQ.Find(&activeDevices).Error; err != nil {
		ServerError(c, "统计在役设备失败: "+err.Error())
		return
	}

	var quotaMap map[uint]worker.TrafficQuotaSnapshot
	if s.quotaGuard != nil && len(activeDevices) > 0 {
		quotaMap = s.quotaGuard.EvaluateDevicesBatch(activeDevices)
	}

	var online, offline, cellularReady, quotaExceeded, lowBattery, remoteReady, ungrouped int
	for i := range activeDevices {
		d := &activeDevices[i]
		if s.isDeviceOnline(d) {
			online++
		} else {
			offline++
		}
		if d.CellularReady {
			cellularReady++
		}
		if quotaMap != nil && quotaMap[d.ID].QuotaExceeded {
			quotaExceeded++
		}
		if d.BatteryLevel >= 1 && d.BatteryLevel <= 20 {
			lowBattery++
		}
		if d.AccessibilityEnabled || d.AdbdListening {
			remoteReady++
		}
		if d.GroupID == 0 {
			ungrouped++
		}
	}

	OK(c, gin.H{
		"totalActive":   len(activeDevices),
		"online":        online,
		"offline":       offline,
		"cellularReady": cellularReady,
		"quotaExceeded": quotaExceeded,
		"lowBattery":    lowBattery,
		"remoteReady":   remoteReady,
		"ungrouped":     ungrouped,
		"disabled":      disabledCount,
	})
}

// handleDeviceListIDs returns all device IDs matching the active list filters (capped at 5000).
func (s *Server) handleDeviceListIDs(c *gin.Context) {
	ua := getUserAccess(c)
	q, quotaState, empty := s.buildDeviceListQuery(c, ua)
	if empty {
		OK(c, gin.H{"ids": []uint{}, "total": 0, "truncated": false})
		return
	}
	sortSpec := parseDeviceSort(c)

	if quotaState == "" && !sortSpec.InMemory {
		var total int64
		if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			ServerError(c, "统计设备数量失败: "+err.Error())
			return
		}
		var rows []struct {
			ID uint
		}
		if err := q.Session(&gorm.Session{}).Select("id").Order(sortSpec.sqlOrderClause()).Limit(maxDeviceSelectIDs).Find(&rows).Error; err != nil {
			ServerError(c, "查询设备 ID 列表失败: "+err.Error())
			return
		}
		ids := make([]uint, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		OK(c, gin.H{
			"ids":       ids,
			"total":     total,
			"truncated": total > int64(len(ids)),
		})
		return
	}

	orderClause := "id DESC"
	if !sortSpec.InMemory {
		orderClause = sortSpec.sqlOrderClause()
	}
	var candidates []model.Device
	if err := q.Order(orderClause).Find(&candidates).Error; err != nil {
		ServerError(c, "查询设备 ID 列表失败: "+err.Error())
		return
	}
	filtered := s.filterAndSortDevicesInMemory(candidates, quotaState, sortSpec)
	total := len(filtered)
	truncated := false
	if len(filtered) > maxDeviceSelectIDs {
		filtered = filtered[:maxDeviceSelectIDs]
		truncated = true
	}
	ids := make([]uint, 0, len(filtered))
	for _, d := range filtered {
		ids = append(ids, d.ID)
	}
	OK(c, gin.H{
		"ids":       ids,
		"total":     total,
		"truncated": truncated,
	})
}

func sanitizeCSVCell(val string) string {
	if val == "" {
		return ""
	}
	trimmed := strings.TrimLeft(val, " ")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + val
		}
	}
	return val
}

func sanitizeCSVRow(cols []string) []string {
	out := make([]string, len(cols))
	for i, col := range cols {
		out[i] = sanitizeCSVCell(col)
	}
	return out
}

// handleExportDevicesCSV exports matching devices (or explicit deviceIds) as a UTF-8 BOM CSV ledger.
func (s *Server) handleExportDevicesCSV(c *gin.Context) {
	ua := getUserAccess(c)
	q, quotaState, empty := s.buildDeviceListQuery(c, ua)
	sortSpec := parseDeviceSort(c)

	var devices []model.Device
	if !empty {
		orderClause := "id DESC"
		if !sortSpec.InMemory {
			orderClause = sortSpec.sqlOrderClause()
		}
		if err := q.Order(orderClause).Find(&devices).Error; err != nil {
			ServerError(c, "导出设备列表失败: "+err.Error())
			return
		}
		if quotaState != "" || sortSpec.InMemory {
			devices = s.filterAndSortDevicesInMemory(devices, quotaState, sortSpec)
		}
		s.enrichDevices(devices)
	}

	var buf bytes.Buffer
	// Write UTF-8 BOM so Microsoft Excel opens Chinese headers without mojibake.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(&buf)
	headers := []string{
		"ID",
		"设备名称",
		"在役状态",
		"在线状态",
		"手机编号",
		"MCMS资产号",
		"MCMS状态",
		"所属分组",
		"归属人",
		"微信号",
		"手机号",
		"品牌机型",
		"操作系统",
		"Android版本",
		"4G就绪",
		"运营商",
		"公网IP",
		"公网IP归属地",
		"专属代理端口",
		"代理端口状态",
		"今日流量(MB)",
		"本月流量(MB)",
		"日限额(MB)",
		"月限额(MB)",
		"流量熔断状态",
		"电量(%)",
		"充电状态",
		"电池温度(°C)",
		"远控通道",
		"企业模式(DO)",
		"Agent版本",
		"OTA通道",
		"IMEI",
		"IMEI2",
		"序列号(SN)",
		"设备UUID",
		"标签",
		"备注",
		"最近心跳时间",
	}
	_ = w.Write(headers)

	now := time.Now()
	todayKey := now.Format("2006-01-02")
	monthKey := now.Format("2006-01")

	for i := range devices {
		d := &devices[i]

		statusText := "在役"
		if d.Status < 0 {
			statusText = "已停用"
		}
		onlineText := "离线"
		if d.IsOnline {
			onlineText = "在线"
		}
		groupName := d.GroupName
		if groupName == "" {
			groupName = "未分组"
		}
		owner := strings.TrimSpace(d.OwnerName)
		if owner == "" {
			owner = strings.TrimSpace(d.McmsCustodianName)
		}
		modelLabel := strings.TrimSpace(d.MarketName)
		if modelLabel == "" {
			modelLabel = strings.TrimSpace(strings.TrimSpace(d.Brand) + " " + strings.TrimSpace(d.Model))
		} else if d.Model != "" && !strings.Contains(modelLabel, d.Model) {
			modelLabel = fmt.Sprintf("%s (%s)", modelLabel, d.Model)
		}
		cellText := "否"
		if d.CellularReady {
			cellText = "是"
		}
		carrier := strings.TrimSpace(d.Carrier)
		if carrier == "" {
			carrier = strings.TrimSpace(d.PublicIPIsp)
		}
		portStr := ""
		portState := "未分配"
		if d.ProxyPort > 0 {
			portStr = strconv.Itoa(d.ProxyPort)
			if d.ProxyPortEnabled {
				portState = "已启用"
			} else {
				portState = "已停用"
			}
		}

		todayBytes := d.TodayAgentBytes
		if todayBytes <= 0 {
			if d.TodayCellularBytes >= d.TodayProxyBytes {
				todayBytes = d.TodayCellularBytes
			} else {
				todayBytes = d.TodayProxyBytes
			}
		}
		monthBytes := d.MonthAgentBytes
		if monthBytes <= 0 {
			if d.MonthCellularBytes >= d.MonthProxyBytes {
				monthBytes = d.MonthCellularBytes
			} else {
				monthBytes = d.MonthProxyBytes
			}
		}

		dailyQuotaStr := "不限"
		if d.EffectiveDailyQuotaMB > 0 {
			dailyQuotaStr = strconv.FormatInt(d.EffectiveDailyQuotaMB, 10)
		}
		monthlyQuotaStr := "不限"
		if d.EffectiveMonthlyQuotaMB > 0 {
			monthlyQuotaStr = strconv.FormatInt(d.EffectiveMonthlyQuotaMB, 10)
		}
		quotaStateText := "正常"
		bp := strings.TrimSpace(d.QuotaBypassPeriod)
		if d.QuotaExceeded {
			quotaStateText = "超额熔断"
		} else if bp != "" && (bp == todayKey || bp == monthKey) {
			quotaStateText = "临时解封(" + bp + ")"
		}

		chargingText := "未充电"
		if d.IsCharging {
			chargingText = "充电中"
		}
		tempStr := ""
		if d.BatteryTemp > 0 {
			tempStr = fmt.Sprintf("%.1f", d.BatteryTemp)
		}
		remoteParts := make([]string, 0, 3)
		if d.AccessibilityEnabled {
			remoteParts = append(remoteParts, "无障碍")
		}
		if d.AdbdListening {
			remoteParts = append(remoteParts, "ADB")
		}
		if d.ImeEnabled || d.ImeActive || d.ImeAutoSwitch {
			remoteParts = append(remoteParts, "输入法")
		}
		remoteText := "未就绪"
		if len(remoteParts) > 0 {
			remoteText = strings.Join(remoteParts, "+")
		}
		osLabel := strings.TrimSpace(d.OsName)
		if osLabel != "" {
			if v := strings.TrimSpace(d.OsVersion); v != "" {
				osLabel = osLabel + " " + v
			}
		} else if v := strings.TrimSpace(d.AndroidVersion); v != "" {
			osLabel = "Android " + v
		}
		entText := "否"
		if d.IsEnterpriseMode {
			entText = "是"
		}
		agentVer := strings.TrimSpace(d.AgentVersionName)
		if d.AgentVersionCode > 0 {
			if agentVer != "" {
				agentVer = fmt.Sprintf("%s (%d)", agentVer, d.AgentVersionCode)
			} else {
				agentVer = strconv.Itoa(d.AgentVersionCode)
			}
		}
		hbStr := ""
		if d.LastHeartbeatAt != nil && !d.LastHeartbeatAt.IsZero() {
			hbStr = d.LastHeartbeatAt.Local().Format("2006-01-02 15:04:05")
		}

		row := sanitizeCSVRow([]string{
			strconv.FormatUint(uint64(d.ID), 10),
			d.Name,
			statusText,
			onlineText,
			d.AssetCode,
			d.McmsAssetCode,
			d.McmsAssetStatus,
			groupName,
			owner,
			d.WechatAccount,
			d.PhoneNumber,
			modelLabel,
			osLabel,
			d.AndroidVersion,
			cellText,
			carrier,
			d.PublicIP,
			d.PublicIPLocation,
			portStr,
			portState,
			fmt.Sprintf("%.2f", float64(todayBytes)/csvBytesPerMB),
			fmt.Sprintf("%.2f", float64(monthBytes)/csvBytesPerMB),
			dailyQuotaStr,
			monthlyQuotaStr,
			quotaStateText,
			strconv.Itoa(d.BatteryLevel),
			chargingText,
			tempStr,
			remoteText,
			entText,
			agentVer,
			d.AgentChannel,
			d.IMEI,
			d.IMEI2,
			d.SerialNumber,
			d.DeviceUUID,
			d.Tags,
			d.Remark,
			hbStr,
		})
		_ = w.Write(row)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		ServerError(c, "生成 CSV 文件失败: "+err.Error())
		return
	}

	filename := fmt.Sprintf("phonemanager-devices-%s.csv", time.Now().Format("20060102-150405"))
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

// ======================== Batch Mutations ========================

func parseTagTokens(raw string) []string {
	normalized := strings.ReplaceAll(raw, "，", ",")
	parts := strings.Split(normalized, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func mergeDeviceTags(existingRaw, mode, inputRaw string) string {
	inputTokens := parseTagTokens(inputRaw)
	switch mode {
	case "append":
		existing := parseTagTokens(existingRaw)
		seen := make(map[string]struct{}, len(existing)+len(inputTokens))
		for _, t := range existing {
			seen[t] = struct{}{}
		}
		for _, t := range inputTokens {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				existing = append(existing, t)
			}
		}
		return strings.Join(existing, ",")
	case "remove":
		removeSet := make(map[string]struct{}, len(inputTokens))
		for _, t := range inputTokens {
			removeSet[t] = struct{}{}
		}
		existing := parseTagTokens(existingRaw)
		kept := make([]string, 0, len(existing))
		for _, t := range existing {
			if _, drop := removeSet[t]; !drop {
				kept = append(kept, t)
			}
		}
		return strings.Join(kept, ",")
	default: // replace
		return strings.Join(inputTokens, ",")
	}
}

// handleBatchUpdateDevices updates only explicitly provided non-nil fields across scoped devices,
// invalidates TrafficQuotaGuard, and pushes immediate heartbeat sync commands to online devices.
func (s *Server) handleBatchUpdateDevices(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs           []uint  `json:"deviceIds"`
		GroupID             *uint   `json:"groupId"`
		OwnerName           *string `json:"ownerName"`
		AgentChannel        *string `json:"agentChannel"`
		DailyQuotaMB        *int64  `json:"dailyQuotaMb"`
		MonthlyQuotaMB      *int64  `json:"monthlyQuotaMb"`
		QuotaBypassMode     *string `json:"quotaBypassMode"`
		HeartbeatIntervalMs *int64  `json:"heartbeatIntervalMs"`
		AdbdPort            *int    `json:"adbdPort"`
		Remark              *string `json:"remark"`
		TagsMode            *string `json:"tagsMode"`
		Tags                *string `json:"tags"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量修改参数格式错误")
		return
	}

	targetIDs := dedupeUintIDs(req.DeviceIDs)
	if len(targetIDs) == 0 {
		BadRequest(c, "请选择至少一台设备")
		return
	}

	commonUpdates := map[string]any{}
	if req.GroupID != nil {
		if !ua.Scope.CanAccessGroup(*req.GroupID) {
			Forbidden(c, "无权将设备移动到目标分组")
			return
		}
		commonUpdates["group_id"] = *req.GroupID
	}
	if req.OwnerName != nil {
		commonUpdates["owner_name"] = strings.TrimSpace(*req.OwnerName)
	}
	if req.AgentChannel != nil {
		ch := strings.ToLower(strings.TrimSpace(*req.AgentChannel))
		if ch != "stable" && ch != "beta" && ch != "manual" {
			BadRequest(c, "agentChannel 仅支持 stable、beta 或 manual")
			return
		}
		commonUpdates["agent_channel"] = ch
	}
	if req.DailyQuotaMB != nil {
		if *req.DailyQuotaMB < 0 {
			BadRequest(c, "日流量上限不能为负数")
			return
		}
		commonUpdates["daily_quota_mb"] = *req.DailyQuotaMB
	}
	if req.MonthlyQuotaMB != nil {
		if *req.MonthlyQuotaMB < 0 {
			BadRequest(c, "月流量上限不能为负数")
			return
		}
		commonUpdates["monthly_quota_mb"] = *req.MonthlyQuotaMB
	}
	if req.QuotaBypassMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.QuotaBypassMode))
		switch mode {
		case "today":
			commonUpdates["quota_bypass_period"] = time.Now().Format("2006-01-02")
		case "month":
			commonUpdates["quota_bypass_period"] = time.Now().Format("2006-01")
		case "clear":
			commonUpdates["quota_bypass_period"] = ""
		default:
			BadRequest(c, "quotaBypassMode 仅支持 today、month 或 clear")
			return
		}
	}
	if req.HeartbeatIntervalMs != nil {
		iv := *req.HeartbeatIntervalMs
		if iv < 0 {
			BadRequest(c, "心跳间隔不能为负数")
			return
		}
		if iv > 0 && iv < 30000 {
			iv = 30000
		}
		if iv > 1800000 {
			iv = 1800000
		}
		commonUpdates["heartbeat_interval_ms"] = iv
	}
	if req.AdbdPort != nil {
		if *req.AdbdPort <= 0 || *req.AdbdPort > 65535 {
			BadRequest(c, "ADB 端口须在 1-65535 之间")
			return
		}
		commonUpdates["adbd_port"] = *req.AdbdPort
	}
	if req.Remark != nil {
		commonUpdates["remark"] = strings.TrimSpace(*req.Remark)
	}

	hasTagUpdate := false
	tagsMode := ""
	tagsInput := ""
	if req.TagsMode != nil || req.Tags != nil {
		hasTagUpdate = true
		if req.TagsMode != nil {
			tagsMode = strings.ToLower(strings.TrimSpace(*req.TagsMode))
		} else {
			tagsMode = "replace"
		}
		if tagsMode != "append" && tagsMode != "remove" && tagsMode != "replace" {
			BadRequest(c, "tagsMode 仅支持 append、remove 或 replace")
			return
		}
		if req.Tags != nil {
			tagsInput = *req.Tags
		}
		if tagsMode == "replace" {
			commonUpdates["tags"] = mergeDeviceTags("", "replace", tagsInput)
		}
	}

	if len(commonUpdates) == 0 && !hasTagUpdate {
		BadRequest(c, "请至少勾选一项要修改的字段")
		return
	}

	var devices []model.Device
	q := s.db.Where("id IN ?", targetIDs)
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	if err := q.Find(&devices).Error; err != nil {
		ServerError(c, "查询目标设备失败: "+err.Error())
		return
	}

	if len(devices) > 0 {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if hasTagUpdate && (tagsMode == "append" || tagsMode == "remove") {
				for i := range devices {
					perUpdates := make(map[string]any, len(commonUpdates)+1)
					for k, v := range commonUpdates {
						perUpdates[k] = v
					}
					perUpdates["tags"] = mergeDeviceTags(devices[i].Tags, tagsMode, tagsInput)
					if err := tx.Model(&model.Device{}).Where("id = ?", devices[i].ID).Updates(perUpdates).Error; err != nil {
						return err
					}
				}
				return nil
			}
			ids := make([]uint, 0, len(devices))
			for _, d := range devices {
				ids = append(ids, d.ID)
			}
			return tx.Model(&model.Device{}).Where("id IN ?", ids).Updates(commonUpdates).Error
		})
		if err != nil {
			ServerError(c, "批量更新设备失败: "+err.Error())
			return
		}
	}

	syncedOnline := 0
	for i := range devices {
		d := &devices[i]
		if s.quotaGuard != nil {
			s.quotaGuard.InvalidateDevice(d.ID)
		}
		if s.isDeviceOnline(d) {
			if _, sentNow := s.dispatchCommandToDevice(d, "heartbeat", map[string]any{
				"reason": "batch_update",
			}, ua.User.Username); sentNow {
				syncedOnline++
			}
		}
	}

	OK(c, gin.H{
		"requested":    len(targetIDs),
		"updated":      len(devices),
		"syncedOnline": syncedOnline,
	})
}

// handleBatchDeviceLifecycle executes disable, reactivate, or permanent_delete (guarded by "DELETE")
// strictly inside the caller's DataScope.
func (s *Server) handleBatchDeviceLifecycle(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs   []uint `json:"deviceIds"`
		Action      string `json:"action"`
		ConfirmText string `json:"confirmText"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量生命周期操作参数错误")
		return
	}

	targetIDs := dedupeUintIDs(req.DeviceIDs)
	if len(targetIDs) == 0 {
		BadRequest(c, "请选择至少一台设备")
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "disable" && action != "reactivate" && action != "permanent_delete" {
		BadRequest(c, "action 仅支持 disable、reactivate 或 permanent_delete")
		return
	}
	if action == "permanent_delete" && strings.TrimSpace(req.ConfirmText) != "DELETE" {
		BadRequest(c, "批量永久删除必须完整输入 DELETE 进行二次确认")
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

		switch action {
		case "disable":
			if s.portMgr != nil {
				s.portMgr.StopPort(dev.ID)
			}
			s.disconnectDeviceTunnel(dev)
			if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
				"status":                 -1,
				"is_permanently_deleted": true,
			}).Error; err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 停用失败: %v", dev.ID, err))
				continue
			}
			succeeded++

		case "reactivate":
			if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
				"status":                 1,
				"is_permanently_deleted": false,
			}).Error; err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 恢复失败: %v", dev.ID, err))
				continue
			}
			if s.portMgr != nil {
				s.portMgr.EnsureDevicePortIfAuto(dev.ID)
			}
			succeeded++

		case "permanent_delete":
			if s.portMgr != nil {
				s.portMgr.StopPort(dev.ID)
			}
			s.disconnectDeviceTunnel(dev)
			if s.quotaGuard != nil {
				s.quotaGuard.InvalidateDevice(dev.ID)
			}
			if err := s.hardDeleteDevice(dev.ID); err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("设备 #%d 永久删除失败: %v", dev.ID, err))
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

// handleBatchEnterprisePolicy merges non-nil policy flags into each enterprise-mode device's
// enterprise_policy JSON and dispatches apply_enterprise_policy commands.
func (s *Server) handleBatchEnterprisePolicy(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs   []uint           `json:"deviceIds"`
		PolicyPatch map[string]*bool `json:"policyPatch"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "企业策略批量参数格式错误")
		return
	}

	targetIDs := dedupeUintIDs(req.DeviceIDs)
	if len(targetIDs) == 0 {
		BadRequest(c, "请选择至少一台设备")
		return
	}

	effectivePatch := make(map[string]bool)
	for k, v := range req.PolicyPatch {
		key := strings.TrimSpace(k)
		if key == "" || v == nil {
			continue
		}
		effectivePatch[key] = *v
	}
	if len(effectivePatch) == 0 {
		BadRequest(c, "请至少配置一项企业管控策略")
		return
	}

	var devices []model.Device
	q := s.db.Where("id IN ? AND status >= 0", targetIDs)
	q = auth.ApplyDeviceScope(q, ua.Scope, "group_id")
	if err := q.Find(&devices).Error; err != nil {
		ServerError(c, "查询目标设备失败: "+err.Error())
		return
	}

	updated := 0
	sentNow := 0
	queued := 0
	skippedStandardMode := 0

	for i := range devices {
		d := &devices[i]
		if !d.IsEnterpriseMode {
			skippedStandardMode++
			continue
		}

		merged := make(map[string]any)
		if raw := strings.TrimSpace(d.EnterprisePolicy); raw != "" {
			_ = json.Unmarshal([]byte(raw), &merged)
		}
		for k, v := range effectivePatch {
			merged[k] = v
		}
		encoded, err := json.Marshal(merged)
		if err != nil {
			continue
		}
		if err := s.db.Model(&model.Device{}).Where("id = ?", d.ID).Update("enterprise_policy", string(encoded)).Error; err != nil {
			continue
		}
		updated++
		if _, sent := s.dispatchCommandToDevice(d, "apply_enterprise_policy", merged, ua.User.Username); sent {
			sentNow++
		} else {
			queued++
		}
	}

	OK(c, gin.H{
		"requested":           len(targetIDs),
		"updated":             updated,
		"sentNow":             sentNow,
		"queued":              queued,
		"skippedStandardMode": skippedStandardMode,
	})
}

// handleBatchDeviceClipboard pushes clipboard text directly in memory via Smux Control RPC
// to authorized online devices without persisting plaintext into device_commands or sys_audit_logs.
func (s *Server) handleBatchDeviceClipboard(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		DeviceIDs []uint `json:"deviceIds"`
		Text      string `json:"text"`
		Sensitive bool   `json:"sensitive"`
		AutoPaste bool   `json:"autoPaste"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "批量剪贴板推送参数格式错误")
		return
	}

	targetIDs := dedupeUintIDs(req.DeviceIDs)
	if len(targetIDs) == 0 {
		BadRequest(c, "请选择至少一台设备")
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

	onlineTargets := make([]*model.Device, 0, len(targetIDs))
	skippedForbidden := 0
	var skippedOffline atomic.Int64

	for _, devID := range targetIDs {
		dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID)
		if !allowed {
			skippedForbidden++
			continue
		}
		if dev.Status < 0 || s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
			skippedOffline.Add(1)
			continue
		}
		onlineTargets = append(onlineTargets, dev)
	}

	payload := clipboardPushPayload{
		Text:      req.Text,
		Sensitive: req.Sensitive,
		AutoPaste: req.AutoPaste,
	}

	var dispatched atomic.Int64
	if len(onlineTargets) > 0 {
		const maxConcurrency = 16
		sem := make(chan struct{}, maxConcurrency)
		var wg sync.WaitGroup
		for _, dev := range onlineTargets {
			wg.Add(1)
			sem <- struct{}{}
			go func(d *model.Device) {
				defer wg.Done()
				defer func() { <-sem }()
				if err := s.hub.SendRPC(d.DeviceUUID, tunnel.MsgClipboardPush, "", payload); err == nil {
					dispatched.Add(1)
				} else {
					skippedOffline.Add(1)
				}
			}(dev)
		}
		wg.Wait()
	}

	dispatchedCount := int(dispatched.Load())
	offlineCount := int(skippedOffline.Load())

	_ = s.db.Create(&model.SysAuditLog{
		UserID:     ua.User.ID,
		Username:   ua.User.Username,
		Action:     "device_batch_clipboard_push",
		Resource:   "device",
		Method:     http.MethodPost,
		Path:       c.Request.URL.Path,
		StatusCode: http.StatusOK,
		ClientIP:   c.ClientIP(),
		Detail: fmt.Sprintf(
			"requested=%d dispatched=%d skippedOffline=%d skippedForbidden=%d length=%d sensitive=%v autoPaste=%v",
			len(targetIDs), dispatchedCount, offlineCount, skippedForbidden,
			utf8.RuneCountInString(req.Text), req.Sensitive, req.AutoPaste,
		),
		CreatedAt: time.Now().UTC(),
	}).Error
	c.Set(ctxSkipAuditMiddlewareKey, true)

	OK(c, gin.H{
		"requested":        len(targetIDs),
		"dispatched":       dispatchedCount,
		"skippedOffline":   offlineCount,
		"skippedForbidden": skippedForbidden,
	})
}
