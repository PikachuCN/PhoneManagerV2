package model

import "time"

// ApkRelease stores uploaded or GitHub-synced APK packages.
type ApkRelease struct {
	ID                uint      `gorm:"primaryKey" json:"id"`
	PackageName       string    `gorm:"size:191;index;not null" json:"packageName"`
	VersionCode       int       `gorm:"index;not null" json:"versionCode"`
	VersionName       string    `gorm:"size:64;not null" json:"versionName"`
	Channel           string    `gorm:"size:32;default:'stable';index" json:"channel"` // stable | beta
	Abi               string    `gorm:"size:32;default:'universal'" json:"abi"`
	FileName          string    `gorm:"size:255;not null" json:"fileName"`
	FilePath          string    `gorm:"size:500;not null" json:"-"`
	FileSize            int64      `json:"fileSize"`
	Sha256              string     `gorm:"size:64;index" json:"sha256"`
	UpstreamSha256      string     `gorm:"size:64;index" json:"upstreamSha256,omitempty"`
	MinSdk              int        `json:"minSdk"`
	SignatureChecksum   string     `gorm:"size:128" json:"signatureChecksum"`
	SignedByServer      bool       `gorm:"default:false" json:"signedByServer"`
	CloudObjectKey      string     `gorm:"size:500" json:"cloudObjectKey,omitempty"`
	CloudSyncStatus     string     `gorm:"size:32;default:'local'" json:"cloudSyncStatus"` // local | uploading | synced | failed | custom_url
	CloudSyncError      string     `gorm:"size:500" json:"cloudSyncError,omitempty"`
	CloudSyncedAt       *time.Time `json:"cloudSyncedAt,omitempty"`
	ExternalDownloadURL string     `gorm:"size:1000" json:"externalDownloadUrl,omitempty"`
	ReleaseNotes        string     `gorm:"type:text" json:"releaseNotes"`
	Source              string     `gorm:"size:32;default:'upload'" json:"source"` // upload | github | source_build
	SourceURL           string     `gorm:"size:500" json:"sourceUrl"`
	SourceCommit        string     `gorm:"size:64;index" json:"sourceCommit"`
	SourceBranch        string     `gorm:"size:64" json:"sourceBranch"`
	BuildTaskID         uint       `gorm:"index" json:"buildTaskId"`
	IsActive            bool       `gorm:"default:false;index" json:"isActive"`
	IsAgentPackage      bool       `gorm:"default:true;index" json:"isAgentPackage"`
	CreatedBy           string     `gorm:"size:64" json:"createdBy"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`

	// Computed API response fields (not persisted)
	SignatureMatched     bool   `gorm:"-" json:"signatureMatched"`
	EffectiveDownloadURL string `gorm:"-" json:"effectiveDownloadUrl,omitempty"`
	LocalDownloadURL     string `gorm:"-" json:"localDownloadUrl,omitempty"`
}

// AgentBuildTask records an Android Agent source-sync and compilation pipeline run.
type AgentBuildTask struct {
	ID               uint       `gorm:"primaryKey" json:"id"`
	TriggerType      string     `gorm:"size:32;index" json:"triggerType"` // manual | scheduled | webhook
	TriggerBy        string     `gorm:"size:64" json:"triggerBy"`
	Engine           string     `gorm:"size:32" json:"engine"` // local | github_actions
	Repo             string     `gorm:"size:191" json:"repo"`
	Branch           string     `gorm:"size:64" json:"branch"`
	CommitSHA        string     `gorm:"size:64;index" json:"commitSha"`
	CommitMessage    string     `gorm:"size:255" json:"commitMessage"`
	TargetChannel    string     `gorm:"size:32" json:"targetChannel"` // beta | stable
	VersionCode      int        `json:"versionCode"`
	VersionName      string     `gorm:"size:64" json:"versionName"`
	EmbedServerURL   string     `gorm:"size:255" json:"embedServerUrl"`
	Status           string     `gorm:"size:32;index" json:"status"` // pending|syncing|building|importing|success|failed|cancelled
	StageMessage     string     `gorm:"size:255" json:"stageMessage"`
	ReleaseID        uint       `gorm:"index" json:"releaseId"`
	AutoActivated    bool       `json:"autoActivated"`
	AutoUpgradeCount int        `json:"autoUpgradeCount"`
	CloudRunID       int64      `json:"cloudRunId"`
	CloudRunURL      string     `gorm:"size:500" json:"cloudRunUrl"`
	DurationMs       int64      `json:"durationMs"`
	LogText          string     `gorm:"type:text" json:"logText,omitempty"`
	ErrorMessage     string     `gorm:"size:500" json:"errorMessage"`
	StartedAt        *time.Time `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

// OtaTask tracks per-device APK upgrade or third-party app installation tasks.
type OtaTask struct {
	ID                uint       `gorm:"primaryKey" json:"id"`
	DeviceID          uint       `gorm:"index;not null" json:"deviceId"`
	ReleaseID         uint       `gorm:"index;not null" json:"releaseId"`
	PackageName       string     `gorm:"size:191" json:"packageName"`
	TargetVersionCode int        `json:"targetVersionCode"`
	TargetVersionName string     `gorm:"size:64" json:"targetVersionName"`
	IsAgentUpgrade    bool       `gorm:"default:true" json:"isAgentUpgrade"`
	InstallMode       string     `gorm:"size:32;default:'confirm'" json:"installMode"` // confirm | silent
	AllowMetered      bool       `gorm:"default:false" json:"allowMetered"`
	InstallApproved   bool       `gorm:"default:false" json:"installApproved"`
	Phase             string     `gorm:"size:32;default:'PENDING';index" json:"phase"` // PENDING|WAITING_WIFI|DOWNLOADING|DOWNLOADED|INSTALLING|INSTALLED|FAILED
	Status            int        `gorm:"default:0;index" json:"status"`                // 0=pending, 1=running, 2=success, 3=failed
	Progress          int        `json:"progress"`
	ErrorMessage      string     `gorm:"size:500" json:"errorMessage"`
	CommandID         string     `gorm:"size:64" json:"commandId"`
	DispatchedAt      *time.Time `json:"dispatchedAt"`
	CompletedAt       *time.Time `json:"completedAt"`
	CreatedBy         string     `gorm:"size:64" json:"createdBy"`
	CreatedAt         time.Time  `json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`

	DeviceName string `gorm:"-" json:"deviceName,omitempty"`
	DeviceUUID string `gorm:"-" json:"deviceUuid,omitempty"`
}

// WallpaperAsset stores uploaded wallpaper images for remote push.
type WallpaperAsset struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"size:128;not null" json:"name"`
	FileName  string    `gorm:"size:255;not null" json:"fileName"`
	FilePath  string    `gorm:"size:500;not null" json:"-"`
	FileSize  int64     `json:"fileSize"`
	Sha256    string    `gorm:"size:64" json:"sha256"`
	MimeType  string    `gorm:"size:64" json:"mimeType"`
	CreatedBy string    `gorm:"size:64" json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

// WallpaperTask records wallpaper dispatch operations per device.
type WallpaperTask struct {
	ID           uint       `gorm:"primaryKey" json:"id"`
	AssetID      uint       `gorm:"index;not null" json:"assetId"`
	DeviceID     uint       `gorm:"index;not null" json:"deviceId"`
	Target       string     `gorm:"size:32;default:'both'" json:"target"` // both | home | lock
	Status       string     `gorm:"size:32;default:'pending'" json:"status"`
	ErrorMessage string     `gorm:"size:500" json:"errorMessage"`
	DispatchedAt *time.Time `json:"dispatchedAt"`
	CompletedAt  *time.Time `json:"completedAt"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}
