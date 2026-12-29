package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// HeartbeatSeqGuard enforces idempotent accounting of heartbeat traffic deltas per device.
// Rules aligned with PhoneManager v1.5+ / v2:
//   - seq <= 0 (legacy/untracked): always accept
//   - seq > lastSeq: advance watermark & accept
//   - seq <= lastSeq - 1000 OR (seq <= 50 && lastSeq >= 20): counter reset (reinstall/clear data), reset watermark & accept
//   - otherwise (duplicate or slightly out-of-order replay): reject delta accounting
type HeartbeatSeqGuard struct {
	mu      sync.Mutex
	lastSeq map[uint]int64
}

func NewHeartbeatSeqGuard() *HeartbeatSeqGuard {
	return &HeartbeatSeqGuard{lastSeq: make(map[uint]int64)}
}

// ShouldApply returns true if this heartbeatSeq has not yet been applied for deviceID.
func (g *HeartbeatSeqGuard) ShouldApply(deviceID uint, seq int64) bool {
	if seq <= 0 {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	last, ok := g.lastSeq[deviceID]
	if !ok {
		g.lastSeq[deviceID] = seq
		return true
	}
	if seq > last {
		g.lastSeq[deviceID] = seq
		return true
	}
	// Detect counter reset after app reinstall / data wipe
	if last-seq >= 1000 || (seq <= 50 && last >= 20 && last-seq >= 20) {
		g.lastSeq[deviceID] = seq
		return true
	}
	return false
}

// RemoteConfigSnapshot represents the merged global + group remote config and its deterministic hash.
type RemoteConfigSnapshot struct {
	Hash   string            `json:"hash"`
	Values map[string]string `json:"values,omitempty"`
}

// RemoteConfigCache caches group-merged AgentRemoteConfig snapshots in memory.
type RemoteConfigCache struct {
	db    *gorm.DB
	mu    sync.RWMutex
	cache map[uint]RemoteConfigSnapshot
}

func NewRemoteConfigCache(db *gorm.DB) *RemoteConfigCache {
	return &RemoteConfigCache{
		db:    db,
		cache: make(map[uint]RemoteConfigSnapshot),
	}
}

// Invalidate clears all cached group config snapshots (called on any remote-config CRUD).
func (c *RemoteConfigCache) Invalidate() {
	c.mu.Lock()
	c.cache = make(map[uint]RemoteConfigSnapshot)
	c.mu.Unlock()
}

// Snapshot returns the merged global (groupId=0) + group override remote config and its SHA-256 hash.
func (c *RemoteConfigCache) Snapshot(groupID uint) RemoteConfigSnapshot {
	c.mu.RLock()
	if snap, ok := c.cache[groupID]; ok {
		c.mu.RUnlock()
		return snap
	}
	c.mu.RUnlock()

	var rows []model.AgentRemoteConfig
	if groupID > 0 {
		c.db.Where("group_id IN ?", []uint{0, groupID}).Order("group_id ASC").Find(&rows)
	} else {
		c.db.Where("group_id = 0").Find(&rows)
	}

	merged := make(map[string]string, len(rows))
	for _, r := range rows {
		merged[r.CfgKey] = r.Value
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		_, _ = fmt.Fprintf(h, "%s=%s\n", k, merged[k])
	}
	hash := hex.EncodeToString(h.Sum(nil))[:16]

	snap := RemoteConfigSnapshot{Hash: hash, Values: merged}
	c.mu.Lock()
	c.cache[groupID] = snap
	c.mu.Unlock()
	return snap
}

// HeartbeatPayload matches the Agent CONTROL_RPC "heartbeat" payload schema.
type HeartbeatPayload struct {
	HeartbeatSeq          int64   `json:"heartbeatSeq"`
	BatteryLevel          int     `json:"batteryLevel"`
	IsCharging            bool    `json:"isCharging"`
	BatteryTemp           float64 `json:"batteryTemp"`
	MemoryUsedMB          int64   `json:"memoryUsedMb"`
	MemoryTotalMB         int64   `json:"memoryTotalMb"`
	StorageUsedGB         float64 `json:"storageUsedGb"`
	SignalStrength        int     `json:"signalStrength"`
	NetworkType           string  `json:"networkType"`
	CellularReady         bool    `json:"cellularReady"`
	WifiSsid              string  `json:"wifiSsid"`
	LocalIP               string  `json:"localIp"`
	PublicIP              string  `json:"publicIp"`
	SimState              string  `json:"simState"`
	Carrier               string  `json:"carrier"`
	SimOperator           string  `json:"simOperator"`
	PhoneNumber           string  `json:"phoneNumber"`
	Latitude              float64 `json:"latitude"`
	Longitude             float64 `json:"longitude"`
	AdbdListening         bool    `json:"adbdListening"`
	AdbdPort              int     `json:"adbdPort"`
	AdbdTlsPort           int     `json:"adbdTlsPort"`
	AdbdMode              string  `json:"adbdMode"`
	AccessibilityEnabled  bool    `json:"accessibilityEnabled"`
	AndroidVersion        string  `json:"androidVersion"`
	SdkInt                int     `json:"sdkInt"`
	OsName                string  `json:"osName"`
	OsVersion             string  `json:"osVersion"`
	OsBuild               string  `json:"osBuild"`
	ImeEnabled            *bool   `json:"imeEnabled"`
	ImeActive             *bool   `json:"imeActive"`
	ImeAutoSwitch         *bool   `json:"imeAutoSwitch"`
	VpnActive             *bool   `json:"vpnActive"`
	AdbEnabled            *bool   `json:"adbEnabled"`
	DevOptionsEnabled     *bool   `json:"devOptionsEnabled"`
	ScreenLockSecure      *bool   `json:"screenLockSecure"`
	RootLikely            *bool   `json:"rootLikely"`
	IsEnterpriseMode      *bool   `json:"isEnterpriseMode"`
	AgentVersionCode      int     `json:"agentVersionCode"`
	AgentVersionName      string  `json:"agentVersionName"`
	AppListHash           string  `json:"appListHash"`
	ProxyRunning          bool    `json:"proxyRunning"`
	ActiveStreams         int     `json:"activeStreams"`
	MobileTxDelta         int64   `json:"mobileTxDelta"`
	MobileRxDelta         int64   `json:"mobileRxDelta"`
	WifiTxDelta           int64   `json:"wifiTxDelta"`
	WifiRxDelta           int64   `json:"wifiRxDelta"`
	ProxyTxDelta            int64   `json:"proxyTxDelta"`
	ProxyRxDelta            int64   `json:"proxyRxDelta"`
	AgentTxDelta            int64   `json:"agentTxDelta"`
	AgentRxDelta            int64   `json:"agentRxDelta"`
	AgentCellularBytesDelta int64   `json:"agentCellularBytesDelta"`
	ApkDownloadBytesDelta   int64   `json:"apkDownloadBytesDelta"`
	LogUploadBytesDelta     int64   `json:"logUploadBytesDelta"`
	RemoteConfigHash        string  `json:"remoteConfigHash"`
	SupportsSyncBundle      bool    `json:"supportsSyncBundle,omitempty"`
	PendingApk              *struct {
		TaskID   uint   `json:"taskId"`
		Phase    string `json:"phase"`
		Progress int    `json:"progress"`
		Error    string `json:"error"`
	} `json:"pendingApk"`
}

// SyncBundleRemoteConfig carries the full merged remote config snapshot inside a "sync_bundle" push.
// Unlike HeartbeatAckPayload's diff RemoteConfigSnapshot, Values has no omitempty so even an empty
// config map is emitted explicitly as "values": {}.
type SyncBundleRemoteConfig struct {
	Hash   string            `json:"hash"`
	Values map[string]string `json:"values"`
}

// SyncBundlePayload is pushed directly over 0x03 CONTROL_RPC ("sync_bundle") to capable online
// Agents for zero-RTT hot synchronization of remote config, device profile, and traffic quota.
// DeviceName, AssetCode, and GroupName intentionally omit `omitempty` so clearing them emits explicit "".
type SyncBundlePayload struct {
	Reason        string                  `json:"reason,omitempty"`
	ServerTime    int64                   `json:"serverTime"`
	DeviceName    string                  `json:"deviceName"`
	AssetCode     string                  `json:"assetCode"`
	GroupName     string                  `json:"groupName"`
	DeviceProfile *DeviceProfilePayload   `json:"deviceProfile,omitempty"`
	TrafficQuota  *TrafficQuotaSnapshot   `json:"trafficQuota,omitempty"`
	RemoteConfig  *SyncBundleRemoteConfig `json:"remoteConfig,omitempty"`
}

// HeartbeatAckPayload is sent back to the Agent inside "heartbeat_ack".
type HeartbeatAckPayload struct {
	ServerTime          int64                 `json:"serverTime"`
	HeartbeatIntervalMs int64                 `json:"heartbeatIntervalMs"`
	RequestAppList      bool                  `json:"requestAppList"`
	DeviceName          string                `json:"deviceName"`
	AssetCode           string                `json:"assetCode"`
	GroupName           string                `json:"groupName"`
	DeviceProfile       *DeviceProfilePayload `json:"deviceProfile,omitempty"`
	TrafficQuota        *TrafficQuotaSnapshot `json:"trafficQuota,omitempty"`
	RemoteConfig        RemoteConfigSnapshot  `json:"remoteConfig"`
	PendingCommands     []map[string]any      `json:"pendingCommands,omitempty"`
	EnterprisePolicy    json.RawMessage       `json:"enterprisePolicy,omitempty"`
}

// HeartbeatProcessor handles incoming Agent heartbeats, logs, command acks, and app list diffs.
type HeartbeatProcessor struct {
	db            *gorm.DB
	otaSvc        *ota.Service
	cfgCache      *RemoteConfigCache
	quotaGuard    *TrafficQuotaGuard
	seqGuard      *HeartbeatSeqGuard
	geocoder      *Geocoder
	ipIntel       *IPIntelService
	geo                 *netiputil.GeoResolver
	onWirelessAdbReport func(deviceID uint, adbdPort, adbdTlsPort int, adbdMode string, adbdListening bool)
	externalURLMu       sync.RWMutex
	externalURL         string
}

func NewHeartbeatProcessor(db *gorm.DB, otaSvc *ota.Service, cfgCache *RemoteConfigCache, geocoder *Geocoder, ipIntel *IPIntelService, externalURL string) *HeartbeatProcessor {
	return &HeartbeatProcessor{
		db:          db,
		otaSvc:      otaSvc,
		cfgCache:    cfgCache,
		quotaGuard:  NewTrafficQuotaGuard(db, cfgCache),
		seqGuard:    NewHeartbeatSeqGuard(),
		geocoder:    geocoder,
		ipIntel:     ipIntel,
		externalURL: strings.TrimRight(strings.TrimSpace(externalURL), "/"),
	}
}

// SetExternalURL safely updates the server external URL used when dispatching background OTA commands.
func (p *HeartbeatProcessor) SetExternalURL(u string) {
	p.externalURLMu.Lock()
	p.externalURL = strings.TrimRight(strings.TrimSpace(u), "/")
	p.externalURLMu.Unlock()
}

func (p *HeartbeatProcessor) getExternalURL() string {
	p.externalURLMu.RLock()
	defer p.externalURLMu.RUnlock()
	return p.externalURL
}

// SetQuotaGuard attaches a shared TrafficQuotaGuard instance.
func (p *HeartbeatProcessor) SetQuotaGuard(g *TrafficQuotaGuard) {
	if g != nil {
		p.quotaGuard = g
	}
}

// QuotaGuard returns the active TrafficQuotaGuard used by this processor.
func (p *HeartbeatProcessor) QuotaGuard() *TrafficQuotaGuard {
	return p.quotaGuard
}

// SetGeoResolver attaches the offline OwnCore GeoIP/ASN/QQWry resolver for zero-rate-limit IP enrichment.
func (p *HeartbeatProcessor) SetGeoResolver(geo *netiputil.GeoResolver) {
	p.geo = geo
}

// SetWirelessAdbReporter registers a callback receiving live wireless ADB port & mode updates from heartbeats.
func (p *HeartbeatProcessor) SetWirelessAdbReporter(fn func(deviceID uint, adbdPort, adbdTlsPort int, adbdMode string, adbdListening bool)) {
	p.onWirelessAdbReport = fn
}

// BuildSyncBundle constructs a full SyncBundlePayload matching HeartbeatAckPayload's sync fields
// (deviceName, assetCode, groupName, deviceProfile, trafficQuota, and full merged remoteConfig).
func (p *HeartbeatProcessor) BuildSyncBundle(dev *model.Device, reason string) *SyncBundlePayload {
	if dev == nil {
		return nil
	}
	cur := *dev
	if p.db != nil && cur.ID > 0 {
		var fresh model.Device
		if err := p.db.First(&fresh, cur.ID).Error; err == nil {
			cur = fresh
		}
	}

	groupName := ""
	if cur.GroupID > 0 && p.db != nil {
		var grp model.DeviceGroup
		if err := p.db.First(&grp, cur.GroupID).Error; err == nil {
			groupName = grp.Name
		}
	}
	assetCode := strings.TrimSpace(cur.AssetCode)
	if assetCode == "" {
		assetCode = strings.TrimSpace(cur.McmsAssetCode)
	}

	profile := BuildDeviceProfile(p.db, &cur, groupName)
	var quotaPtr *TrafficQuotaSnapshot
	if p.quotaGuard != nil {
		q := p.quotaGuard.EvaluateDevice(&cur)
		quotaPtr = &q
	}

	var rcPtr *SyncBundleRemoteConfig
	if p.cfgCache != nil {
		snap := p.cfgCache.Snapshot(cur.GroupID)
		vals := snap.Values
		if vals == nil {
			vals = map[string]string{}
		}
		rcPtr = &SyncBundleRemoteConfig{
			Hash:   snap.Hash,
			Values: vals,
		}
	}

	return &SyncBundlePayload{
		Reason:        strings.TrimSpace(reason),
		ServerTime:    time.Now().UTC().UnixMilli(),
		DeviceName:    cur.Name,
		AssetCode:     assetCode,
		GroupName:     groupName,
		DeviceProfile: profile,
		TrafficQuota:  quotaPtr,
		RemoteConfig:  rcPtr,
	}
}

// ProcessHeartbeat processes a Control RPC or HTTP heartbeat from a device and returns heartbeat_ack.
func (p *HeartbeatProcessor) ProcessHeartbeat(sess *tunnel.AgentSession, raw json.RawMessage) (*HeartbeatAckPayload, error) {
	var hb HeartbeatPayload
	if err := json.Unmarshal(raw, &hb); err != nil {
		return nil, fmt.Errorf("decode heartbeat: %w", err)
	}
	if hb.SupportsSyncBundle && sess != nil {
		sess.SetSupportsSyncBundle(true)
	}

	var dev model.Device
	if err := p.db.First(&dev, sess.DeviceID).Error; err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"last_heartbeat_at":     now,
		"last_online_at":        now,
		"battery_level":         hb.BatteryLevel,
		"is_charging":           hb.IsCharging,
		"battery_temp":          hb.BatteryTemp,
		"memory_used_mb":        hb.MemoryUsedMB,
		"memory_total_mb":       hb.MemoryTotalMB,
		"storage_used_gb":       hb.StorageUsedGB,
		"signal_strength":       hb.SignalStrength,
		"cellular_ready":        hb.CellularReady,
		"proxy_running":         hb.ProxyRunning,
		"adbd_listening":        hb.AdbdListening,
		"accessibility_enabled": hb.AccessibilityEnabled,
	}
	if hb.NetworkType != "" {
		updates["network_type"] = hb.NetworkType
	}
	if hb.WifiSsid != "" {
		updates["wifi_ssid"] = hb.WifiSsid
	}
	if hb.LocalIP != "" {
		updates["local_ip"] = hb.LocalIP
	}
	// PublicIPPreference: never overwrite an existing valid public IP with private/loopback/100.64.0.0/10 CGNAT IPs.
	chosenPublicIP, publicIPChanged := netiputil.SelectPreferredPublicIP(dev.PublicIP, hb.PublicIP)
	if chosenPublicIP != "" {
		if publicIPChanged || chosenPublicIP != dev.PublicIP {
			updates["public_ip"] = chosenPublicIP
		}
		if p.geo != nil && (publicIPChanged || dev.PublicIPLocation == "" || dev.PublicIPIsp == "") {
			geoInfo := p.geo.LookupIP(chosenPublicIP)
			if geoInfo.LocationDisplay != "" {
				updates["public_ip_location"] = geoInfo.LocationDisplay
			}
			if geoInfo.ISPDisplay != "" {
				updates["public_ip_isp"] = geoInfo.ISPDisplay
			}
			updates["public_ip_risk_score"] = geoInfo.RiskScore
			updates["public_ip_risk_level"] = geoInfo.RiskLevel
			updates["public_ip_checked_at"] = now
		}
	}
	if hb.SimState != "" {
		updates["sim_state"] = hb.SimState
	}
	if hb.Carrier != "" {
		updates["carrier"] = hb.Carrier
	}
	if hb.SimOperator != "" {
		updates["sim_operator"] = hb.SimOperator
	}
	if hb.PhoneNumber != "" {
		updates["phone_number"] = hb.PhoneNumber
	}
	if hb.AdbdPort > 0 {
		updates["adbd_port"] = hb.AdbdPort
	} else if hb.AdbdTlsPort > 0 {
		updates["adbd_port"] = hb.AdbdTlsPort
	}
	if p.onWirelessAdbReport != nil {
		p.onWirelessAdbReport(dev.ID, hb.AdbdPort, hb.AdbdTlsPort, hb.AdbdMode, hb.AdbdListening)
	}
	if v := strings.TrimSpace(hb.AndroidVersion); v != "" {
		updates["android_version"] = v
	}
	if hb.SdkInt > 0 {
		updates["sdk_int"] = hb.SdkInt
	}
	if v := strings.TrimSpace(hb.OsName); v != "" {
		updates["os_name"] = v
	}
	if v := strings.TrimSpace(hb.OsVersion); v != "" {
		updates["os_version"] = v
	}
	if v := strings.TrimSpace(hb.OsBuild); v != "" {
		updates["os_build"] = v
	}
	if hb.ImeEnabled != nil {
		updates["ime_enabled"] = *hb.ImeEnabled
	}
	if hb.ImeActive != nil {
		updates["ime_active"] = *hb.ImeActive
	}
	if hb.ImeAutoSwitch != nil {
		updates["ime_auto_switch"] = *hb.ImeAutoSwitch
	}
	if hb.Latitude != 0 || hb.Longitude != 0 {
		updates["latitude"] = hb.Latitude
		updates["longitude"] = hb.Longitude
		updates["location_updated_at"] = now
	}
	if hb.VpnActive != nil {
		updates["vpn_active"] = *hb.VpnActive
	}
	if hb.AdbEnabled != nil {
		updates["adb_enabled"] = *hb.AdbEnabled
	}
	if hb.DevOptionsEnabled != nil {
		updates["dev_options_enabled"] = *hb.DevOptionsEnabled
	}
	if hb.ScreenLockSecure != nil {
		updates["screen_lock_secure"] = *hb.ScreenLockSecure
	}
	if hb.RootLikely != nil {
		updates["root_likely"] = *hb.RootLikely
	}
	if hb.IsEnterpriseMode != nil {
		updates["is_enterprise_mode"] = *hb.IsEnterpriseMode
	}
	if hb.AgentVersionCode > 0 {
		updates["agent_version_code"] = hb.AgentVersionCode
	}
	if hb.AgentVersionName != "" {
		updates["agent_version_name"] = hb.AgentVersionName
	}

	if err := p.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(updates).Error; err != nil {
		log.Printf("[heartbeat] update device %d failed: %v", dev.ID, err)
	}

	// Write time-series telemetry snapshot
	snap := model.DeviceStatusSnapshot{
		DeviceID:       dev.ID,
		BatteryLevel:   hb.BatteryLevel,
		IsCharging:     hb.IsCharging,
		BatteryTemp:    hb.BatteryTemp,
		MemoryUsedMB:   hb.MemoryUsedMB,
		MemoryTotalMB:  hb.MemoryTotalMB,
		StorageUsedGB:  hb.StorageUsedGB,
		NetworkType:    hb.NetworkType,
		CellularReady:  hb.CellularReady,
		SignalStrength: hb.SignalStrength,
		ProxyRunning:   hb.ProxyRunning,
		ActiveStreams:  hb.ActiveStreams,
		ReportTime:     now,
	}
	if err := p.db.Create(&snap).Error; err != nil {
		log.Printf("[heartbeat] write snapshot for device %d failed: %v", dev.ID, err)
	}

	// Idempotent traffic accounting protected by HeartbeatSeqGuard
	var refreshedQuota *TrafficQuotaSnapshot
	if p.seqGuard.ShouldApply(dev.ID, hb.HeartbeatSeq) {
		refreshedQuota = p.applyTrafficDelta(dev.ID, &hb)
	}

	// Trigger async AMap reverse geocoding (500m cache) and fallback IP risk intel enrichment
	if p.geocoder != nil && (hb.Latitude != 0 || hb.Longitude != 0) {
		p.geocoder.Enqueue(dev.ID, hb.Latitude, hb.Longitude)
	}
	if p.geo == nil && p.ipIntel != nil && chosenPublicIP != "" && (publicIPChanged || dev.PublicIPCheckedAt == nil) {
		p.ipIntel.Enqueue(dev.ID, chosenPublicIP)
	}

	// Reconcile pending OTA phase from heartbeat + trigger Auto-Upgrade if eligible
	if p.otaSvc != nil {
		if hb.PendingApk != nil {
			p.otaSvc.ReconcilePhaseFromHeartbeat(dev.ID, hb.PendingApk.TaskID, hb.PendingApk.Phase, hb.PendingApk.Progress, hb.PendingApk.Error, hb.AgentVersionCode)
		} else if hb.AgentVersionCode > 0 {
			p.otaSvc.ReconcilePhaseFromHeartbeat(dev.ID, 0, "", 0, "", hb.AgentVersionCode)
		}
		if hb.AgentVersionCode > 0 {
			dev.AgentVersionCode = hb.AgentVersionCode
		}
		justFailed := hb.PendingApk != nil && strings.EqualFold(hb.PendingApk.Phase, "FAILED")
		if !justFailed {
			var latestDev model.Device
			if err := p.db.First(&latestDev, dev.ID).Error; err == nil {
				p.otaSvc.EnsureAutoUpgradeForDevice(&latestDev, p.getExternalURL())
			}
		}
	}

	// Build remote config diff (omit values when client already matches hash)
	cfgSnap := p.cfgCache.Snapshot(dev.GroupID)
	ackCfg := RemoteConfigSnapshot{Hash: cfgSnap.Hash}
	if hb.RemoteConfigHash == "" || hb.RemoteConfigHash != cfgSnap.Hash {
		ackCfg.Values = cfgSnap.Values
	}

	// Request full app list if hash changed or never reported
	requestApps := false
	if hb.AppListHash != "" && hb.AppListHash != dev.AppListHash {
		requestApps = true
	}

	// Collect undispatched commands (general DeviceCommand + pending OtaTask)
	var pendingCmds []map[string]any
	var dbCmds []model.DeviceCommand
	p.db.Where("device_id = ? AND status = ?", dev.ID, "pending").Order("id ASC").Limit(10).Find(&dbCmds)
	for _, cmd := range dbCmds {
		var payloadObj any
		if cmd.Payload != "" {
			_ = json.Unmarshal([]byte(cmd.Payload), &payloadObj)
		}
		pendingCmds = append(pendingCmds, map[string]any{
			"commandId":   cmd.CommandID,
			"commandType": cmd.CommandType,
			"payload":     payloadObj,
		})
		_ = p.db.Model(&model.DeviceCommand{}).Where("id = ?", cmd.ID).Updates(map[string]any{
			"status":  "sent",
			"sent_at": now,
		}).Error
	}
	if p.otaSvc != nil {
		pendingCmds = append(pendingCmds, p.otaSvc.PendingCommandsForDevice(dev.ID, p.getExternalURL())...)
	}

	// Reload latest device snapshot so profile reflects updated geo/phoneNumber/etc.
	var freshDev model.Device
	if err := p.db.First(&freshDev, dev.ID).Error; err == nil {
		dev = freshDev
	}

	groupName := ""
	if dev.GroupID > 0 {
		var grp model.DeviceGroup
		if err := p.db.First(&grp, dev.GroupID).Error; err == nil {
			groupName = grp.Name
		}
	}
	assetCode := strings.TrimSpace(dev.AssetCode)
	if assetCode == "" {
		assetCode = strings.TrimSpace(dev.McmsAssetCode)
	}

	profile := BuildDeviceProfile(p.db, &dev, groupName)
	var quotaSnap TrafficQuotaSnapshot
	if refreshedQuota != nil {
		quotaSnap = *refreshedQuota
	} else if p.quotaGuard != nil {
		quotaSnap = p.quotaGuard.EvaluateDevice(&dev)
	}

	ack := &HeartbeatAckPayload{
		ServerTime:          now.UnixMilli(),
		HeartbeatIntervalMs: dev.HeartbeatIntervalMs,
		RequestAppList:      requestApps,
		DeviceName:          dev.Name,
		AssetCode:           assetCode,
		GroupName:           groupName,
		DeviceProfile:       profile,
		TrafficQuota:        &quotaSnap,
		RemoteConfig:        ackCfg,
		PendingCommands:     pendingCmds,
	}
	if strings.TrimSpace(dev.EnterprisePolicy) != "" {
		ack.EnterprisePolicy = json.RawMessage(dev.EnterprisePolicy)
	}
	return ack, nil
}

func (p *HeartbeatProcessor) applyTrafficDelta(deviceID uint, hb *HeartbeatPayload) *TrafficQuotaSnapshot {
	if hb.MobileTxDelta <= 0 && hb.MobileRxDelta <= 0 &&
		hb.WifiTxDelta <= 0 && hb.WifiRxDelta <= 0 &&
		hb.ProxyTxDelta <= 0 && hb.ProxyRxDelta <= 0 &&
		hb.AgentTxDelta <= 0 && hb.AgentRxDelta <= 0 &&
		hb.AgentCellularBytesDelta <= 0 &&
		hb.ApkDownloadBytesDelta <= 0 && hb.LogUploadBytesDelta <= 0 {
		return nil
	}

	today := time.Now().Format("2006-01-02")
	if p.quotaGuard != nil {
		today = p.quotaGuard.now().Format("2006-01-02")
	}
	row := model.DeviceTrafficDaily{
		DeviceID:           deviceID,
		Date:               today,
		MobileTxBytes:      maxZero(hb.MobileTxDelta),
		MobileRxBytes:      maxZero(hb.MobileRxDelta),
		WifiTxBytes:        maxZero(hb.WifiTxDelta),
		WifiRxBytes:        maxZero(hb.WifiRxDelta),
		ProxyTxBytes:       maxZero(hb.ProxyTxDelta),
		ProxyRxBytes:       maxZero(hb.ProxyRxDelta),
		AgentTxBytes:       maxZero(hb.AgentTxDelta),
		AgentRxBytes:       maxZero(hb.AgentRxDelta),
		AgentCellularBytes: maxZero(hb.AgentCellularBytesDelta),
		ApkDownloadBytes:   maxZero(hb.ApkDownloadBytesDelta),
		LogUploadBytes:     maxZero(hb.LogUploadBytesDelta),
		UpdatedAt:          time.Now().UTC(),
	}

	err := p.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "device_id"}, {Name: "date"}},
		DoUpdates: clause.Assignments(map[string]any{
			"mobile_tx_bytes":      gorm.Expr("mobile_tx_bytes + ?", row.MobileTxBytes),
			"mobile_rx_bytes":      gorm.Expr("mobile_rx_bytes + ?", row.MobileRxBytes),
			"wifi_tx_bytes":        gorm.Expr("wifi_tx_bytes + ?", row.WifiTxBytes),
			"wifi_rx_bytes":        gorm.Expr("wifi_rx_bytes + ?", row.WifiRxBytes),
			"proxy_tx_bytes":       gorm.Expr("proxy_tx_bytes + ?", row.ProxyTxBytes),
			"proxy_rx_bytes":       gorm.Expr("proxy_rx_bytes + ?", row.ProxyRxBytes),
			"agent_tx_bytes":       gorm.Expr("agent_tx_bytes + ?", row.AgentTxBytes),
			"agent_rx_bytes":       gorm.Expr("agent_rx_bytes + ?", row.AgentRxBytes),
			"agent_cellular_bytes": gorm.Expr("agent_cellular_bytes + ?", row.AgentCellularBytes),
			"apk_download_bytes":   gorm.Expr("apk_download_bytes + ?", row.ApkDownloadBytes),
			"log_upload_bytes":     gorm.Expr("log_upload_bytes + ?", row.LogUploadBytes),
			"updated_at":           time.Now().UTC(),
		}),
	}).Create(&row).Error
	if err != nil {
		log.Printf("[heartbeat] update daily traffic for device %d failed: %v", deviceID, err)
		return nil
	}
	if p.quotaGuard != nil {
		if snap, ok := p.quotaGuard.RefreshDevice(deviceID); ok {
			return &snap
		}
	}
	return nil
}

func maxZero(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// HandleLogs persists Agent-uploaded diagnostic logs with clock-skew correction based on sentAtMs.
func (p *HeartbeatProcessor) HandleLogs(sess *tunnel.AgentSession, raw json.RawMessage) {
	var msg struct {
		SentAtMs int64 `json:"sentAtMs"`
		Entries  []struct {
			Level     string `json:"level"`
			Tag       string `json:"tag"`
			Message   string `json:"message"`
			LogTimeMs int64  `json:"logTimeMs"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || len(msg.Entries) == 0 {
		return
	}

	now := time.Now().UTC()
	var offsetMs int64
	if msg.SentAtMs > 0 {
		offsetMs = now.UnixMilli() - msg.SentAtMs
	}

	rows := make([]model.DeviceLog, 0, len(msg.Entries))
	for _, e := range msg.Entries {
		logTime := now
		if e.LogTimeMs > 0 {
			logTime = time.UnixMilli(e.LogTimeMs + offsetMs).UTC()
		}
		lvl := strings.ToUpper(strings.TrimSpace(e.Level))
		if lvl == "" {
			lvl = "INFO"
		}
		rows = append(rows, model.DeviceLog{
			DeviceID:   sess.DeviceID,
			Level:      lvl,
			Tag:        e.Tag,
			Message:    e.Message,
			LogTime:    logTime,
			ReceivedAt: now,
		})
	}
	if len(rows) > 0 {
		_ = p.db.CreateInBatches(&rows, 100).Error
	}
}

// HandleCommandAck updates DeviceCommand status when Agent replies over Control RPC or HTTP.
func (p *HeartbeatProcessor) HandleCommandAck(deviceID uint, raw json.RawMessage) {
	var ack struct {
		CommandID string          `json:"commandId"`
		Success   bool            `json:"success"`
		Message   string          `json:"message"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil || ack.CommandID == "" {
		return
	}
	status := "acked"
	if !ack.Success {
		status = "failed"
	}
	resultStr := ack.Message
	if len(ack.Data) > 0 && string(ack.Data) != "null" {
		resultStr = string(ack.Data)
	}
	now := time.Now().UTC()
	_ = p.db.Model(&model.DeviceCommand{}).
		Where("command_id = ? AND device_id = ?", ack.CommandID, deviceID).
		Updates(map[string]any{
			"status":   status,
			"result":   resultStr,
			"acked_at": now,
		}).Error
}

// AppReportItem describes one installed application reported by the Agent.
type AppReportItem struct {
	PackageName      string `json:"packageName"`
	AppName          string `json:"appName"`
	VersionName      string `json:"versionName"`
	VersionCode      int64  `json:"versionCode"`
	IsSystem         bool   `json:"isSystem"`
	InstallerPackage string `json:"installerPackage"`
	FirstInstallTime int64  `json:"firstInstallTime"`
	LastUpdateTime   int64  `json:"lastUpdateTime"`
}

// ApplyAppListSnapshot diffs the reported app list against existing DeviceApp rows,
// writes DeviceAppEvent entries (skipping event storm on first baseline report), and updates Device.
func ApplyAppListSnapshot(db *gorm.DB, dev *model.Device, appListHash string, apps []AppReportItem) (int, error) {
	isBaseline := dev.AppsReportedAt == nil
	now := time.Now().UTC()

	var existing []model.DeviceApp
	db.Where("device_id = ?", dev.ID).Find(&existing)
	oldMap := make(map[string]model.DeviceApp, len(existing))
	for _, e := range existing {
		oldMap[e.PackageName] = e
	}

	newMap := make(map[string]AppReportItem, len(apps))
	for _, a := range apps {
		if a.PackageName == "" {
			continue
		}
		newMap[a.PackageName] = a
	}

	var events []model.DeviceAppEvent
	if !isBaseline {
		for pkg, cur := range newMap {
			old, existed := oldMap[pkg]
			if !existed {
				events = append(events, model.DeviceAppEvent{
					DeviceID:       dev.ID,
					PackageName:    pkg,
					AppName:        cur.AppName,
					EventType:      "installed",
					NewVersionName: cur.VersionName,
					NewVersionCode: cur.VersionCode,
					EventTime:      now,
				})
			} else if cur.VersionCode != old.VersionCode || cur.VersionName != old.VersionName {
				evType := "upgraded"
				if cur.VersionCode < old.VersionCode {
					evType = "downgraded"
				}
				events = append(events, model.DeviceAppEvent{
					DeviceID:       dev.ID,
					PackageName:    pkg,
					AppName:        cur.AppName,
					EventType:      evType,
					OldVersionName: old.VersionName,
					OldVersionCode: old.VersionCode,
					NewVersionName: cur.VersionName,
					NewVersionCode: cur.VersionCode,
					EventTime:      now,
				})
			}
		}
		for pkg, old := range oldMap {
			if _, stillThere := newMap[pkg]; !stillThere {
				events = append(events, model.DeviceAppEvent{
					DeviceID:       dev.ID,
					PackageName:    pkg,
					AppName:        old.AppName,
					EventType:      "uninstalled",
					OldVersionName: old.VersionName,
					OldVersionCode: old.VersionCode,
					EventTime:      now,
				})
			}
		}
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("device_id = ?", dev.ID).Delete(&model.DeviceApp{}).Error; err != nil {
			return err
		}
		if len(newMap) > 0 {
			rows := make([]model.DeviceApp, 0, len(newMap))
			for _, a := range newMap {
				rows = append(rows, model.DeviceApp{
					DeviceID:         dev.ID,
					PackageName:      a.PackageName,
					AppName:          a.AppName,
					VersionName:      a.VersionName,
					VersionCode:      a.VersionCode,
					IsSystem:         a.IsSystem,
					InstallerPackage: a.InstallerPackage,
					FirstInstallTime: a.FirstInstallTime,
					LastUpdateTime:   a.LastUpdateTime,
					UpdatedAt:        now,
				})
			}
			if err := tx.CreateInBatches(&rows, 100).Error; err != nil {
				return err
			}
		}
		if len(events) > 0 {
			if err := tx.CreateInBatches(&events, 100).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
			"app_list_hash":    appListHash,
			"app_count":        len(newMap),
			"apps_reported_at": now,
		}).Error
	})
	return len(events), err
}
