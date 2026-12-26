package ota

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

const AgentPackageName = "com.mcms.phonemanager.agent"

// Service orchestrates APK release storage, GitHub sync, OTA upgrade pushing,
// install approval, and phase reconciliation.
type Service struct {
	db             *gorm.DB
	hub            *tunnel.Hub
	apkDir         string
	defaultRepo    string
	defaultToken   string
	defaultAPIBase string
}

func NewService(db *gorm.DB, hub *tunnel.Hub, apkDir string) *Service {
	_ = os.MkdirAll(apkDir, 0o755)
	return &Service{
		db:             db,
		hub:            hub,
		apkDir:         apkDir,
		defaultRepo:    DefaultGitHubRepo,
		defaultAPIBase: DefaultGitHubAPIBase,
	}
}

// SetGitHubDefaults configures fallback GitHub repository credentials from server config.yaml / PM_GITHUB_*.
func (s *Service) SetGitHubDefaults(repo, token, apiBase string) {
	if strings.TrimSpace(repo) != "" {
		s.defaultRepo = strings.TrimSpace(repo)
	}
	if strings.TrimSpace(token) != "" {
		s.defaultToken = strings.TrimSpace(token)
	}
	if strings.TrimSpace(apiBase) != "" {
		s.defaultAPIBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	}
}

func sanitizeFileName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	replacer := strings.NewReplacer(" ", "_", "/", "_", "\\", "_", "..", "_")
	out := replacer.Replace(base)
	if out == "" || out == "." {
		out = fmt.Sprintf("release-%d.apk", time.Now().UnixNano())
	}
	return out
}

// SaveUploadedAPK writes an uploaded APK stream to disk, parses binary AndroidManifest.xml + SHA-256,
// falling back to form metadata if the uploaded APK uses an unusual manifest encoding.
func (s *Service) SaveUploadedAPK(fileName string, r io.Reader, channel, fallbackPkg, fallbackVerName string, fallbackVerCode int, releaseNotes, sigChecksum, operator string) (*model.ApkRelease, error) {
	if channel == "" {
		channel = "stable"
	}
	tmpPath := filepath.Join(s.apkDir, fmt.Sprintf("upload-%d-%s", time.Now().UnixNano(), sanitizeFileName(fileName)))
	f, err := os.Create(tmpPath)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	meta, parseErr := ParseAPKFile(tmpPath)
	pkg := fallbackPkg
	verCode := fallbackVerCode
	verName := fallbackVerName
	abi := "universal"
	minSdk := 26
	if parseErr == nil && meta != nil {
		pkg = meta.PackageName
		verCode = meta.VersionCode
		verName = meta.VersionName
		abi = meta.Abi
		minSdk = meta.MinSdk
	}

	if pkg == "" || verCode <= 0 || verName == "" {
		_ = os.Remove(tmpPath)
		if parseErr != nil {
			return nil, fmt.Errorf("APK Manifest 解析失败 (%v) 且未提供完整版本号信息", parseErr)
		}
		return nil, errors.New("缺少包名或版本号信息")
	}

	finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", pkg, verName, verCode, sum[:8])
	finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
	if err := os.Rename(tmpPath, finalPath); err != nil {
		finalPath = tmpPath
	}

	rel := &model.ApkRelease{
		PackageName:       pkg,
		VersionCode:       verCode,
		VersionName:       verName,
		Channel:           channel,
		Abi:               abi,
		FileName:          fileName,
		FilePath:          finalPath,
		FileSize:          n,
		Sha256:            sum,
		MinSdk:            minSdk,
		SignatureChecksum: strings.TrimSpace(sigChecksum),
		ReleaseNotes:      releaseNotes,
		Source:            "upload",
		IsActive:          false,
		IsAgentPackage:    pkg == AgentPackageName,
		CreatedBy:         operator,
	}
	if err := s.db.Create(rel).Error; err != nil {
		_ = os.Remove(finalPath)
		return nil, err
	}
	return rel, nil
}

// ActivateRelease marks a release active for its (packageName, channel, abi) tuple without auto-pushing downloads.
func (s *Service) ActivateRelease(releaseID uint) (*model.ApkRelease, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return nil, err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.ApkRelease{}).
			Where("package_name = ? AND channel = ? AND abi = ? AND id <> ?", rel.PackageName, rel.Channel, rel.Abi, rel.ID).
			Update("is_active", false).Error; err != nil {
			return err
		}
		rel.IsActive = true
		return tx.Model(&rel).Update("is_active", true).Error
	})
	if err != nil {
		return nil, err
	}
	return &rel, nil
}

// PickActiveRelease selects the active Agent release matching channel and ABI (with universal fallback).
func (s *Service) PickActiveRelease(channel, abi string) (*model.ApkRelease, error) {
	if channel == "" {
		channel = "stable"
	}
	var rel model.ApkRelease
	if abi != "" && abi != "universal" {
		if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ? AND abi = ?", true, true, channel, abi).
			Order("version_code DESC").First(&rel).Error; err == nil {
			return &rel, nil
		}
	}
	if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ? AND abi = ?", true, true, channel, "universal").
		Order("version_code DESC").First(&rel).Error; err == nil {
		return &rel, nil
	}
	if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ?", true, true, channel).
		Order("version_code DESC").First(&rel).Error; err == nil {
		return &rel, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// PushUpgradeRequest defines parameters for pushing an APK release to target devices.
type PushUpgradeRequest struct {
	ReleaseID    uint   `json:"releaseId"`
	DeviceIDs    []uint `json:"deviceIds"`
	GroupID      uint   `json:"groupId"`
	InstallMode  string `json:"installMode"`  // confirm | silent
	AllowMetered bool   `json:"allowMetered"`
	DryRun       bool   `json:"dryRun"`
}

// PushUpgradeResult returns dry-run preview or created/dispatched tasks.
type PushUpgradeResult struct {
	Release       model.ApkRelease `json:"release"`
	TargetCount   int              `json:"targetCount"`
	SkippedCount  int              `json:"skippedCount"`
	DispatchedNow int              `json:"dispatchedNow"`
	Tasks         []model.OtaTask  `json:"tasks,omitempty"`
	Preview       []map[string]any `json:"preview,omitempty"`
}

// PushUpgrade enqueues OTA tasks for matching devices (scoped by caller's RBAC DataScope) and
// immediately pushes install_apk commands to currently online devices via Smux Control RPC.
func (s *Service) PushUpgrade(req PushUpgradeRequest, scope auth.DataScope, operator, baseURL string) (*PushUpgradeResult, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, req.ReleaseID).Error; err != nil {
		return nil, errors.New("APK 版本不存在")
	}
	if req.InstallMode != "silent" {
		req.InstallMode = "confirm"
	}

	q := s.db.Model(&model.Device{}).Where("status >= 0")
	q = auth.ApplyDeviceScope(q, scope, "group_id")
	if len(req.DeviceIDs) > 0 {
		q = q.Where("id IN ?", req.DeviceIDs)
	} else if req.GroupID > 0 {
		q = q.Where("group_id = ?", req.GroupID)
	}

	var devices []model.Device
	if err := q.Find(&devices).Error; err != nil {
		return nil, err
	}

	res := &PushUpgradeResult{Release: rel}
	for _, dev := range devices {
		skipReason := ""
		if rel.IsAgentPackage && dev.AgentVersionCode >= rel.VersionCode {
			skipReason = fmt.Sprintf("已是最新版本 (%d >= %d)", dev.AgentVersionCode, rel.VersionCode)
		}
		if req.DryRun {
			res.Preview = append(res.Preview, map[string]any{
				"deviceId":           dev.ID,
				"deviceName":         dev.Name,
				"currentVersionCode": dev.AgentVersionCode,
				"currentVersionName": dev.AgentVersionName,
				"isOnline":           s.hub.IsOnline(dev.DeviceUUID),
				"willPush":           skipReason == "",
				"skipReason":         skipReason,
			})
			if skipReason == "" {
				res.TargetCount++
			} else {
				res.SkippedCount++
			}
			continue
		}

		if skipReason != "" {
			res.SkippedCount++
			continue
		}

		cmdID := "ota-" + auth.RandomHex(8)
		task := model.OtaTask{
			DeviceID:          dev.ID,
			ReleaseID:         rel.ID,
			PackageName:       rel.PackageName,
			TargetVersionCode: rel.VersionCode,
			TargetVersionName: rel.VersionName,
			IsAgentUpgrade:    rel.IsAgentPackage,
			InstallMode:       req.InstallMode,
			AllowMetered:      req.AllowMetered,
			InstallApproved:   req.InstallMode == "silent",
			Phase:             "PENDING",
			Status:            0,
			CommandID:         cmdID,
			CreatedBy:         operator,
		}
		if err := s.db.Create(&task).Error; err != nil {
			continue
		}
		res.TargetCount++

		if s.dispatchTaskIfOnline(&dev, &rel, &task, baseURL) {
			res.DispatchedNow++
		}
		task.DeviceName = dev.Name
		task.DeviceUUID = dev.DeviceUUID
		res.Tasks = append(res.Tasks, task)
	}
	return res, nil
}

// ApproveInstall marks downloaded/pending tasks as approved and immediately notifies online devices
// to install from local verified cache with zero re-download.
func (s *Service) ApproveInstall(taskIDs []uint, scope auth.DataScope, baseURL string) (int, int, error) {
	if len(taskIDs) == 0 {
		return 0, 0, errors.New("未选择任务")
	}
	var tasks []model.OtaTask
	if err := s.db.Where("id IN ?", taskIDs).Find(&tasks).Error; err != nil {
		return 0, 0, err
	}
	approvedCount := 0
	pushedNow := 0
	for i := range tasks {
		t := &tasks[i]
		dev, ok := auth.CanAccessDevice(s.db, scope, t.DeviceID)
		if !ok {
			continue
		}
		var rel model.ApkRelease
		if err := s.db.First(&rel, t.ReleaseID).Error; err != nil {
			continue
		}
		t.InstallApproved = true
		t.Status = 0
		if t.CommandID == "" {
			t.CommandID = "ota-approve-" + auth.RandomHex(8)
		}
		_ = s.db.Model(t).Updates(map[string]any{
			"install_approved": true,
			"status":           0,
			"command_id":       t.CommandID,
		}).Error
		approvedCount++
		if s.dispatchTaskIfOnline(dev, &rel, t, baseURL) {
			pushedNow++
		}
	}
	return approvedCount, pushedNow, nil
}

func (s *Service) dispatchTaskIfOnline(dev *model.Device, rel *model.ApkRelease, task *model.OtaTask, baseURL string) bool {
	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		return false
	}
	dlPath := fmt.Sprintf("/api/v1/agent/apk-download/%d", rel.ID)
	if baseURL != "" {
		dlPath = strings.TrimRight(baseURL, "/") + dlPath
	}
	payload := map[string]any{
		"taskId":         task.ID,
		"releaseId":      rel.ID,
		"packageName":    rel.PackageName,
		"versionCode":    rel.VersionCode,
		"versionName":    rel.VersionName,
		"sha256":         rel.Sha256,
		"fileSize":       rel.FileSize,
		"downloadUrl":    dlPath,
		"isAgentUpgrade": task.IsAgentUpgrade,
		"installMode":    task.InstallMode,
		"allowMetered":   task.AllowMetered,
		"approved":       task.InstallApproved,
	}
	err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgCommand, task.CommandID, map[string]any{
		"commandId":   task.CommandID,
		"commandType": "install_apk",
		"payload":     payload,
	})
	if err != nil {
		return false
	}
	now := time.Now().UTC()
	task.DispatchedAt = &now
	task.Status = 1
	_ = s.db.Model(task).Updates(map[string]any{
		"dispatched_at": now,
		"status":        1,
	}).Error
	return true
}

// PendingCommandPayload returns an install_apk command payload for any undispatched OTA task for deviceID.
func (s *Service) PendingCommandsForDevice(deviceID uint, baseURL string) []map[string]any {
	var tasks []model.OtaTask
	s.db.Where("device_id = ? AND status = 0", deviceID).Order("id ASC").Limit(5).Find(&tasks)
	if len(tasks) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tasks))
	now := time.Now().UTC()
	for _, t := range tasks {
		var rel model.ApkRelease
		if err := s.db.First(&rel, t.ReleaseID).Error; err != nil {
			continue
		}
		dlPath := fmt.Sprintf("/api/v1/agent/apk-download/%d", rel.ID)
		if baseURL != "" {
			dlPath = strings.TrimRight(baseURL, "/") + dlPath
		}
		out = append(out, map[string]any{
			"commandId":   t.CommandID,
			"commandType": "install_apk",
			"payload": map[string]any{
				"taskId":         t.ID,
				"releaseId":      rel.ID,
				"packageName":    rel.PackageName,
				"versionCode":    rel.VersionCode,
				"versionName":    rel.VersionName,
				"sha256":         rel.Sha256,
				"fileSize":       rel.FileSize,
				"downloadUrl":    dlPath,
				"isAgentUpgrade": t.IsAgentUpgrade,
				"installMode":    t.InstallMode,
				"allowMetered":   t.AllowMetered,
				"approved":       t.InstallApproved,
			},
		})
		_ = s.db.Model(&model.OtaTask{}).Where("id = ?", t.ID).Updates(map[string]any{
			"status":        1,
			"dispatched_at": now,
		}).Error
	}
	return out
}

// ReconcilePhaseFromHeartbeat updates OtaTask state based on Agent's pendingApk heartbeat report.
func (s *Service) ReconcilePhaseFromHeartbeat(deviceID uint, taskID uint, phase string, progress int, errMsg string, reportedVersionCode int) {
	if taskID > 0 {
		var task model.OtaTask
		if err := s.db.Where("id = ? AND device_id = ?", taskID, deviceID).First(&task).Error; err == nil {
			updates := map[string]any{
				"phase":    strings.ToUpper(phase),
				"progress": progress,
			}
			if errMsg != "" {
				updates["error_message"] = errMsg
			}
			now := time.Now().UTC()
			switch strings.ToUpper(phase) {
			case "INSTALLED":
				updates["status"] = 2
				updates["progress"] = 100
				updates["completed_at"] = now
			case "FAILED":
				updates["status"] = 3
				updates["completed_at"] = now
			default:
				updates["status"] = 1
			}
			_ = s.db.Model(&task).Updates(updates).Error

			// 3-strike consecutive failure circuit breaker -> switch device to "manual" channel
			if strings.EqualFold(phase, "FAILED") && task.IsAgentUpgrade {
				cfg := s.getAutomationConfigRaw()
				if s.consecutiveFailedCount(deviceID, task.TargetVersionCode) >= cfg.MaxConsecutiveFailures {
					s.tripManualCircuitBreaker(deviceID, task.TargetVersionCode, errMsg)
				}
			}
		}
	}

	// Auto-complete any active Agent upgrade task if the phone now reports >= targetVersionCode
	if reportedVersionCode > 0 {
		now := time.Now().UTC()
		_ = s.db.Model(&model.OtaTask{}).
			Where("device_id = ? AND is_agent_upgrade = ? AND status IN (0, 1) AND target_version_code <= ?", deviceID, true, reportedVersionCode).
			Updates(map[string]any{
				"phase":        "INSTALLED",
				"status":       2,
				"progress":     100,
				"completed_at": now,
			}).Error
	}
}
