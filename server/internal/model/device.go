package model

import (
	"encoding/json"
	"strings"
	"time"
)

// DeviceCustomField represents an admin-configured key-value attribute displayed on the Android Agent.
type DeviceCustomField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ParseDeviceCustomFields decodes Device.CustomFields JSON into a normalized non-nil slice.
func ParseDeviceCustomFields(raw string) []DeviceCustomField {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []DeviceCustomField{}
	}
	var parsed []DeviceCustomField
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		return []DeviceCustomField{}
	}
	out := make([]DeviceCustomField, 0, len(parsed))
	for _, item := range parsed {
		lbl := strings.TrimSpace(item.Label)
		val := strings.TrimSpace(item.Value)
		if lbl == "" && val == "" {
			continue
		}
		out = append(out, DeviceCustomField{Label: lbl, Value: val})
	}
	return out
}

// DeviceGroup organizes managed phones for RBAC DataScope, proxy routing, and remote config scoping.
type DeviceGroup struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Code        string    `gorm:"size:64;uniqueIndex;not null" json:"code"`
	Name        string    `gorm:"size:100;not null" json:"name"`
	Description string    `gorm:"size:500" json:"description"`
	Color       string    `gorm:"size:32;default:'#1677ff'" json:"color"`
	SortOrder   int       `gorm:"default:0" json:"sortOrder"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`

	// Computed
	DeviceCount int64 `gorm:"-" json:"deviceCount,omitempty"`
}

// EnrollmentToken allows first-time Android Agent registration (exchanged for a unique per-device secret).
type EnrollmentToken struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	Name      string     `gorm:"size:100;not null" json:"name"`
	Token     string     `gorm:"size:128;uniqueIndex;not null" json:"token"`
	GroupID   uint       `gorm:"index;default:0" json:"groupId"`
	MaxUses   int        `gorm:"default:0" json:"maxUses"` // 0 = unlimited
	UsedCount int        `gorm:"default:0" json:"usedCount"`
	ExpiresAt *time.Time `json:"expiresAt"`
	Enabled   bool       `gorm:"default:true" json:"enabled"`
	Remark    string     `gorm:"size:500" json:"remark"`
	CreatedBy string     `gorm:"size:64" json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`

	GroupName string `gorm:"-" json:"groupName,omitempty"`
}

// Device represents a managed Android business phone.
type Device struct {
	ID                   uint       `gorm:"primaryKey" json:"id"`
	DeviceUUID           string     `gorm:"size:128;uniqueIndex;not null" json:"deviceUuid"`
	DeviceSecretHash     string     `gorm:"size:255" json:"-"`
	Name                 string     `gorm:"size:128" json:"name"`
	AssetCode            string     `gorm:"size:64;index" json:"assetCode"`
	GroupID              uint       `gorm:"index;default:0" json:"groupId"`
	Status               int        `gorm:"default:1;index" json:"status"` // 1=active, 0=init, -1=disabled
	IsPermanentlyDeleted bool       `gorm:"default:false" json:"isPermanentlyDeleted"`

	// Hardware & OS
	Manufacturer     string `gorm:"size:100" json:"manufacturer"`
	Brand            string `gorm:"size:100" json:"brand"`
	Model            string `gorm:"size:128;index" json:"model"`
	MarketName       string `gorm:"size:128" json:"marketName"`
	CpuModel         string `gorm:"size:128" json:"cpuModel"`
	CpuMarketName    string `gorm:"size:128" json:"cpuMarketName"`
	CpuAbi           string `gorm:"size:64" json:"cpuAbi"`
	AndroidVersion   string `gorm:"size:32" json:"androidVersion"`
	SdkInt           int    `json:"sdkInt"`
	OsName           string `gorm:"size:64;index" json:"osName"`
	OsVersion        string `gorm:"size:64" json:"osVersion"`
	OsBuild          string `gorm:"size:128" json:"osBuild"`
	TotalRamMB       int64  `json:"totalRamMb"`
	TotalStorageGB   int64  `json:"totalStorageGb"`
	ScreenResolution string `gorm:"size:64" json:"screenResolution"`

	// Hardware Identity
	IMEI         string `gorm:"size:64;index" json:"imei"`
	IMEI2        string `gorm:"size:64;index" json:"imei2"`
	MEID         string `gorm:"size:64" json:"meid"`
	SerialNumber string `gorm:"size:128;index" json:"serialNumber"`
	MacAddress   string `gorm:"size:64" json:"macAddress"`

	// SIM & Network
	PhoneNumber       string     `gorm:"size:64" json:"phoneNumber"`
	Carrier           string     `gorm:"size:100" json:"carrier"`
	SimOperator       string     `gorm:"size:64" json:"simOperator"`
	SimState          string     `gorm:"size:32" json:"simState"`
	SimSlotCount      int        `gorm:"default:2" json:"simSlotCount"`
	NetworkType       string     `gorm:"size:32" json:"networkType"`
	CellularReady     bool       `gorm:"default:false" json:"cellularReady"`
	WifiSsid          string     `gorm:"size:128" json:"wifiSsid"`
	LocalIP           string     `gorm:"size:64" json:"localIp"`
	PublicIP          string     `gorm:"size:64;index" json:"publicIp"`
	PublicIPLocation  string     `gorm:"size:255" json:"publicIpLocation"`
	PublicIPIsp       string     `gorm:"size:128" json:"publicIpIsp"`
	PublicIPRiskScore int        `json:"publicIpRiskScore"`
	PublicIPRiskLevel string     `gorm:"size:32" json:"publicIpRiskLevel"` // low | medium | high
	PublicIPCheckedAt *time.Time `json:"publicIpCheckedAt"`

	// Location
	Latitude          float64    `json:"latitude"`
	Longitude         float64    `json:"longitude"`
	LocationAddress   string     `gorm:"size:255" json:"locationAddress"`
	LocationUpdatedAt *time.Time `json:"locationUpdatedAt"`

	// Latest Telemetry
	BatteryLevel   int     `json:"batteryLevel"`
	IsCharging     bool    `json:"isCharging"`
	BatteryTemp    float64 `json:"batteryTemp"`
	MemoryUsedMB   int64   `json:"memoryUsedMb"`
	MemoryTotalMB  int64   `json:"memoryTotalMb"`
	StorageUsedGB  float64 `json:"storageUsedGb"`
	SignalStrength int     `json:"signalStrength"`
	ProxyRunning   bool    `json:"proxyRunning"`

	// Remote Control & Security Audit
	AdbdListening        bool   `json:"adbdListening"`
	AdbdPort             int    `gorm:"default:5555" json:"adbdPort"`
	AccessibilityEnabled bool   `json:"accessibilityEnabled"`
	ImeEnabled           bool   `gorm:"default:false" json:"imeEnabled"`
	ImeActive            bool   `gorm:"default:false" json:"imeActive"`
	ImeAutoSwitch        bool   `gorm:"default:false" json:"imeAutoSwitch"`
	VpnActive            *bool  `json:"vpnActive"`
	AdbEnabled           *bool  `json:"adbEnabled"`
	DevOptionsEnabled    *bool  `json:"devOptionsEnabled"`
	ScreenLockSecure     *bool  `json:"screenLockSecure"`
	RootLikely           *bool  `json:"rootLikely"`
	IsEnterpriseMode     bool   `gorm:"default:false;index" json:"isEnterpriseMode"`
	EnterprisePolicy     string `gorm:"type:text" json:"enterprisePolicy"` // JSON

	// Agent & OTA
	AgentVersionCode    int        `json:"agentVersionCode"`
	AgentVersionName    string     `gorm:"size:64" json:"agentVersionName"`
	AgentChannel        string     `gorm:"size:32;default:'stable'" json:"agentChannel"`
	HeartbeatIntervalMs int64      `gorm:"default:0" json:"heartbeatIntervalMs"`
	AppListHash         string     `gorm:"size:128" json:"appListHash"`
	AppCount            int        `json:"appCount"`
	AppsReportedAt      *time.Time `json:"appsReportedAt"`
	MonthlyQuotaMB    int64  `gorm:"default:0" json:"monthlyQuotaMb"`
	DailyQuotaMB      int64  `gorm:"default:0" json:"dailyQuotaMb"`
	QuotaBypassPeriod string `gorm:"size:16" json:"quotaBypassPeriod"`
	OwnerName         string `gorm:"size:100;index" json:"ownerName"`
	WechatAccount     string `gorm:"size:128;index" json:"wechatAccount"`
	CustomFields      string `gorm:"type:text" json:"customFields"`
	Tags              string `gorm:"size:500" json:"tags"`
	Remark            string `gorm:"size:500" json:"remark"`

	// MCMS V5 Asset Integration Snapshot
	McmsPhoneID       int        `gorm:"index" json:"mcmsPhoneId"`
	McmsAssetCode     string     `gorm:"size:64;index" json:"mcmsAssetCode"`
	McmsCustodianName string     `gorm:"size:100" json:"mcmsCustodianName"`
	McmsLocation      string     `gorm:"size:128" json:"mcmsLocation"`
	McmsAssetStatus   string     `gorm:"size:32;index" json:"mcmsAssetStatus"`
	McmsSyncedAt      *time.Time `json:"mcmsSyncedAt"`

	LastHeartbeatAt *time.Time `gorm:"index" json:"lastHeartbeatAt"`
	LastOnlineAt    *time.Time `json:"lastOnlineAt"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`

	// Live / Computed fields (not stored in DB)
	IsOnline                bool       `gorm:"-" json:"isOnline"`
	TunnelConnectedAt       *time.Time `gorm:"-" json:"tunnelConnectedAt,omitempty"`
	GroupName               string     `gorm:"-" json:"groupName,omitempty"`
	ProxyPort               int        `gorm:"-" json:"proxyPort,omitempty"`
	ProxyPortEnabled        bool       `gorm:"-" json:"proxyPortEnabled,omitempty"`
	TodayAgentBytes         int64      `gorm:"-" json:"todayAgentBytes"`
	TodayProxyBytes         int64      `gorm:"-" json:"todayProxyBytes"`
	TodayCellularBytes      int64      `gorm:"-" json:"todayCellularBytes"`
	MonthAgentBytes         int64      `gorm:"-" json:"monthAgentBytes"`
	MonthProxyBytes         int64      `gorm:"-" json:"monthProxyBytes"`
	MonthCellularBytes      int64      `gorm:"-" json:"monthCellularBytes"`
	EffectiveDailyQuotaMB   int64      `gorm:"-" json:"effectiveDailyQuotaMb"`
	EffectiveMonthlyQuotaMB int64      `gorm:"-" json:"effectiveMonthlyQuotaMb"`
	QuotaExceeded           bool       `gorm:"-" json:"quotaExceeded"`
	QuotaReason             string     `gorm:"-" json:"quotaReason,omitempty"`
	HasSnapshot             bool       `gorm:"-" json:"hasSnapshot"`
	SnapshotAt              *time.Time `gorm:"-" json:"snapshotAt,omitempty"`
}

// DeviceMarketName maps internal Android Build.MODEL values to human-readable market & CPU names.
type DeviceMarketName struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	ModelKey      string    `gorm:"size:128;uniqueIndex;not null" json:"modelKey"`
	MarketName    string    `gorm:"size:128" json:"marketName"`
	CpuMarketName string    `gorm:"size:128" json:"cpuMarketName"`
	Brand         string    `gorm:"size:64" json:"brand"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// DeviceStatusSnapshot stores historical device telemetry points.
type DeviceStatusSnapshot struct {
	ID             int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	DeviceID       uint      `gorm:"index:idx_status_dev_time;not null" json:"deviceId"`
	BatteryLevel   int       `json:"batteryLevel"`
	IsCharging     bool      `json:"isCharging"`
	BatteryTemp    float64   `json:"batteryTemp"`
	MemoryUsedMB   int64     `json:"memoryUsedMb"`
	MemoryTotalMB  int64     `json:"memoryTotalMb"`
	StorageUsedGB  float64   `json:"storageUsedGb"`
	NetworkType    string    `gorm:"size:32" json:"networkType"`
	CellularReady  bool      `json:"cellularReady"`
	SignalStrength int       `json:"signalStrength"`
	ProxyRunning   bool      `json:"proxyRunning"`
	ActiveStreams  int       `json:"activeStreams"`
	ReportTime     time.Time `gorm:"index:idx_status_dev_time;index" json:"reportTime"`
}

// DeviceTrafficDaily aggregates per-day traffic split between business proxy vs system overhead.
type DeviceTrafficDaily struct {
	ID               int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	DeviceID         uint      `gorm:"uniqueIndex:idx_traffic_dev_date;not null" json:"deviceId"`
	Date             string    `gorm:"size:10;uniqueIndex:idx_traffic_dev_date;index;not null" json:"date"` // YYYY-MM-DD
	MobileTxBytes    int64     `json:"mobileTxBytes"`
	MobileRxBytes    int64     `json:"mobileRxBytes"`
	WifiTxBytes      int64     `json:"wifiTxBytes"`
	WifiRxBytes      int64     `json:"wifiRxBytes"`
	ProxyTxBytes       int64     `json:"proxyTxBytes"`
	ProxyRxBytes       int64     `json:"proxyRxBytes"`
	AgentTxBytes       int64     `json:"agentTxBytes"`
	AgentRxBytes       int64     `json:"agentRxBytes"`
	AgentCellularBytes int64     `json:"agentCellularBytes"`
	ApkDownloadBytes   int64     `json:"apkDownloadBytes"`
	LogUploadBytes     int64     `json:"logUploadBytes"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// DeviceApp represents an installed app snapshot on a device.
type DeviceApp struct {
	ID               int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	DeviceID         uint      `gorm:"uniqueIndex:idx_dev_app_pkg;not null" json:"deviceId"`
	PackageName      string    `gorm:"size:191;uniqueIndex:idx_dev_app_pkg;not null" json:"packageName"`
	AppName          string    `gorm:"size:255" json:"appName"`
	VersionName      string    `gorm:"size:128" json:"versionName"`
	VersionCode      int64     `json:"versionCode"`
	IsSystem         bool      `json:"isSystem"`
	InstallerPackage string    `gorm:"size:191" json:"installerPackage"`
	FirstInstallTime int64     `json:"firstInstallTime"`
	LastUpdateTime   int64     `json:"lastUpdateTime"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// DeviceAppEvent records install/upgrade/downgrade/uninstall audit events.
type DeviceAppEvent struct {
	ID             int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	DeviceID       uint      `gorm:"index:idx_app_evt_dev_time;not null" json:"deviceId"`
	PackageName    string    `gorm:"size:191;not null" json:"packageName"`
	AppName        string    `gorm:"size:255" json:"appName"`
	EventType      string    `gorm:"size:32;not null" json:"eventType"` // installed | upgraded | downgraded | uninstalled
	OldVersionName string    `gorm:"size:128" json:"oldVersionName"`
	OldVersionCode int64     `json:"oldVersionCode"`
	NewVersionName string    `gorm:"size:128" json:"newVersionName"`
	NewVersionCode int64     `json:"newVersionCode"`
	EventTime      time.Time `gorm:"index:idx_app_evt_dev_time;index" json:"eventTime"`
}

// DeviceLog stores Agent diagnostic logs uploaded via tunnel or HTTP.
type DeviceLog struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	DeviceID   uint      `gorm:"index:idx_dev_log_time;not null" json:"deviceId"`
	Level      string    `gorm:"size:16;index" json:"level"` // DEBUG | INFO | WARN | ERROR
	Tag        string    `gorm:"size:64;index" json:"tag"`
	Message    string    `gorm:"type:text" json:"message"`
	LogTime    time.Time `gorm:"index:idx_dev_log_time;index" json:"logTime"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// AgentRemoteConfig holds global (GroupID=0) and group-override (>0) hot-pushed Agent config keys.
type AgentRemoteConfig struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	GroupID     uint      `gorm:"uniqueIndex:idx_remote_cfg_grp_key;default:0" json:"groupId"`
	CfgKey      string    `gorm:"size:128;uniqueIndex:idx_remote_cfg_grp_key;not null" json:"cfgKey"`
	Value       string    `gorm:"type:text" json:"value"`
	ValueType   string    `gorm:"size:32;default:'string'" json:"valueType"` // string | int | bool | json
	Description string    `gorm:"size:500" json:"description"`
	UpdatedAt   time.Time `json:"updatedAt"`
}
