package worker

import (
	"context"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"gorm.io/gorm"
)

// PurgeStats reports rows deleted during a single-device or global retention purge.
type PurgeStats struct {
	StatusSnapshots int64 `json:"statusSnapshots"`
	DeviceLogs      int64 `json:"deviceLogs"`
	AppEvents       int64 `json:"appEvents"`
	ProxyLogs       int64 `json:"proxyLogs"`
	AlertHistories  int64 `json:"alertHistories"`
	AuditLogs       int64 `json:"auditLogs"`
	OpenApiLogs     int64 `json:"openApiLogs"`
	Recordings      int64 `json:"recordings"`
}

// deleteRecordingsWithFiles removes local .mp4 files on disk first and then deletes matching DeviceRecording rows.
func deleteRecordingsWithFiles(db *gorm.DB, query *gorm.DB) int64 {
	var totalDeleted int64
	for {
		var batch []model.DeviceRecording
		if err := query.Session(&gorm.Session{}).
			Select("id", "file_path").
			Order("id ASC").
			Limit(200).
			Find(&batch).Error; err != nil || len(batch) == 0 {
			break
		}
		ids := make([]uint, 0, len(batch))
		for _, rec := range batch {
			if p := strings.TrimSpace(rec.FilePath); p != "" {
				_ = os.Remove(p)
			}
			ids = append(ids, rec.ID)
		}
		res := db.Where("id IN ?", ids).Delete(&model.DeviceRecording{})
		totalDeleted += res.RowsAffected
		if res.RowsAffected == 0 || len(batch) < 200 {
			break
		}
	}
	return totalDeleted
}

// PurgeDeviceData deletes historical telemetry/logs/recordings for one device older than retentionDays (0 = all history).
func PurgeDeviceData(db *gorm.DB, deviceID uint, retentionDays int) (*PurgeStats, error) {
	stats := &PurgeStats{}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)

	qSnap := db.Where("device_id = ?", deviceID)
	qLog := db.Where("device_id = ?", deviceID)
	qAppEv := db.Where("device_id = ?", deviceID)
	qProxy := db.Where("device_id = ?", deviceID)
	qAlert := db.Where("device_id = ?", deviceID)
	qRec := db.Model(&model.DeviceRecording{}).Where("device_id = ?", deviceID)

	if retentionDays > 0 {
		qSnap = qSnap.Where("report_time < ?", cutoff)
		qLog = qLog.Where("log_time < ?", cutoff)
		qAppEv = qAppEv.Where("event_time < ?", cutoff)
		qProxy = qProxy.Where("created_at < ?", cutoff)
		qAlert = qAlert.Where("created_at < ?", cutoff)
		qRec = qRec.Where("created_at < ?", cutoff)
	}

	stats.StatusSnapshots = qSnap.Delete(&model.DeviceStatusSnapshot{}).RowsAffected
	stats.DeviceLogs = qLog.Delete(&model.DeviceLog{}).RowsAffected
	stats.AppEvents = qAppEv.Delete(&model.DeviceAppEvent{}).RowsAffected
	stats.ProxyLogs = qProxy.Delete(&model.ProxyAccessLog{}).RowsAffected
	stats.AlertHistories = qAlert.Delete(&model.AlertHistory{}).RowsAffected
	stats.Recordings = deleteRecordingsWithFiles(db, qRec)
	return stats, nil
}

// PurgeGlobalData deletes historical rows older than retentionDays across all log/time-series/recording tables.
func PurgeGlobalData(db *gorm.DB, retentionDays int) (*PurgeStats, error) {
	stats := &PurgeStats{}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)

	if retentionDays > 0 {
		stats.StatusSnapshots = db.Where("report_time < ?", cutoff).Delete(&model.DeviceStatusSnapshot{}).RowsAffected
		stats.DeviceLogs = db.Where("log_time < ?", cutoff).Delete(&model.DeviceLog{}).RowsAffected
		stats.AppEvents = db.Where("event_time < ?", cutoff).Delete(&model.DeviceAppEvent{}).RowsAffected
		stats.ProxyLogs = db.Where("created_at < ?", cutoff).Delete(&model.ProxyAccessLog{}).RowsAffected
		stats.AlertHistories = db.Where("created_at < ?", cutoff).Delete(&model.AlertHistory{}).RowsAffected
		stats.AuditLogs = db.Where("created_at < ?", cutoff).Delete(&model.SysAuditLog{}).RowsAffected
		stats.OpenApiLogs = db.Where("created_at < ?", cutoff).Delete(&model.OpenApiLog{}).RowsAffected
		stats.Recordings = deleteRecordingsWithFiles(db, db.Model(&model.DeviceRecording{}).Where("created_at < ?", cutoff))
	} else {
		stats.StatusSnapshots = db.Where("1 = 1").Delete(&model.DeviceStatusSnapshot{}).RowsAffected
		stats.DeviceLogs = db.Where("1 = 1").Delete(&model.DeviceLog{}).RowsAffected
		stats.AppEvents = db.Where("1 = 1").Delete(&model.DeviceAppEvent{}).RowsAffected
		stats.ProxyLogs = db.Where("1 = 1").Delete(&model.ProxyAccessLog{}).RowsAffected
		stats.AlertHistories = db.Where("1 = 1").Delete(&model.AlertHistory{}).RowsAffected
		stats.AuditLogs = db.Where("1 = 1").Delete(&model.SysAuditLog{}).RowsAffected
		stats.OpenApiLogs = db.Where("1 = 1").Delete(&model.OpenApiLog{}).RowsAffected
		stats.Recordings = deleteRecordingsWithFiles(db, db.Model(&model.DeviceRecording{}).Where("1 = 1"))
	}
	return stats, nil
}

// RunRetentionCleanup executes scheduled batched cleanup according to RetentionConfig
// and returns per-table deleted row counts.
func RunRetentionCleanup(db *gorm.DB, cfg config.RetentionConfig) *PurgeStats {
	stats := &PurgeStats{}
	now := time.Now().UTC()
	if cfg.StatusHistoryDays > 0 {
		stats.StatusSnapshots = db.Where("report_time < ?", now.AddDate(0, 0, -cfg.StatusHistoryDays)).Delete(&model.DeviceStatusSnapshot{}).RowsAffected
	}
	if cfg.DeviceLogDays > 0 {
		stats.DeviceLogs = db.Where("log_time < ?", now.AddDate(0, 0, -cfg.DeviceLogDays)).Delete(&model.DeviceLog{}).RowsAffected
	}
	if cfg.ProxyLogDays > 0 {
		stats.ProxyLogs = db.Where("created_at < ?", now.AddDate(0, 0, -cfg.ProxyLogDays)).Delete(&model.ProxyAccessLog{}).RowsAffected
	}
	if cfg.OpenApiLogDays > 0 {
		stats.OpenApiLogs = db.Where("created_at < ?", now.AddDate(0, 0, -cfg.OpenApiLogDays)).Delete(&model.OpenApiLog{}).RowsAffected
	}
	if cfg.AuditLogDays > 0 {
		stats.AuditLogs = db.Where("created_at < ?", now.AddDate(0, 0, -cfg.AuditLogDays)).Delete(&model.SysAuditLog{}).RowsAffected
	}
	if cfg.RecordingDays > 0 {
		stats.Recordings = deleteRecordingsWithFiles(db, db.Model(&model.DeviceRecording{}).Where("created_at < ?", now.AddDate(0, 0, -cfg.RecordingDays)))
	}
	if cfg.AlertHistoryDays > 0 {
		stats.AlertHistories = db.Where("created_at < ?", now.AddDate(0, 0, -cfg.AlertHistoryDays)).Delete(&model.AlertHistory{}).RowsAffected
	}
	if cfg.AppEventDays > 0 {
		stats.AppEvents = db.Where("event_time < ?", now.AddDate(0, 0, -cfg.AppEventDays)).Delete(&model.DeviceAppEvent{}).RowsAffected
	}
	return stats
}

// Scheduler coordinates all background goroutines (alerts, geocoder, IP intel, retention, MCMS sync).
type Scheduler struct {
	db                *gorm.DB
	cfg               *config.Config
	alerts            *AlertEvaluator
	geocoder          *Geocoder
	ipIntel           *IPIntelService
	mcmsSvc           *mcms.SyncService
	otaSvc            *ota.Service
	mu                sync.RWMutex
	externalURL       string
	retentionProvider func() (config.RetentionConfig, bool)
	cancel            context.CancelFunc
}

func NewScheduler(db *gorm.DB, cfg *config.Config, alerts *AlertEvaluator, geocoder *Geocoder, ipIntel *IPIntelService, mcmsSvc *mcms.SyncService) *Scheduler {
	return &Scheduler{
		db:       db,
		cfg:      cfg,
		alerts:   alerts,
		geocoder: geocoder,
		ipIntel:  ipIntel,
		mcmsSvc:  mcmsSvc,
	}
}

// SetOtaService wires scheduled GitHub Release polling & auto-OTA synchronization.
func (s *Scheduler) SetOtaService(otaSvc *ota.Service, externalURL string) {
	s.otaSvc = otaSvc
	s.SetExternalURL(externalURL)
}

// SetExternalURL safely hot-updates the server external URL used by scheduled OTA/source-build jobs.
func (s *Scheduler) SetExternalURL(externalURL string) {
	s.mu.Lock()
	s.externalURL = strings.TrimRight(strings.TrimSpace(externalURL), "/")
	s.mu.Unlock()
}

func (s *Scheduler) getExternalURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.externalURL
}

// SetRetentionProvider registers a dynamic provider returning the effective RetentionConfig and auto-cleanup flag.
func (s *Scheduler) SetRetentionProvider(fn func() (config.RetentionConfig, bool)) {
	s.mu.Lock()
	s.retentionProvider = fn
	s.mu.Unlock()
}

func (s *Scheduler) currentRetentionConfig() (config.RetentionConfig, bool) {
	s.mu.RLock()
	fn := s.retentionProvider
	s.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	if s.cfg != nil {
		return s.cfg.Retention, true
	}
	return config.RetentionConfig{}, false
}

func (s *Scheduler) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	if s.geocoder != nil {
		go s.geocoder.Run(ctx)
	}
	if s.ipIntel != nil {
		go s.ipIntel.Run(ctx)
	}

	// Alert evaluator loop (every 60s)
	if s.alerts != nil {
		go func() {
			ticker := time.NewTicker(60 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					s.alerts.EvaluateAll(ctx)
				}
			}
		}()
	}

	// Retention cleanup loop (every 6 hours)
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if retCfg, enabled := s.currentRetentionConfig(); enabled {
					RunRetentionCleanup(s.db, retCfg)
				}
			}
		}
	}()

	// Scheduled MCMS V5 asset sync loop (checks every 1m whether interval elapsed)
	if s.mcmsSvc != nil {
		go func() {
			var lastRun time.Time
			ticker := time.NewTicker(1 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					mcmsCfg := s.mcmsSvc.GetConfig()
					if !mcmsCfg.Enabled || mcmsCfg.BaseURL == "" {
						continue
					}
					interval := time.Duration(mcmsCfg.SyncIntervalMinutes) * time.Minute
					if interval < 5*time.Minute {
						interval = 5 * time.Minute
					}
					if lastRun.IsZero() || time.Since(lastRun) >= interval {
						lastRun = time.Now()
						if _, err := s.mcmsSvc.SyncNow(ctx, "scheduled"); err != nil {
							log.Printf("[mcms] scheduled sync error: %v", err)
						}
					}
				}
			}
		}()
	}
	// Scheduled GitHub Release Auto-OTA sync loop (initial check 10s after boot + periodic SyncIntervalMinutes)
	if s.otaSvc != nil {
		go func() {
			var lastRun time.Time
			runSync := func() {
				autoCfg := s.otaSvc.GetAutomationConfig()
				if !autoCfg.AutoSyncEnabled || autoCfg.GitHubRepo == "" {
					return
				}
				lastRun = time.Now()
				syncCtx, cancelSync := context.WithTimeout(ctx, 90*time.Second)
				defer cancelSync()
				if _, err := s.otaSvc.SyncFromGitHubAuto(syncCtx, "auto-ota", s.getExternalURL()); err != nil {
					log.Printf("[auto-ota] scheduled github sync notice: %v", err)
				}
			}

			bootTimer := time.NewTimer(10 * time.Second)
			defer bootTimer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-bootTimer.C:
				runSync()
			}

			ticker := time.NewTicker(1 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					autoCfg := s.otaSvc.GetAutomationConfig()
					if !autoCfg.AutoSyncEnabled || autoCfg.GitHubRepo == "" {
						continue
					}
					interval := time.Duration(autoCfg.SyncIntervalMinutes) * time.Minute
					if interval < 5*time.Minute {
						interval = 5 * time.Minute
					}
					if lastRun.IsZero() || time.Since(lastRun) >= interval {
						runSync()
					}
				}
			}
		}()

		// Scheduled Android Agent Source Auto-Build polling loop
		go func() {
			var lastPoll time.Time
			ticker := time.NewTicker(1 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					sbCfg := s.otaSvc.GetSourceBuildConfig()
					if !sbCfg.Enabled || sbCfg.Repo == "" {
						continue
					}
					interval := time.Duration(sbCfg.PollIntervalMinutes) * time.Minute
					if interval < 5*time.Minute {
						interval = 5 * time.Minute
					}
					if lastPoll.IsZero() || time.Since(lastPoll) >= interval {
						lastPoll = time.Now()
						pollCtx, cancelPoll := context.WithTimeout(ctx, 30*time.Second)
						if _, err := s.otaSvc.PollSourceBuild(pollCtx, s.getExternalURL()); err != nil {
							log.Printf("[source-build] scheduled poll notice: %v", err)
						}
						cancelPoll()
					}
				}
			}
		}()
	}
}

func (s *Scheduler) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
}
