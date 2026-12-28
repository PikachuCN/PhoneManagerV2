package worker

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

const (
	QuotaMetricCellularAndProxy = "cellular_and_proxy"
	QuotaMetricAgentTotal       = "agent_total"

	bytesPerMB int64 = 1024 * 1024
)

// DeviceProfilePayload is pushed to the Android Agent inside enroll and heartbeat_ack responses.
type DeviceProfilePayload struct {
	DeviceID         uint                      `json:"deviceId"`
	DeviceName       string                    `json:"deviceName"`
	MarketName       string                    `json:"marketName"`
	AssetCode        string                    `json:"assetCode"`
	GroupName        string                    `json:"groupName"`
	OwnerName        string                    `json:"ownerName"`
	WechatAccount    string                    `json:"wechatAccount"`
	PhoneNumber      string                    `json:"phoneNumber"`
	Remark           string                    `json:"remark"`
	ProxyPort        int                       `json:"proxyPort"`
	ProxyPortEnabled bool                      `json:"proxyPortEnabled"`
	PublicIPLocation string                    `json:"publicIpLocation"`
	PublicIPIsp      string                    `json:"publicIpIsp"`
	CustomFields     []model.DeviceCustomField `json:"customFields"`
}

// BuildDeviceProfile constructs the full DeviceProfilePayload with MCMS fallback and proxy port lookup.
func BuildDeviceProfile(db *gorm.DB, dev *model.Device, groupName string) *DeviceProfilePayload {
	if dev == nil {
		return nil
	}
	if groupName == "" && dev.GroupID > 0 && db != nil {
		var grp model.DeviceGroup
		if err := db.First(&grp, dev.GroupID).Error; err == nil {
			groupName = grp.Name
		}
	}

	assetCode := strings.TrimSpace(dev.AssetCode)
	if assetCode == "" {
		assetCode = strings.TrimSpace(dev.McmsAssetCode)
	}
	ownerName := strings.TrimSpace(dev.OwnerName)
	if ownerName == "" {
		ownerName = strings.TrimSpace(dev.McmsCustodianName)
	}

	proxyPort := dev.ProxyPort
	proxyPortEnabled := dev.ProxyPortEnabled
	if db != nil && dev.ID > 0 {
		var portCfg model.DeviceProxyPort
		if err := db.Where("device_id = ?", dev.ID).First(&portCfg).Error; err == nil {
			proxyPort = portCfg.Port
			proxyPortEnabled = portCfg.Enabled
		}
	}

	return &DeviceProfilePayload{
		DeviceID:         dev.ID,
		DeviceName:       dev.Name,
		MarketName:       dev.MarketName,
		AssetCode:        assetCode,
		GroupName:        groupName,
		OwnerName:        ownerName,
		WechatAccount:    dev.WechatAccount,
		PhoneNumber:      dev.PhoneNumber,
		Remark:           dev.Remark,
		ProxyPort:        proxyPort,
		ProxyPortEnabled: proxyPortEnabled,
		PublicIPLocation: dev.PublicIPLocation,
		PublicIPIsp:      dev.PublicIPIsp,
		CustomFields:     model.ParseDeviceCustomFields(dev.CustomFields),
	}
}

// TrafficQuotaSnapshot summarizes a device's today/month traffic usage, effective limits,
// and real-time circuit-break protection status.
type TrafficQuotaSnapshot struct {
	TodayAgentBytes    int64  `json:"todayAgentBytes"`
	TodayProxyBytes    int64  `json:"todayProxyBytes"`
	TodayCellularBytes int64  `json:"todayCellularBytes"`
	MonthAgentBytes    int64  `json:"monthAgentBytes"`
	MonthProxyBytes    int64  `json:"monthProxyBytes"`
	MonthCellularBytes int64  `json:"monthCellularBytes"`
	DailyQuotaMB       int64  `json:"dailyQuotaMb"`
	MonthlyQuotaMB     int64  `json:"monthlyQuotaMb"`
	AutoCircuitBreak   bool   `json:"autoCircuitBreak"`
	QuotaMetric        string `json:"quotaMetric"`
	QuotaBypassPeriod  string `json:"quotaBypassPeriod"`
	QuotaExceeded      bool   `json:"quotaExceeded"`
	QuotaReason        string `json:"quotaReason"`

	// Internal breakdown used by alert evaluation and in-memory delta updates.
	DailyUsedBytes   int64 `json:"-"`
	MonthlyUsedBytes int64 `json:"-"`
	RawDailyExceeded bool  `json:"-"`
	RawMonthExceeded bool  `json:"-"`
	BypassActive     bool  `json:"-"`
}

type quotaPolicy struct {
	dailyQuotaMB     int64
	monthlyQuotaMB   int64
	autoCircuitBreak bool
	quotaMetric      string
	cfgHash          string
}

type cachedQuotaEntry struct {
	groupID             uint
	dailyQuotaOverride  int64
	monthQuotaOverride  int64
	quotaBypassPeriod   string
	rawTodayAgent       int64
	rawTodayProxy       int64
	rawTodayCellular    int64
	rawMonthAgent       int64
	rawMonthProxy       int64
	rawMonthCellular    int64
	dateKey             string
	cfgHash             string
	fetchedAt           time.Time
	snap                TrafficQuotaSnapshot
}

// TrafficQuotaGuard evaluates per-device daily and monthly traffic quotas with a fast
// read-through in-memory cache that reconciles against DeviceTrafficDaily and RemoteConfigCache.
type TrafficQuotaGuard struct {
	db       *gorm.DB
	cfgCache *RemoteConfigCache
	nowFn    func() time.Time
	cacheTTL time.Duration

	mu    sync.RWMutex
	cache map[uint]cachedQuotaEntry
}

// NewTrafficQuotaGuard constructs a TrafficQuotaGuard backed by db and cfgCache.
func NewTrafficQuotaGuard(db *gorm.DB, cfgCache *RemoteConfigCache) *TrafficQuotaGuard {
	return &TrafficQuotaGuard{
		db:       db,
		cfgCache: cfgCache,
		nowFn:    time.Now,
		cacheTTL: 15 * time.Second,
		cache:    make(map[uint]cachedQuotaEntry),
	}
}

// SetNowFunc overrides the wall clock (for deterministic midnight/month-boundary unit tests).
func (g *TrafficQuotaGuard) SetNowFunc(fn func() time.Time) {
	if g == nil || fn == nil {
		return
	}
	g.mu.Lock()
	g.nowFn = fn
	g.cache = make(map[uint]cachedQuotaEntry)
	g.mu.Unlock()
}

func (g *TrafficQuotaGuard) now() time.Time {
	g.mu.RLock()
	fn := g.nowFn
	g.mu.RUnlock()
	if fn == nil {
		return time.Now()
	}
	return fn()
}

// InvalidateDevice evicts cached quota state for a single device.
func (g *TrafficQuotaGuard) InvalidateDevice(deviceID uint) {
	if g == nil || deviceID == 0 {
		return
	}
	g.mu.Lock()
	delete(g.cache, deviceID)
	g.mu.Unlock()
}

// InvalidateAll clears the entire quota cache (e.g. after remote config edits).
func (g *TrafficQuotaGuard) InvalidateAll() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.cache = make(map[uint]cachedQuotaEntry)
	g.mu.Unlock()
}

// RefreshDevice reloads the device and its current-month traffic rows from DB and refreshes cache.
func (g *TrafficQuotaGuard) RefreshDevice(deviceID uint) (TrafficQuotaSnapshot, bool) {
	if g == nil || g.db == nil || deviceID == 0 {
		return TrafficQuotaSnapshot{}, false
	}
	g.InvalidateDevice(deviceID)
	var dev model.Device
	if err := g.db.First(&dev, deviceID).Error; err != nil {
		return TrafficQuotaSnapshot{}, false
	}
	return g.EvaluateDevice(&dev), true
}

// RecordProxyTraffic increments the in-memory proxy byte counters immediately after socks5
// writes proxy traffic to DB so subsequent proxy connections see quota breaches in milliseconds.
func (g *TrafficQuotaGuard) RecordProxyTraffic(deviceID uint, txBytes, rxBytes int64) {
	if g == nil || deviceID == 0 {
		return
	}
	delta := maxZero(txBytes) + maxZero(rxBytes)
	if delta <= 0 {
		return
	}

	now := g.now()
	today := now.Format("2006-01-02")
	month := now.Format("2006-01")

	g.mu.Lock()
	ent, ok := g.cache[deviceID]
	if !ok {
		g.mu.Unlock()
		return
	}
	if ent.dateKey != today {
		delete(g.cache, deviceID)
		g.mu.Unlock()
		return
	}
	groupID := ent.groupID
	g.mu.Unlock()

	pol := g.resolvePolicy(groupID)

	g.mu.Lock()
	ent, ok = g.cache[deviceID]
	if !ok || ent.dateKey != today {
		g.mu.Unlock()
		return
	}
	ent.rawTodayProxy += delta
	ent.rawMonthProxy += delta
	ent.cfgHash = pol.cfgHash
	ent.fetchedAt = now
	ent.snap = computeQuotaSnapshot(
		ent.dailyQuotaOverride,
		ent.monthQuotaOverride,
		ent.quotaBypassPeriod,
		pol,
		today,
		month,
		ent.rawTodayAgent,
		ent.rawTodayProxy,
		ent.rawTodayCellular,
		ent.rawMonthAgent,
		ent.rawMonthProxy,
		ent.rawMonthCellular,
	)
	g.cache[deviceID] = ent
	g.mu.Unlock()
}

// IsBlocked returns true when deviceID has exceeded its effective daily/monthly quota,
// autoCircuitBreak is enabled, and no active QuotaBypassPeriod exempts the current period.
func (g *TrafficQuotaGuard) IsBlocked(deviceID uint) (bool, string) {
	if g == nil || deviceID == 0 {
		return false, ""
	}
	now := g.now()
	today := now.Format("2006-01-02")

	g.mu.RLock()
	ent, ok := g.cache[deviceID]
	ttl := g.cacheTTL
	g.mu.RUnlock()

	if ok && ent.dateKey == today && now.Sub(ent.fetchedAt) >= 0 && now.Sub(ent.fetchedAt) < ttl {
		cfgValid := true
		if g.cfgCache != nil {
			cfgValid = g.cfgCache.Snapshot(ent.groupID).Hash == ent.cfgHash
		}
		if cfgValid {
			if ent.snap.QuotaExceeded && ent.snap.AutoCircuitBreak {
				return true, ent.snap.QuotaReason
			}
			return false, ""
		}
	}

	if g.db == nil {
		return false, ""
	}
	var dev model.Device
	if err := g.db.First(&dev, deviceID).Error; err != nil {
		return false, ""
	}
	snap := g.EvaluateDevice(&dev)
	if snap.QuotaExceeded && snap.AutoCircuitBreak {
		return true, snap.QuotaReason
	}
	return false, ""
}

// EvaluateDevice queries the current month's DeviceTrafficDaily rows for dev, evaluates
// effective daily/monthly quota status, and updates the in-memory cache.
func (g *TrafficQuotaGuard) EvaluateDevice(dev *model.Device) TrafficQuotaSnapshot {
	if dev == nil {
		return TrafficQuotaSnapshot{}
	}
	if g == nil {
		return computeQuotaSnapshot(dev.DailyQuotaMB, dev.MonthlyQuotaMB, dev.QuotaBypassPeriod, defaultQuotaPolicy(), time.Now().Format("2006-01-02"), time.Now().Format("2006-01"), 0, 0, 0, 0, 0, 0)
	}
	res := g.EvaluateDevicesBatch([]model.Device{*dev})
	return res[dev.ID]
}

// EvaluateDevicesBatch evaluates quota snapshots for a batch of devices in a single DB query.
func (g *TrafficQuotaGuard) EvaluateDevicesBatch(devices []model.Device) map[uint]TrafficQuotaSnapshot {
	out := make(map[uint]TrafficQuotaSnapshot, len(devices))
	if len(devices) == 0 {
		return out
	}

	now := g.now()
	today := now.Format("2006-01-02")
	month := now.Format("2006-01")
	monthStart := month + "-01"
	monthEnd := month + "-31"

	devIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		devIDs = append(devIDs, d.ID)
	}

	type rawAccum struct {
		todayAgent    int64
		todayProxy    int64
		todayCellular int64
		monthAgent    int64
		monthProxy    int64
		monthCellular int64
	}
	accumMap := make(map[uint]*rawAccum, len(devices))

	if g != nil && g.db != nil {
		var rows []model.DeviceTrafficDaily
		g.db.Where("device_id IN ? AND date >= ? AND date <= ?", devIDs, monthStart, monthEnd).Find(&rows)
		for _, r := range rows {
			acc := accumMap[r.DeviceID]
			if acc == nil {
				acc = &rawAccum{}
				accumMap[r.DeviceID] = acc
			}
			ag := maxZero(r.AgentTxBytes) + maxZero(r.AgentRxBytes)
			pr := maxZero(r.ProxyTxBytes) + maxZero(r.ProxyRxBytes)
			cl := maxZero(r.AgentCellularBytes)
			acc.monthAgent += ag
			acc.monthProxy += pr
			acc.monthCellular += cl
			if r.Date == today {
				acc.todayAgent += ag
				acc.todayProxy += pr
				acc.todayCellular += cl
			}
		}
	}

	polCache := make(map[uint]quotaPolicy)
	entries := make([]struct {
		id  uint
		ent cachedQuotaEntry
	}, 0, len(devices))

	for _, d := range devices {
		pol, ok := polCache[d.GroupID]
		if !ok {
			if g != nil {
				pol = g.resolvePolicy(d.GroupID)
			} else {
				pol = defaultQuotaPolicy()
			}
			polCache[d.GroupID] = pol
		}
		acc := accumMap[d.ID]
		var ta, tp, tc, ma, mp, mc int64
		if acc != nil {
			ta, tp, tc = acc.todayAgent, acc.todayProxy, acc.todayCellular
			ma, mp, mc = acc.monthAgent, acc.monthProxy, acc.monthCellular
		}
		snap := computeQuotaSnapshot(
			d.DailyQuotaMB,
			d.MonthlyQuotaMB,
			d.QuotaBypassPeriod,
			pol,
			today,
			month,
			ta, tp, tc,
			ma, mp, mc,
		)
		out[d.ID] = snap
		entries = append(entries, struct {
			id  uint
			ent cachedQuotaEntry
		}{
			id: d.ID,
			ent: cachedQuotaEntry{
				groupID:            d.GroupID,
				dailyQuotaOverride: d.DailyQuotaMB,
				monthQuotaOverride: d.MonthlyQuotaMB,
				quotaBypassPeriod:  strings.TrimSpace(d.QuotaBypassPeriod),
				rawTodayAgent:      ta,
				rawTodayProxy:      tp,
				rawTodayCellular:   tc,
				rawMonthAgent:      ma,
				rawMonthProxy:      mp,
				rawMonthCellular:   mc,
				dateKey:            today,
				cfgHash:            pol.cfgHash,
				fetchedAt:          now,
				snap:               snap,
			},
		})
	}

	if g != nil {
		g.mu.Lock()
		for _, item := range entries {
			g.cache[item.id] = item.ent
		}
		g.mu.Unlock()
	}

	return out
}

func defaultQuotaPolicy() quotaPolicy {
	return quotaPolicy{
		dailyQuotaMB:     0,
		monthlyQuotaMB:   0,
		autoCircuitBreak: true,
		quotaMetric:      QuotaMetricCellularAndProxy,
	}
}

func (g *TrafficQuotaGuard) resolvePolicy(groupID uint) quotaPolicy {
	pol := defaultQuotaPolicy()
	if g == nil {
		return pol
	}

	var values map[string]string
	if g.cfgCache != nil {
		snap := g.cfgCache.Snapshot(groupID)
		values = snap.Values
		pol.cfgHash = snap.Hash
	} else if g.db != nil {
		var rows []model.AgentRemoteConfig
		if groupID > 0 {
			g.db.Where("group_id IN ?", []uint{0, groupID}).Order("group_id ASC").Find(&rows)
		} else {
			g.db.Where("group_id = 0").Find(&rows)
		}
		values = make(map[string]string, len(rows))
		for _, r := range rows {
			values[r.CfgKey] = r.Value
		}
	}

	if len(values) == 0 {
		return pol
	}
	if v, ok := values["traffic.dailyQuotaMb"]; ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			pol.dailyQuotaMB = n
		}
	}
	if v, ok := values["traffic.monthlyQuotaMb"]; ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			pol.monthlyQuotaMB = n
		}
	}
	if v, ok := values["traffic.autoCircuitBreak"]; ok {
		trimmed := strings.ToLower(strings.TrimSpace(v))
		if trimmed == "false" || trimmed == "0" || trimmed == "no" || trimmed == "off" {
			pol.autoCircuitBreak = false
		} else if trimmed != "" {
			pol.autoCircuitBreak = true
		}
	}
	if v, ok := values["traffic.quotaMetric"]; ok {
		if strings.EqualFold(strings.TrimSpace(v), QuotaMetricAgentTotal) {
			pol.quotaMetric = QuotaMetricAgentTotal
		} else {
			pol.quotaMetric = QuotaMetricCellularAndProxy
		}
	}
	return pol
}

func computeQuotaSnapshot(
	deviceDailyMB int64,
	deviceMonthlyMB int64,
	bypassPeriod string,
	pol quotaPolicy,
	today string,
	month string,
	rawTodayAgent, rawTodayProxy, rawTodayCellular int64,
	rawMonthAgent, rawMonthProxy, rawMonthCellular int64,
) TrafficQuotaSnapshot {
	effDailyMB := pol.dailyQuotaMB
	if deviceDailyMB > 0 {
		effDailyMB = deviceDailyMB
	}
	if effDailyMB < 0 {
		effDailyMB = 0
	}

	effMonthlyMB := pol.monthlyQuotaMB
	if deviceMonthlyMB > 0 {
		effMonthlyMB = deviceMonthlyMB
	}
	if effMonthlyMB < 0 {
		effMonthlyMB = 0
	}

	todayCellularMetered := maxInt64(rawTodayCellular, rawTodayProxy)
	monthCellularMetered := maxInt64(rawMonthCellular, rawMonthProxy)

	metric := pol.quotaMetric
	if metric != QuotaMetricAgentTotal {
		metric = QuotaMetricCellularAndProxy
	}

	dailyUsed := todayCellularMetered
	monthlyUsed := monthCellularMetered
	if metric == QuotaMetricAgentTotal {
		dailyUsed = rawTodayAgent
		monthlyUsed = rawMonthAgent
	}

	rawDailyExceeded := effDailyMB > 0 && dailyUsed >= effDailyMB*bytesPerMB
	rawMonthExceeded := effMonthlyMB > 0 && monthlyUsed >= effMonthlyMB*bytesPerMB

	bp := strings.TrimSpace(bypassPeriod)
	bypassActive := bp != "" && (bp == today || bp == month)

	exceeded := (rawDailyExceeded || rawMonthExceeded) && !bypassActive
	reason := ""
	if exceeded {
		dailyUsedMB := float64(dailyUsed) / float64(bytesPerMB)
		monthUsedMB := float64(monthlyUsed) / float64(bytesPerMB)
		switch {
		case rawDailyExceeded && rawMonthExceeded:
			reason = fmt.Sprintf("今日流量已达上限 (%.1f/%d MB) 且本月流量已达上限 (%.1f/%d MB)", dailyUsedMB, effDailyMB, monthUsedMB, effMonthlyMB)
		case rawDailyExceeded:
			reason = fmt.Sprintf("今日流量已达上限 (%.1f/%d MB)", dailyUsedMB, effDailyMB)
		case rawMonthExceeded:
			reason = fmt.Sprintf("本月流量已达上限 (%.1f/%d MB)", monthUsedMB, effMonthlyMB)
		}
	}

	return TrafficQuotaSnapshot{
		TodayAgentBytes:    rawTodayAgent,
		TodayProxyBytes:    rawTodayProxy,
		TodayCellularBytes: todayCellularMetered,
		MonthAgentBytes:    rawMonthAgent,
		MonthProxyBytes:    rawMonthProxy,
		MonthCellularBytes: monthCellularMetered,
		DailyQuotaMB:       effDailyMB,
		MonthlyQuotaMB:     effMonthlyMB,
		AutoCircuitBreak:   pol.autoCircuitBreak,
		QuotaMetric:        metric,
		QuotaBypassPeriod:  bp,
		QuotaExceeded:      exceeded,
		QuotaReason:        reason,
		DailyUsedBytes:     dailyUsed,
		MonthlyUsedBytes:   monthlyUsed,
		RawDailyExceeded:   rawDailyExceeded,
		RawMonthExceeded:   rawMonthExceeded,
		BypassActive:       bypassActive,
	}
}

func maxInt64(a, b int64) int64 {
	if a >= b {
		return a
	}
	return b
}
