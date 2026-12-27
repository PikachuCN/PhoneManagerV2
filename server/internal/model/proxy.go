package model

import "time"

// ProxyAccount represents an external SOCKS5 consumer credential on the unified smart routing port.
type ProxyAccount struct {
	ID                  uint       `gorm:"primaryKey" json:"id"`
	Username            string     `gorm:"size:64;uniqueIndex;not null" json:"username"`
	Password            string     `gorm:"size:128;not null" json:"password"`
	Enabled             bool       `gorm:"default:true;index" json:"enabled"`
	IPWhitelist         string     `gorm:"type:text" json:"ipWhitelist"` // comma/newline-separated IPs or CIDRs
	GroupIDs            string     `gorm:"type:text" json:"groupIds"`    // JSON array of allowed DeviceGroup IDs; empty = all
	NetworkPolicy       string     `gorm:"size:32;default:'cellular_strict'" json:"networkPolicy"`
	MaxConcurrency      int        `gorm:"default:100" json:"maxConcurrency"`
	DailyTrafficQuotaMB int64      `gorm:"default:0" json:"dailyTrafficQuotaMb"` // 0 = unlimited
	TotalTxBytes        int64      `json:"totalTxBytes"`
	TotalRxBytes        int64      `json:"totalRxBytes"`
	ExpiresAt           *time.Time `json:"expiresAt"`
	Remark              string     `gorm:"size:500" json:"remark"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`

	ActiveConns int64 `gorm:"-" json:"activeConns"`
}

// DeviceProxyPort maps a dedicated TCP port on the server directly to a specific phone's 4G exit.
type DeviceProxyPort struct {
	ID               uint       `gorm:"primaryKey" json:"id"`
	DeviceID         uint       `gorm:"uniqueIndex;not null" json:"deviceId"`
	Port             int        `gorm:"uniqueIndex;not null" json:"port"`
	Enabled          bool       `gorm:"default:true;index" json:"enabled"`
	AuthRequired     bool       `gorm:"default:true" json:"authRequired"`
	AuthMode         string     `gorm:"size:32;default:'inherit'" json:"authMode"` // inherit | lan_no_auth | unified_auth | custom_auth | no_auth | random_per_port
	Username         string     `gorm:"size:64" json:"username"`
	Password         string     `gorm:"size:128" json:"password"`
	IPWhitelist      string     `gorm:"type:text" json:"ipWhitelist"`
	NetworkPolicy    string     `gorm:"size:32;default:'cellular_strict'" json:"networkPolicy"`
	TotalTxBytes     int64      `json:"totalTxBytes"`
	TotalRxBytes     int64      `json:"totalRxBytes"`
	LastExitIP       string     `gorm:"size:64" json:"lastExitIp"`
	LastExitLocation string     `gorm:"size:255" json:"lastExitLocation"`
	LastExitIsp      string     `gorm:"size:128" json:"lastExitIsp"`
	LastLatencyMs    int64      `json:"lastLatencyMs"`
	LastTestStatus   string     `gorm:"size:32" json:"lastTestStatus"`
	LastTestError    string     `gorm:"size:255" json:"lastTestError"`
	LastTestedAt     *time.Time `json:"lastTestedAt"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`

	// Live / Computed fields
	HasPort                bool     `gorm:"-" json:"hasPort"`
	EffectiveAuthMode      string   `gorm:"-" json:"effectiveAuthMode,omitempty"`
	EffectiveUsername      string   `gorm:"-" json:"effectiveUsername,omitempty"`
	EffectivePassword      string   `gorm:"-" json:"effectivePassword,omitempty"`
	EffectiveIPWhitelist   string   `gorm:"-" json:"effectiveIpWhitelist,omitempty"`
	Protocols              []string `gorm:"-" json:"protocols,omitempty"`
	DeviceName             string   `gorm:"-" json:"deviceName,omitempty"`
	DeviceUUID             string   `gorm:"-" json:"deviceUuid,omitempty"`
	AssetCode              string   `gorm:"-" json:"assetCode,omitempty"`
	GroupID                uint     `gorm:"-" json:"groupId,omitempty"`
	GroupName              string   `gorm:"-" json:"groupName,omitempty"`
	IsOnline               bool     `gorm:"-" json:"isOnline"`
	CellularReady          bool     `gorm:"-" json:"cellularReady"`
	Carrier                string   `gorm:"-" json:"carrier,omitempty"`
	SimOperator            string   `gorm:"-" json:"simOperator,omitempty"`
	NetworkType            string   `gorm:"-" json:"networkType,omitempty"`
	DevicePublicIP         string   `gorm:"-" json:"devicePublicIp,omitempty"`
	DevicePublicIPLocation string   `gorm:"-" json:"devicePublicIpLocation,omitempty"`
	DevicePublicIPIsp      string   `gorm:"-" json:"devicePublicIpIsp,omitempty"`
	Listening              bool     `gorm:"-" json:"listening"`
	ActiveConns            int64    `gorm:"-" json:"activeConns"`
}

// ProxyAccessLog audits SOCKS5 and HTTP/HTTPS proxy connection relays.
type ProxyAccessLog struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	AccountID  uint      `gorm:"index" json:"accountId"`
	Username   string    `gorm:"size:64" json:"username"`
	DeviceID   uint      `gorm:"index" json:"deviceId"`
	Port       int       `json:"port"`
	Protocol   string    `gorm:"size:16;default:'socks5';index" json:"protocol"` // socks5 | http | https_connect
	ClientIP   string    `gorm:"size:64" json:"clientIp"`
	TargetHost string    `gorm:"size:255" json:"targetHost"`
	TargetPort int       `json:"targetPort"`
	Status     string    `gorm:"size:32" json:"status"` // ok | auth_failed | dial_failed | rejected
	ErrorMsg   string    `gorm:"size:255" json:"errorMsg"`
	TxBytes    int64     `json:"txBytes"`
	RxBytes    int64     `json:"rxBytes"`
	DurationMs int64     `json:"durationMs"`
	CreatedAt  time.Time `gorm:"index" json:"createdAt"`

	// Computed fields populated on read
	DeviceName string `gorm:"-" json:"deviceName,omitempty"`
	AssetCode  string `gorm:"-" json:"assetCode,omitempty"`
}
