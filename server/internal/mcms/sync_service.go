package mcms

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const settingKeyMcmsConfig = "mcms.config"

// SyncService manages MCMS V5 integration configuration, connectivity tests, and IMEI/SN reconciliation.
type SyncService struct {
	db *gorm.DB
}

func NewSyncService(db *gorm.DB) *SyncService {
	return &SyncService{db: db}
}

// GetConfig loads the persisted MCMS V5 configuration from SystemSetting.
func (s *SyncService) GetConfig() Config {
	cfg := Config{
		Enabled:             false,
		SyncIntervalMinutes: 30,
		AutoBindAssetCode:   true,
	}
	var setting model.SystemSetting
	if err := s.db.Where(model.SystemSetting{Key: settingKeyMcmsConfig}).First(&setting).Error; err == nil && setting.Value != "" {
		_ = json.Unmarshal([]byte(setting.Value), &cfg)
	}
	if cfg.SyncIntervalMinutes <= 0 {
		cfg.SyncIntervalMinutes = 30
	}
	return cfg
}

// SaveConfig persists MCMS V5 configuration into SystemSetting.
// If secretKey is empty or masked ("***"), keeps the existing saved secretKey.
func (s *SyncService) SaveConfig(cfg Config) error {
	existing := s.GetConfig()
	if strings.TrimSpace(cfg.SecretKey) == "" || cfg.SecretKey == "********" {
		cfg.SecretKey = existing.SecretKey
	}
	if cfg.SyncIntervalMinutes <= 0 {
		cfg.SyncIntervalMinutes = 30
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	setting := model.SystemSetting{
		Key:         settingKeyMcmsConfig,
		Value:       string(raw),
		Description: "MCMS V5 数字资产系统对接配置",
		UpdatedAt:   time.Now().UTC(),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&setting).Error
}

// TestConnection tests connectivity using the supplied override config (or saved config).
func (s *SyncService) TestConnection(ctx context.Context, override *Config) (int, error) {
	cfg := s.GetConfig()
	if override != nil {
		if override.BaseURL != "" {
			cfg.BaseURL = override.BaseURL
		}
		if override.AccessKey != "" {
			cfg.AccessKey = override.AccessKey
		}
		if override.SecretKey != "" && override.SecretKey != "********" {
			cfg.SecretKey = override.SecretKey
		}
	}
	return NewClient(cfg).TestConnection(ctx)
}

func normID(v string) string {
	return strings.ToUpper(strings.TrimSpace(v))
}

// SyncNow executes an end-to-end MCMS V5 asset reconciliation run and persists a McmsSyncLog entry.
func (s *SyncService) SyncNow(ctx context.Context, triggerType string) (*model.McmsSyncLog, error) {
	if triggerType == "" {
		triggerType = "manual"
	}
	start := time.Now()
	cfg := s.GetConfig()

	logEntry := &model.McmsSyncLog{
		TriggerType: triggerType,
		Status:      "success",
		CreatedAt:   time.Now().UTC(),
	}

	if strings.TrimSpace(cfg.BaseURL) == "" {
		logEntry.Status = "failed"
		logEntry.Summary = "MCMS V5 接口地址未配置"
		logEntry.DurationMs = time.Since(start).Milliseconds()
		_ = s.db.Create(logEntry).Error
		return logEntry, fmt.Errorf("%s", logEntry.Summary)
	}

	client := NewClient(cfg)
	remotePhones, err := client.ListPhones(ctx)
	if err != nil {
		logEntry.Status = "failed"
		logEntry.Summary = "拉取 MCMS 手机台账失败: " + err.Error()
		logEntry.DurationMs = time.Since(start).Milliseconds()
		_ = s.db.Create(logEntry).Error
		return logEntry, err
	}
	logEntry.TotalRemote = len(remotePhones)

	// Index remote MCMS phones by IMEI, IMEI2, SerialNumber, and Code
	byIMEI := make(map[string]PhoneDTO, len(remotePhones)*2)
	bySN := make(map[string]PhoneDTO, len(remotePhones))
	byCode := make(map[string]PhoneDTO, len(remotePhones))
	for _, p := range remotePhones {
		if k := normID(p.IMEI); k != "" {
			byIMEI[k] = p
		}
		if k := normID(p.IMEI2); k != "" {
			byIMEI[k] = p
		}
		if k := normID(p.SerialNumber); k != "" {
			bySN[k] = p
		}
		if k := normID(p.Code); k != "" {
			byCode[k] = p
		}
	}

	var devices []model.Device
	s.db.Where("status >= 0").Find(&devices)

	now := time.Now().UTC()
	var detailLines []string

	for _, dev := range devices {
		var matched *PhoneDTO
		matchBy := ""

		if k := normID(dev.IMEI); k != "" {
			if p, ok := byIMEI[k]; ok {
				matched = &p
				matchBy = "IMEI"
			}
		}
		if matched == nil {
			if k := normID(dev.IMEI2); k != "" {
				if p, ok := byIMEI[k]; ok {
					matched = &p
					matchBy = "IMEI2"
				}
			}
		}
		if matched == nil {
			if k := normID(dev.SerialNumber); k != "" {
				if p, ok := bySN[k]; ok {
					matched = &p
					matchBy = "SN"
				}
			}
		}
		if matched == nil {
			if k := normID(dev.AssetCode); k != "" {
				if p, ok := byCode[k]; ok {
					matched = &p
					matchBy = "AssetCode"
				}
			}
		}

		if matched == nil {
			logEntry.UnmatchedCount++
			continue
		}

		logEntry.MatchedCount++
		updates := map[string]any{
			"mcms_phone_id":       matched.ID,
			"mcms_asset_code":     matched.Code,
			"mcms_custodian_name": matched.CustodianEmployeeName,
			"mcms_location":       matched.Location,
			"mcms_asset_status":   matched.DeviceStatus,
			"mcms_synced_at":      now,
		}
		if cfg.AutoBindAssetCode && dev.AssetCode == "" && matched.Code != "" {
			updates["asset_code"] = matched.Code
		}
		if err := s.db.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(updates).Error; err == nil {
			logEntry.UpdatedCount++
			detailLines = append(detailLines, fmt.Sprintf("Device#%d(%s) <=[%s]=> %s (%s / %s)",
				dev.ID, dev.DeviceUUID, matchBy, matched.Code, matched.CustodianEmployeeName, matched.DeviceStatus))
		}

		// Optional hardware pushback when MCMS record lacks brand/model/storage/IMEI2
		if cfg.PushBackHardware {
			patch := make(map[string]any)
			if matched.Brand == "" && dev.Brand != "" {
				patch["brand"] = dev.Brand
			}
			if matched.Model == "" && dev.Model != "" {
				patch["model"] = dev.Model
			}
			if matched.Storage == "" && dev.TotalStorageGB > 0 {
				patch["storage"] = fmt.Sprintf("%dG", dev.TotalStorageGB)
			}
			if matched.IMEI2 == "" && dev.IMEI2 != "" {
				patch["imei2"] = dev.IMEI2
			}
			if matched.SerialNumber == "" && dev.SerialNumber != "" {
				patch["serialNumber"] = dev.SerialNumber
			}
			if len(patch) > 0 {
				if err := client.UpdatePhoneHardware(ctx, matched.ID, patch); err == nil {
					logEntry.PushedBackCount++
				} else {
					logEntry.Status = "partial"
					detailLines = append(detailLines, fmt.Sprintf("PushBack failed for %s: %v", matched.Code, err))
				}
			}
		}
	}

	logEntry.DurationMs = time.Since(start).Milliseconds()
	logEntry.Summary = fmt.Sprintf("远端台账 %d 条，匹配 %d 台，更新 %d 台，回补硬件 %d 台，未匹配 %d 台",
		logEntry.TotalRemote, logEntry.MatchedCount, logEntry.UpdatedCount, logEntry.PushedBackCount, logEntry.UnmatchedCount)
	logEntry.Details = strings.Join(detailLines, "\n")

	_ = s.db.Create(logEntry).Error
	return logEntry, nil
}
