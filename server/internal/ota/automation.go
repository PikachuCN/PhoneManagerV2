package ota

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm/clause"
)

const (
	DefaultGitHubRepo       = "PikachuCN/PhoneManagerV2"
	DefaultGitHubAPIBase    = "https://api.github.com"
	settingKeyOtaAutomation = "ota.automation.config"
)

// AutomationConfig controls scheduled GitHub Release APK polling, automatic activation,
// fleet-wide automatic OTA upgrade pushing, and 3-strike failure circuit breaking.
type AutomationConfig struct {
	GitHubRepo              string     `json:"githubRepo"`
	GitHubAPIBase           string     `json:"githubApiBase"`
	GitHubToken             string     `json:"githubToken,omitempty"`
	HasGitHubToken          bool       `json:"hasGithubToken"`
	ClearToken              bool       `json:"clearToken,omitempty"`
	AutoSyncEnabled         bool       `json:"autoSyncEnabled"`
	SyncIntervalMinutes     int        `json:"syncIntervalMinutes"`
	SyncIncludePrerelease   bool       `json:"syncIncludePrerelease"`
	AutoActivateOnSync      bool       `json:"autoActivateOnSync"`
	AutoUpgradeEnabled      bool       `json:"autoUpgradeEnabled"`
	AutoUpgradeChannels     []string   `json:"autoUpgradeChannels"`
	AutoUpgradeGroupIDs     []uint     `json:"autoUpgradeGroupIds"`
	AutoUpgradeMode         string     `json:"autoUpgradeMode"` // silent | confirm
	AutoUpgradeAllowMetered bool       `json:"autoUpgradeAllowMetered"`
	MaxConsecutiveFailures  int        `json:"maxConsecutiveFailures"`
	LastSyncAt              *time.Time `json:"lastSyncAt,omitempty"`
	LastSyncTag             string     `json:"lastSyncTag"`
	LastSyncStatus          string     `json:"lastSyncStatus"` // "" | ok | no_release | error
	LastSyncMessage         string     `json:"lastSyncMessage"`
}

// DefaultAutomationConfig returns the out-of-the-box automation policy bound to PikachuCN/PhoneManagerV2.
func DefaultAutomationConfig(defaultRepo, defaultToken, defaultAPIBase string) AutomationConfig {
	repo := strings.TrimSpace(defaultRepo)
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	apiBase := strings.TrimRight(strings.TrimSpace(defaultAPIBase), "/")
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}
	return AutomationConfig{
		GitHubRepo:              repo,
		GitHubAPIBase:           apiBase,
		GitHubToken:             strings.TrimSpace(defaultToken),
		HasGitHubToken:          strings.TrimSpace(defaultToken) != "",
		AutoSyncEnabled:         true,
		SyncIntervalMinutes:     30,
		SyncIncludePrerelease:   true,
		AutoActivateOnSync:      true,
		AutoUpgradeEnabled:      true,
		AutoUpgradeChannels:     []string{"stable", "beta"},
		AutoUpgradeGroupIDs:     []uint{},
		AutoUpgradeMode:         "silent",
		AutoUpgradeAllowMetered: false,
		MaxConsecutiveFailures:  3,
	}
}

// getAutomationConfigRaw loads the unmasked AutomationConfig including GitHubToken.
func (s *Service) getAutomationConfigRaw() AutomationConfig {
	cfg := DefaultAutomationConfig(s.defaultRepo, s.defaultToken, s.defaultAPIBase)
	var setting model.SystemSetting
	if err := s.db.Where(model.SystemSetting{Key: settingKeyOtaAutomation}).First(&setting).Error; err == nil && setting.Value != "" {
		_ = json.Unmarshal([]byte(setting.Value), &cfg)
	}
	if strings.TrimSpace(cfg.GitHubRepo) == "" {
		cfg.GitHubRepo = DefaultGitHubRepo
	}
	if strings.TrimSpace(cfg.GitHubAPIBase) == "" {
		cfg.GitHubAPIBase = DefaultGitHubAPIBase
	}
	if cfg.SyncIntervalMinutes < 5 {
		cfg.SyncIntervalMinutes = 5
	}
	if cfg.SyncIntervalMinutes > 1440 {
		cfg.SyncIntervalMinutes = 1440
	}
	if len(cfg.AutoUpgradeChannels) == 0 {
		cfg.AutoUpgradeChannels = []string{"stable", "beta"}
	}
	if cfg.AutoUpgradeGroupIDs == nil {
		cfg.AutoUpgradeGroupIDs = []uint{}
	}
	if cfg.AutoUpgradeMode != "confirm" && cfg.AutoUpgradeMode != "silent" {
		cfg.AutoUpgradeMode = "silent"
	}
	if cfg.MaxConsecutiveFailures <= 0 {
		cfg.MaxConsecutiveFailures = 3
	}
	cfg.HasGitHubToken = strings.TrimSpace(cfg.GitHubToken) != ""
	cfg.ClearToken = false
	return cfg
}

// GetAutomationConfig returns the persisted AutomationConfig with GitHubToken masked for API responses.
func (s *Service) GetAutomationConfig() AutomationConfig {
	cfg := s.getAutomationConfigRaw()
	cfg.HasGitHubToken = strings.TrimSpace(cfg.GitHubToken) != ""
	cfg.GitHubToken = ""
	return cfg
}

// SaveAutomationConfig persists user edits to AutomationConfig (preserving existing token when omitted).
func (s *Service) SaveAutomationConfig(incoming AutomationConfig) (AutomationConfig, error) {
	existing := s.getAutomationConfigRaw()

	if incoming.ClearToken {
		incoming.GitHubToken = ""
	} else if strings.TrimSpace(incoming.GitHubToken) == "" || incoming.GitHubToken == "********" {
		incoming.GitHubToken = existing.GitHubToken
	} else {
		incoming.GitHubToken = strings.TrimSpace(incoming.GitHubToken)
	}
	incoming.ClearToken = false

	if strings.TrimSpace(incoming.GitHubRepo) == "" {
		incoming.GitHubRepo = DefaultGitHubRepo
	} else {
		incoming.GitHubRepo = strings.TrimSpace(incoming.GitHubRepo)
	}
	if strings.TrimSpace(incoming.GitHubAPIBase) == "" {
		incoming.GitHubAPIBase = existing.GitHubAPIBase
	} else {
		incoming.GitHubAPIBase = strings.TrimRight(strings.TrimSpace(incoming.GitHubAPIBase), "/")
	}
	if incoming.SyncIntervalMinutes < 5 {
		incoming.SyncIntervalMinutes = 5
	}
	if incoming.SyncIntervalMinutes > 1440 {
		incoming.SyncIntervalMinutes = 1440
	}
	if incoming.AutoUpgradeChannels == nil {
		incoming.AutoUpgradeChannels = existing.AutoUpgradeChannels
	}
	if incoming.AutoUpgradeGroupIDs == nil {
		incoming.AutoUpgradeGroupIDs = []uint{}
	}
	if incoming.AutoUpgradeMode != "confirm" && incoming.AutoUpgradeMode != "silent" {
		incoming.AutoUpgradeMode = "silent"
	}
	if incoming.MaxConsecutiveFailures <= 0 {
		incoming.MaxConsecutiveFailures = 3
	}

	// Preserve sync status fields
	incoming.LastSyncAt = existing.LastSyncAt
	incoming.LastSyncTag = existing.LastSyncTag
	incoming.LastSyncStatus = existing.LastSyncStatus
	incoming.LastSyncMessage = existing.LastSyncMessage
	incoming.HasGitHubToken = incoming.GitHubToken != ""

	if err := s.persistAutomationConfig(incoming); err != nil {
		return s.GetAutomationConfig(), err
	}
	return s.GetAutomationConfig(), nil
}

func (s *Service) persistAutomationConfig(cfg AutomationConfig) error {
	cfg.HasGitHubToken = strings.TrimSpace(cfg.GitHubToken) != ""
	cfg.ClearToken = false
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	setting := model.SystemSetting{
		Key:         settingKeyOtaAutomation,
		Value:       string(raw),
		Description: "GitHub Release 自动同步与全网自动 OTA 升级策略",
		UpdatedAt:   time.Now().UTC(),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&setting).Error
}

func (s *Service) updateLastSyncStatus(tag, status, message string) {
	cfg := s.getAutomationConfigRaw()
	now := time.Now().UTC()
	cfg.LastSyncAt = &now
	if tag != "" {
		cfg.LastSyncTag = tag
	}
	cfg.LastSyncStatus = status
	cfg.LastSyncMessage = message
	_ = s.persistAutomationConfig(cfg)
}

func channelIncluded(channels []string, ch string) bool {
	if ch == "" {
		ch = "stable"
	}
	if strings.EqualFold(ch, "manual") {
		return false
	}
	for _, item := range channels {
		if strings.EqualFold(strings.TrimSpace(item), ch) {
			return true
		}
	}
	return false
}

func groupIncluded(groupIDs []uint, gid uint) bool {
	if len(groupIDs) == 0 {
		return true
	}
	for _, id := range groupIDs {
		if id == gid {
			return true
		}
	}
	return false
}

// consecutiveFailedCount counts consecutive FAILED Agent upgrade tasks for deviceID targeting targetVersionCode
// since the most recent successful INSTALLED task.
func (s *Service) consecutiveFailedCount(deviceID uint, targetVersionCode int) int {
	var recent []model.OtaTask
	q := s.db.Where("device_id = ? AND is_agent_upgrade = ? AND status IN (2, 3)", deviceID, true)
	if targetVersionCode > 0 {
		q = q.Where("target_version_code = ?", targetVersionCode)
	}
	q.Order("id DESC").Limit(10).Find(&recent)
	count := 0
	for _, t := range recent {
		if t.Status == 3 {
			count++
		} else {
			break
		}
	}
	return count
}

func (s *Service) tripManualCircuitBreaker(deviceID uint, targetVersionCode int, reason string) {
	res := s.db.Model(&model.Device{}).
		Where("id = ? AND agent_channel <> ?", deviceID, "manual").
		Update("agent_channel", "manual")
	if res.RowsAffected > 0 {
		_ = s.db.Create(&model.SysAuditLog{
			UserID:     0,
			Username:   "auto-ota",
			Action:     "ota_circuit_breaker",
			Resource:   "devices",
			ResourceID: fmt.Sprintf("%d", deviceID),
			Method:     "AUTO",
			Path:       "/internal/ota/circuit-breaker",
			StatusCode: 200,
			Detail:     fmt.Sprintf("targetVersionCode=%d consecutive failures tripped agentChannel=manual: %s", targetVersionCode, reason),
			CreatedAt:  time.Now().UTC(),
		}).Error
	}
}

// TriggerAutoUpgradeForRelease idempotently creates and dispatches OTA upgrade tasks for eligible devices
// matching rel.Channel and AutomationConfig when AutoUpgradeEnabled is true.
func (s *Service) TriggerAutoUpgradeForRelease(rel *model.ApkRelease, baseURL string) (created int, dispatched int) {
	if rel == nil || !rel.IsAgentPackage || !rel.IsActive {
		return 0, 0
	}
	cfg := s.getAutomationConfigRaw()
	if !cfg.AutoUpgradeEnabled || !channelIncluded(cfg.AutoUpgradeChannels, rel.Channel) {
		return 0, 0
	}

	q := s.db.Where("status >= 0 AND agent_channel = ? AND agent_version_code > 0 AND agent_version_code < ?", rel.Channel, rel.VersionCode)
	if len(cfg.AutoUpgradeGroupIDs) > 0 {
		q = q.Where("group_id IN ?", cfg.AutoUpgradeGroupIDs)
	}
	var devices []model.Device
	if err := q.Find(&devices).Error; err != nil {
		return 0, 0
	}

	for i := range devices {
		dev := &devices[i]
		task, ok := s.enqueueAutoUpgradeTask(dev, rel, &cfg)
		if !ok {
			continue
		}
		created++
		if s.dispatchTaskIfOnline(dev, rel, task, baseURL) {
			dispatched++
		}
	}
	return created, dispatched
}

// EnsureAutoUpgradeForDevice checks on heartbeat whether dev requires an automatic OTA upgrade
// to its channel's active release, idempotently enqueuing an OtaTask (Status=0 for immediate heartbeat_ack pickup).
func (s *Service) EnsureAutoUpgradeForDevice(dev *model.Device, baseURL string) bool {
	if s == nil || dev == nil || dev.Status < 0 || dev.AgentVersionCode <= 0 {
		return false
	}
	ch := strings.TrimSpace(dev.AgentChannel)
	if ch == "" {
		ch = "stable"
	}
	if strings.EqualFold(ch, "manual") {
		return false
	}

	cfg := s.getAutomationConfigRaw()
	if !cfg.AutoUpgradeEnabled || !channelIncluded(cfg.AutoUpgradeChannels, ch) || !groupIncluded(cfg.AutoUpgradeGroupIDs, dev.GroupID) {
		return false
	}

	rel, err := s.PickActiveRelease(ch, dev.CpuAbi)
	if err != nil || rel == nil || rel.VersionCode <= dev.AgentVersionCode {
		return false
	}

	_, ok := s.enqueueAutoUpgradeTask(dev, rel, &cfg)
	_ = baseURL
	return ok
}

func (s *Service) enqueueAutoUpgradeTask(dev *model.Device, rel *model.ApkRelease, cfg *AutomationConfig) (*model.OtaTask, bool) {
	// 1. Check 3-strike consecutive failure circuit breaker
	if s.consecutiveFailedCount(dev.ID, rel.VersionCode) >= cfg.MaxConsecutiveFailures {
		s.tripManualCircuitBreaker(dev.ID, rel.VersionCode, "reached maxConsecutiveFailures")
		dev.AgentChannel = "manual"
		return nil, false
	}

	// 2. Idempotency guard: skip if any pending, running, or succeeded task already exists for this releaseId
	var existingCount int64
	s.db.Model(&model.OtaTask{}).
		Where("device_id = ? AND release_id = ? AND status IN (0, 1, 2)", dev.ID, rel.ID).
		Count(&existingCount)
	if existingCount > 0 {
		return nil, false
	}

	mode := cfg.AutoUpgradeMode
	if mode != "confirm" {
		mode = "silent"
	}
	cmdID := "auto-ota-" + auth.RandomHex(8)
	task := &model.OtaTask{
		DeviceID:          dev.ID,
		ReleaseID:         rel.ID,
		PackageName:       rel.PackageName,
		TargetVersionCode: rel.VersionCode,
		TargetVersionName: rel.VersionName,
		IsAgentUpgrade:    true,
		InstallMode:       mode,
		AllowMetered:      cfg.AutoUpgradeAllowMetered,
		InstallApproved:   mode == "silent",
		Phase:             "PENDING",
		Status:            0,
		CommandID:         cmdID,
		CreatedBy:         "auto-ota",
	}
	if err := s.db.Create(task).Error; err != nil {
		return nil, false
	}
	return task, true
}
