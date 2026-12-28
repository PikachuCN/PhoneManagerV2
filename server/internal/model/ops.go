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

// DeviceRecording stores metadata for background on-device MP4 screen recordings uploaded to the server.
type DeviceRecording struct {
	ID                uint       `gorm:"primaryKey" json:"id"`
	RecordingUID      string     `gorm:"size:64;uniqueIndex;not null" json:"recordingUid"`
	DeviceID          uint       `gorm:"index:idx_rec_dev_time;not null" json:"deviceId"`
	GroupID           uint       `gorm:"index;default:0" json:"groupId"`
	Status            string     `gorm:"size:32;index;not null" json:"status"` // pending | recording | uploading | ready | failed
	TriggerSource     string     `gorm:"size:32;default:'console'" json:"triggerSource"`
	TargetDurationSec int        `json:"targetDurationSec"`
	DurationSec       int        `json:"durationSec"`
	Width             int        `json:"width"`
	Height            int        `json:"height"`
	BitrateKbps       int        `json:"bitrateKbps"`
	FileName          string     `gorm:"size:255" json:"fileName"`
	FilePath          string     `gorm:"size:500" json:"-"`
	FileSize          int64      `json:"fileSize"`
	Sha256            string     `gorm:"size:64" json:"sha256"`
	CloudObjectKey    string     `gorm:"size:500" json:"cloudObjectKey"`
	CloudSyncStatus   string     `gorm:"size:32" json:"cloudSyncStatus"` // "" | uploading | synced | failed
	CloudSyncError    string     `gorm:"size:500" json:"cloudSyncError"`
	CloudSyncedAt     *time.Time `json:"cloudSyncedAt"`
	ErrorMessage      string     `gorm:"size:500" json:"errorMessage"`
	CreatedBy         string     `gorm:"size:64" json:"createdBy"`
	StartedAt         time.Time  `json:"startedAt"`
	FinishedAt        *time.Time `json:"finishedAt"`
	CreatedAt         time.Time  `gorm:"index:idx_rec_dev_time;index" json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`
}
