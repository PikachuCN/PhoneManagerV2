package model

import "time"

// AlertRule defines an automated monitoring & notification rule.
type AlertRule struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	Name            string    `gorm:"size:128;not null" json:"name"`
	RuleType        string    `gorm:"size:64;index;not null" json:"ruleType"` // DeviceOffline | LowBattery | SimAbnormal | ProxyDown | TrafficExceeded
	GroupID         uint      `gorm:"default:0;index" json:"groupId"`         // 0 = all groups
	Threshold       float64   `json:"threshold"`
	CooldownMinutes int       `gorm:"default:30" json:"cooldownMinutes"`
	Channel         string    `gorm:"size:32;default:'webhook'" json:"channel"` // wecom | dingtalk | webhook | none
	WebhookURL      string    `gorm:"size:500" json:"webhookUrl"`
	WebhookSecret   string    `gorm:"size:255" json:"webhookSecret"`
	Enabled         bool      `gorm:"default:true;index" json:"enabled"`
	Description     string    `gorm:"size:500" json:"description"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`

	GroupName string `gorm:"-" json:"groupName,omitempty"`
}

// AlertHistory records triggered alert instances and webhook delivery outcomes.
type AlertHistory struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	RuleID         uint       `gorm:"index" json:"ruleId"`
	RuleName       string     `gorm:"size:128" json:"ruleName"`
	RuleType       string     `gorm:"size:64;index" json:"ruleType"`
	DeviceID       uint       `gorm:"index" json:"deviceId"`
	DeviceName     string     `gorm:"size:128" json:"deviceName"`
	GroupID        uint       `gorm:"index" json:"groupId"`
	Level          string     `gorm:"size:32" json:"level"` // warning | critical
	Message        string     `gorm:"type:text" json:"message"`
	NotifyStatus   string     `gorm:"size:32" json:"notifyStatus"` // sent | failed | skipped
	NotifyError    string     `gorm:"type:text" json:"notifyError"`
	Acknowledged   bool       `gorm:"default:false;index" json:"acknowledged"`
	AcknowledgedBy string     `gorm:"size:64" json:"acknowledgedBy"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt"`
	CreatedAt      time.Time  `gorm:"index" json:"createdAt"`
}

// OpenApiKey authenticates external callers (including MCMS V5) against /api/open/v1/*.
type OpenApiKey struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	Name        string     `gorm:"size:128;not null" json:"name"`
	AccessKeyID string     `gorm:"size:64;uniqueIndex;not null" json:"accessKeyId"`
	SecretHash  string     `gorm:"size:255;not null" json:"-"`
	Permissions string     `gorm:"type:text" json:"permissions"` // JSON string array
	Enabled     bool       `gorm:"default:true;index" json:"enabled"`
	ExpiresAt   *time.Time `json:"expiresAt"`
	CallCount   int64      `gorm:"default:0" json:"callCount"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	LastUsedIP  string     `gorm:"size:64" json:"lastUsedIp"`
	CreatedBy   string     `gorm:"size:64" json:"createdBy"`
	Remark      string     `gorm:"size:500" json:"remark"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`

	PermissionList []string `gorm:"-" json:"permissionList,omitempty"`
}

// OpenApiLog records external /api/open/v1/* invocations.
type OpenApiLog struct {
	ID          int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	AccessKeyID string    `gorm:"size:64;index" json:"accessKeyId"`
	KeyName     string    `gorm:"size:128" json:"keyName"`
	Method      string    `gorm:"size:16" json:"method"`
	Endpoint    string    `gorm:"size:255" json:"endpoint"`
	StatusCode  int       `json:"statusCode"`
	DurationMs  int64     `json:"durationMs"`
	ClientIP    string    `gorm:"size:64" json:"clientIp"`
	ErrorMsg    string    `gorm:"size:500" json:"errorMsg"`
	CreatedAt   time.Time `gorm:"index" json:"createdAt"`
}

// McmsSyncLog tracks asset synchronization runs with MCMS V5.
type McmsSyncLog struct {
	ID              int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	TriggerType     string    `gorm:"size:32" json:"triggerType"` // manual | scheduled
	TotalRemote     int       `json:"totalRemote"`
	MatchedCount    int       `json:"matchedCount"`
	UpdatedCount    int       `json:"updatedCount"`
	PushedBackCount int       `json:"pushedBackCount"`
	UnmatchedCount  int       `json:"unmatchedCount"`
	Status          string    `gorm:"size:32" json:"status"` // success | partial | failed
	Summary         string    `gorm:"type:text" json:"summary"`
	Details         string    `gorm:"type:text" json:"details"`
	DurationMs      int64     `json:"durationMs"`
	CreatedAt       time.Time `gorm:"index" json:"createdAt"`
}

// DeviceCommand tracks commands dispatched to an Agent (for offline queue + ack tracking).
type DeviceCommand struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	CommandID   string     `gorm:"size:64;uniqueIndex;not null" json:"commandId"`
	DeviceID    uint       `gorm:"index;not null" json:"deviceId"`
	CommandType string     `gorm:"size:64;not null" json:"commandType"`
	Payload     string     `gorm:"type:text" json:"payload"`
	Status      string     `gorm:"size:32;default:'pending';index" json:"status"` // pending | sent | acked | failed
	Result      string     `gorm:"type:text" json:"result"`
	CreatedBy   string     `gorm:"size:64" json:"createdBy"`
	SentAt      *time.Time `json:"sentAt"`
	AckedAt     *time.Time `json:"ackedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}
