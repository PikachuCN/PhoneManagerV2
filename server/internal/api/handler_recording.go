package api

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
)

const (
	maxRecordingUploadBytes = 60 << 20 // 60 MiB hard upload cap (50 MiB target + multipart overhead)
	stalePendingTimeout     = 90 * time.Second
	staleRecordingGrace     = 120 * time.Second
	staleUploadingTimeout   = 5 * time.Minute
)

var safeRecordingUIDRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// AgentRecordStatusPayload matches Control RPC "record_status" and HTTP POST /api/v1/agent/recordings/status.
type AgentRecordStatusPayload struct {
	RecordingUID      string `json:"recordingUid"`
	Status            string `json:"status"` // recording | uploading | ready | failed
	DurationSec       int    `json:"durationSec"`
	TargetDurationSec int    `json:"targetDurationSec"`
	FileSize          int64  `json:"fileSize"`
	Width             int    `json:"width"`
	Height            int    `json:"height"`
	BitrateKbps       int    `json:"bitrateKbps"`
	Error             string `json:"error"`
}

func (s *Server) recordingsDir() string {
	dataDir := "./data"
	if s.cfg != nil && strings.TrimSpace(s.cfg.Server.DataDir) != "" {
		dataDir = s.cfg.Server.DataDir
	}
	return filepath.Join(dataDir, "recordings")
}

// isPathWithinDir prevents path traversal when serving or deleting recording files from disk.
func isPathWithinDir(baseDir, targetPath string) bool {
	if strings.TrimSpace(baseDir) == "" || strings.TrimSpace(targetPath) == "" {
		return false
	}
	absBase, err1 := filepath.Abs(baseDir)
	absTarget, err2 := filepath.Abs(targetPath)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func sanitizeRecordingUID(uid string) string {
	cleaned := safeRecordingUIDRe.ReplaceAllString(strings.TrimSpace(uid), "_")
	cleaned = strings.Trim(cleaned, "_-")
	if cleaned == "" {
		cleaned = "rec_" + auth.RandomHex(6)
	}
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}

func sanitizeRecordingDownloadName(fileName, recordingUID string) string {
	base := filepath.Base(strings.TrimSpace(fileName))
	base = strings.ReplaceAll(base, `"`, "")
	base = strings.ReplaceAll(base, "\r", "")
	base = strings.ReplaceAll(base, "\n", "")
	if base == "" || base == "." || base == "/" || base == `\` {
		base = sanitizeRecordingUID(recordingUID) + ".mp4"
	}
	if !strings.HasSuffix(strings.ToLower(base), ".mp4") {
		base += ".mp4"
	}
	return base
}

// validateMP4Header verifies the ISO Base Media File Format "ftyp" box signature at bytes [4:8].
func validateMP4Header(head []byte) bool {
	if len(head) < 12 {
		return false
	}
	if string(head[4:8]) != "ftyp" {
		return false
	}
	boxSize := binary.BigEndian.Uint32(head[0:4])
	return boxSize == 1 || boxSize >= 12
}

func (s *Server) resolveProjectionAutoConfirm(groupID uint) bool {
	if s.cfgCache != nil {
		snap := s.cfgCache.Snapshot(groupID)
		if raw, ok := snap.Values["projection.autoConfirm"]; ok {
			switch strings.ToLower(strings.TrimSpace(raw)) {
			case "false", "0", "no":
				return false
			case "true", "1", "yes":
				return true
			}
		}
		return true
	}
	if s.db != nil {
		var rows []model.AgentRemoteConfig
		if groupID > 0 {
			s.db.Where("cfg_key = ? AND group_id IN ?", "projection.autoConfirm", []uint{0, groupID}).
				Order("group_id ASC").Find(&rows)
		} else {
			s.db.Where("cfg_key = ? AND group_id = 0", "projection.autoConfirm").Find(&rows)
		}
		val := true
		for _, r := range rows {
			switch strings.ToLower(strings.TrimSpace(r.Value)) {
			case "false", "0", "no":
				val = false
			case "true", "1", "yes":
				val = true
			}
		}
		return val
	}
	return true
}

// reapStaleRecordings marks hung pending/recording/uploading records as failed so a crashed device
// never permanently blocks future recordings.
func (s *Server) reapStaleRecordings(deviceID uint) {
	var actives []model.DeviceRecording
	if err := s.db.Where("device_id = ? AND status IN ?", deviceID, []string{"pending", "recording", "uploading"}).
		Find(&actives).Error; err != nil || len(actives) == 0 {
		return
	}
	now := time.Now().UTC()
	for _, rec := range actives {
		var reason string
		switch rec.Status {
		case "pending":
			ref := rec.CreatedAt
			if ref.IsZero() {
				ref = rec.StartedAt
			}
			if now.Sub(ref) > stalePendingTimeout {
				reason = "设备未响应录屏启动指令（已超时）"
			}
		case "recording":
			target := rec.TargetDurationSec
			if target <= 0 {
				target = 60
			}
			ref := rec.StartedAt
			if ref.IsZero() {
				ref = rec.CreatedAt
			}
			if now.Sub(ref) > time.Duration(target)*time.Second+staleRecordingGrace {
				reason = "手机后台录屏超时未完成"
			}
		case "uploading":
			ref := rec.UpdatedAt
			if ref.IsZero() {
				ref = rec.StartedAt
			}
			if now.Sub(ref) > staleUploadingTimeout {
				reason = "录屏文件回传超时"
			}
		}
		if reason != "" {
			_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(map[string]any{
				"status":        "failed",
				"error_message": reason,
				"finished_at":   now,
				"updated_at":    now,
			}).Error
		}
	}
}

// ApplyAgentRecordStatus updates DeviceRecording state from either Control RPC record_status or HTTP status fallback.
func (s *Server) ApplyAgentRecordStatus(deviceID uint, deviceUUID string, raw json.RawMessage, broadcast bool) (*model.DeviceRecording, error) {
	var req AgentRecordStatusPayload
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("解析录屏状态失败: %w", err)
	}
	req.RecordingUID = strings.TrimSpace(req.RecordingUID)
	req.Status = strings.ToLower(strings.TrimSpace(req.Status))
	if req.RecordingUID == "" {
		return nil, errors.New("缺少 recordingUid")
	}
	switch req.Status {
	case "recording", "uploading", "ready", "failed":
	default:
		return nil, fmt.Errorf("无效的录屏状态: %s", req.Status)
	}

	var rec model.DeviceRecording
	if err := s.db.Where("recording_uid = ? AND device_id = ?", req.RecordingUID, deviceID).First(&rec).Error; err != nil {
		return nil, errors.New("录屏任务不存在")
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"updated_at": now,
	}

	// Preserve terminal "ready" state against late out-of-order RPC status packets.
	if rec.Status != "ready" {
		if req.Status == "ready" && strings.TrimSpace(rec.FilePath) == "" {
			// Wait for /upload to commit the actual MP4 file before marking ready.
			updates["status"] = "uploading"
		} else {
			updates["status"] = req.Status
			if req.Status == "failed" {
				updates["finished_at"] = now
				errMsg := strings.TrimSpace(req.Error)
				if len(errMsg) > 480 {
					errMsg = errMsg[:480]
				}
				updates["error_message"] = errMsg
			} else if req.Status == "recording" && rec.StartedAt.IsZero() {
				updates["started_at"] = now
			}
		}
	}

	if req.DurationSec > 0 {
		updates["duration_sec"] = req.DurationSec
	}
	if req.TargetDurationSec > 0 && rec.TargetDurationSec <= 0 {
		updates["target_duration_sec"] = req.TargetDurationSec
	}
	if req.Width > 0 {
		updates["width"] = req.Width
	}
	if req.Height > 0 {
		updates["height"] = req.Height
	}
	if req.BitrateKbps > 0 {
		updates["bitrate_kbps"] = req.BitrateKbps
	}
	if req.FileSize > 0 && rec.Status != "ready" {
		updates["file_size"] = req.FileSize
	}

	if err := s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	_ = s.db.First(&rec, rec.ID)

	if broadcast && s.accHub != nil && strings.TrimSpace(deviceUUID) != "" {
		s.accHub.BroadcastRecordStatus(deviceUUID, raw)
	}
	return &rec, nil
}

// ======================== Agent Recording Endpoints ========================

// handleAgentUploadRecording receives multipart MP4 recording uploads from an authenticated Android Agent.
func (s *Server) handleAgentUploadRecording(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRecordingUploadBytes)
	if err := c.Request.ParseMultipartForm(4 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(strings.ToLower(err.Error()), "request body too large") {
			Fail(c, http.StatusRequestEntityTooLarge, 413, "录屏文件超过 60 MiB 大小限制")
			return
		}
		BadRequest(c, "解析录屏上传表单失败: "+err.Error())
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}

	recordingUID := strings.TrimSpace(c.PostForm("recordingUid"))
	if recordingUID == "" {
		BadRequest(c, "缺少 recordingUid 参数")
		return
	}

	file, _, err := c.Request.FormFile("file")
	if err != nil {
		BadRequest(c, "缺少录屏 MP4 文件 (field=file)")
		return
	}
	defer file.Close()

	var existing model.DeviceRecording
	recordExists := s.db.Where("recording_uid = ?", recordingUID).First(&existing).Error == nil
	if recordExists && existing.DeviceID != dev.ID {
		Forbidden(c, "无权覆盖其他设备的录屏记录")
		return
	}

	durationSec, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("durationSec")))
	width, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("width")))
	height, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("height")))
	bitrateKbps, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("bitrateKbps")))
	expectedSha := strings.ToLower(strings.TrimSpace(c.PostForm("sha256")))

	recDir := s.recordingsDir()
	if err := os.MkdirAll(recDir, 0o755); err != nil {
		ServerError(c, "创建录屏存储目录失败: "+err.Error())
		return
	}

	tmpFile, err := os.CreateTemp(recDir, ".upload-*.mp4.tmp")
	if err != nil {
		ServerError(c, "创建临时录屏文件失败: "+err.Error())
		return
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	headCapture := &headPrefixWriter{limit: 32}
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher, headCapture), file)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) || strings.Contains(strings.ToLower(copyErr.Error()), "request body too large") {
			Fail(c, http.StatusRequestEntityTooLarge, 413, "录屏文件超过 60 MiB 大小限制")
			return
		}
		ServerError(c, "接收录屏文件失败: "+copyErr.Error())
		return
	}
	if closeErr != nil {
		ServerError(c, "写入录屏文件失败: "+closeErr.Error())
		return
	}

	if written < 12 || !validateMP4Header(headCapture.buf) {
		BadRequest(c, "无效的 MP4 视频文件（缺少 ftyp 文件头）")
		return
	}

	computedSha := hex.EncodeToString(hasher.Sum(nil))
	if expectedSha != "" && expectedSha != computedSha {
		BadRequest(c, "录屏文件 SHA-256 校验不匹配")
		return
	}

	safeUID := sanitizeRecordingUID(recordingUID)
	fileName := fmt.Sprintf("dev%d-%s.mp4", dev.ID, safeUID)
	destPath := filepath.Join(recDir, fileName)
	if !isPathWithinDir(recDir, destPath) {
		BadRequest(c, "非法的录屏保存路径")
		return
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(destPath)
		if err2 := os.Rename(tmpPath, destPath); err2 != nil {
			ServerError(c, "保存录屏文件失败: "+err2.Error())
			return
		}
	}
	cleanupTmp = false

	// Clean up previous file path if renamed
	if recordExists && existing.FilePath != "" && existing.FilePath != destPath && isPathWithinDir(recDir, existing.FilePath) {
		_ = os.Remove(existing.FilePath)
	}

	now := time.Now().UTC()
	var saved model.DeviceRecording
	if recordExists {
		updates := map[string]any{
			"status":        "ready",
			"file_name":     fileName,
			"file_path":     destPath,
			"file_size":     written,
			"sha256":        computedSha,
			"error_message": "",
			"finished_at":   now,
			"updated_at":    now,
		}
		if durationSec > 0 {
			updates["duration_sec"] = durationSec
		}
		if width > 0 {
			updates["width"] = width
		}
		if height > 0 {
			updates["height"] = height
		}
		if bitrateKbps > 0 {
			updates["bitrate_kbps"] = bitrateKbps
		}
		if err := s.db.Model(&model.DeviceRecording{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			ServerError(c, "更新录屏记录失败: "+err.Error())
			return
		}
		_ = s.db.First(&saved, existing.ID)
	} else {
		saved = model.DeviceRecording{
			RecordingUID:      recordingUID,
			DeviceID:          dev.ID,
			GroupID:           dev.GroupID,
			Status:            "ready",
			TriggerSource:     "agent",
			TargetDurationSec: durationSec,
			DurationSec:       durationSec,
			Width:             width,
			Height:            height,
			BitrateKbps:       bitrateKbps,
			FileName:          fileName,
			FilePath:          destPath,
			FileSize:          written,
			Sha256:            computedSha,
			CreatedBy:         "agent",
			StartedAt:         now,
			FinishedAt:        &now,
		}
		if err := s.db.Create(&saved).Error; err != nil {
			_ = os.Remove(destPath)
			ServerError(c, "创建录屏记录失败: "+err.Error())
			return
		}
	}

	// Notify active remote-console viewers immediately that recording is ready
	if s.accHub != nil {
		if rawStatus, err := json.Marshal(AgentRecordStatusPayload{
			RecordingUID:      saved.RecordingUID,
			Status:            "ready",
			DurationSec:       saved.DurationSec,
			TargetDurationSec: saved.TargetDurationSec,
			FileSize:          saved.FileSize,
			Width:             saved.Width,
			Height:            saved.Height,
			BitrateKbps:       saved.BitrateKbps,
		}); err == nil {
			s.accHub.BroadcastRecordStatus(dev.DeviceUUID, rawStatus)
		}
	}

	// Trigger asynchronous cloud storage sync if configured with autoUploadOnImport
	if s.otaSvc != nil && s.otaSvc.ShouldAutoUploadMedia() {
		saved.CloudSyncStatus = "uploading"
		_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", saved.ID).Updates(map[string]any{
			"cloud_sync_status": "uploading",
			"cloud_sync_error":  "",
		}).Error
		go s.syncRecordingToCloudAsync(saved.ID)
	}

	OK(c, saved)
}

// handleAgentRecordingStatus receives HTTP JSON recording status updates (same logic as Control RPC record_status).
func (s *Server) handleAgentRecordingStatus(c *gin.Context) {
	dev, ok := s.authenticateAgentRequest(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil {
		BadRequest(c, "读取请求失败")
		return
	}
	rec, err := s.ApplyAgentRecordStatus(dev.ID, dev.DeviceUUID, json.RawMessage(raw), true)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, rec)
}

// ======================== Management Console Recording Endpoints ========================

func (s *Server) handleListDeviceRecordings(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	s.reapStaleRecordings(dev.ID)

	page, pageSize, offset := parsePagination(c)
	q := s.db.Model(&model.DeviceRecording{}).Where("device_id = ?", dev.ID)
	if st := strings.TrimSpace(c.Query("status")); st != "" {
		q = q.Where("status = ?", st)
	}

	var total int64
	q.Count(&total)

	var list []model.DeviceRecording
	if err := q.Order("id DESC").Limit(pageSize).Offset(offset).Find(&list).Error; err != nil {
		ServerError(c, "查询录屏列表失败: "+err.Error())
		return
	}

	var active model.DeviceRecording
	var activePtr *model.DeviceRecording
	if err := s.db.Where("device_id = ? AND status IN ?", dev.ID, []string{"pending", "recording", "uploading"}).
		Order("id DESC").
		First(&active).Error; err == nil {
		activePtr = &active
	}

	OK(c, gin.H{
		"list":            list,
		"total":           total,
		"page":            page,
		"pageSize":        pageSize,
		"activeRecording": activePtr,
	})
}

func (s *Server) handleStartDeviceRecording(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	if !s.hub.IsOnline(dev.DeviceUUID) {
		BadRequest(c, "设备当前不在线，无法发起后台录屏")
		return
	}

	var req struct {
		DurationSec   int    `json:"durationSec"`
		MaxWidth      int    `json:"maxWidth"`
		MaxFps        int    `json:"maxFps"`
		BitrateKbps   int    `json:"bitrateKbps"`
		AutoConfirm   *bool  `json:"autoConfirm"`
		TriggerSource string `json:"triggerSource"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, "录屏参数格式错误: "+err.Error())
			return
		}
	}

	durationSec := req.DurationSec
	if durationSec == 0 {
		durationSec = 60
	}
	if durationSec < 5 || durationSec > 300 {
		BadRequest(c, "录屏时长须在 5~300 秒之间")
		return
	}

	maxWidth := req.MaxWidth
	if maxWidth == 0 {
		maxWidth = 720
	} else if maxWidth < 360 {
		maxWidth = 360
	} else if maxWidth > 1080 {
		maxWidth = 1080
	}

	maxFps := req.MaxFps
	if maxFps == 0 {
		maxFps = 24
	} else if maxFps < 15 {
		maxFps = 15
	} else if maxFps > 30 {
		maxFps = 30
	}

	bitrateKbps := req.BitrateKbps
	if bitrateKbps == 0 {
		bitrateKbps = 2000
	} else if bitrateKbps < 500 {
		bitrateKbps = 500
	} else if bitrateKbps > 6000 {
		bitrateKbps = 6000
	}

	// Double-AND tightening gate: when server policy projection.autoConfirm is false, client requests can never override it to true.
	policyAutoConfirm := s.resolveProjectionAutoConfirm(dev.GroupID)
	autoConfirm := policyAutoConfirm
	if req.AutoConfirm != nil {
		autoConfirm = policyAutoConfirm && *req.AutoConfirm
	}

	triggerSource := strings.TrimSpace(req.TriggerSource)
	if triggerSource == "" {
		triggerSource = "console"
	}
	if len(triggerSource) > 32 {
		triggerSource = triggerSource[:32]
	}

	// Reap stale zombie tasks before checking concurrency
	s.reapStaleRecordings(dev.ID)

	var activeCount int64
	s.db.Model(&model.DeviceRecording{}).
		Where("device_id = ? AND status IN ?", dev.ID, []string{"pending", "recording", "uploading"}).
		Count(&activeCount)
	if activeCount > 0 {
		Fail(c, http.StatusConflict, 409, "该设备已有进行中的录屏任务，请等待完成或先停止当前录屏")
		return
	}

	now := time.Now().UTC()
	recordingUID := "rec-" + auth.RandomHex(12)
	rec := model.DeviceRecording{
		RecordingUID:      recordingUID,
		DeviceID:          dev.ID,
		GroupID:           dev.GroupID,
		Status:            "pending",
		TriggerSource:     triggerSource,
		TargetDurationSec: durationSec,
		Width:             maxWidth,
		BitrateKbps:       bitrateKbps,
		CreatedBy:         ua.User.Username,
		StartedAt:         now,
	}
	if err := s.db.Create(&rec).Error; err != nil {
		ServerError(c, "创建录屏任务失败: "+err.Error())
		return
	}

	_, sentNow := s.dispatchCommandToDevice(dev, "start_screen_record", map[string]any{
		"recordingUid": recordingUID,
		"durationSec":  durationSec,
		"maxWidth":     maxWidth,
		"maxFps":       maxFps,
		"bitrate":      bitrateKbps * 1000,
		"autoConfirm":  autoConfirm,
	}, ua.User.Username)
	if !sentNow {
		failAt := time.Now().UTC()
		_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(map[string]any{
			"status":        "failed",
			"error_message": "下发录屏指令失败（设备隧道未就绪）",
			"finished_at":   failAt,
		}).Error
		BadRequest(c, "下发录屏指令失败，设备隧道已断开")
		return
	}

	OK(c, rec)
}

func (s *Server) handleStopDeviceRecording(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var req struct {
		RecordingUID string `json:"recordingUid"`
	}
	if c.Request.ContentLength != 0 {
		_ = c.ShouldBindJSON(&req)
	}
	targetUID := strings.TrimSpace(req.RecordingUID)
	if targetUID == "" {
		var active model.DeviceRecording
		if err := s.db.Where("device_id = ? AND status IN ?", dev.ID, []string{"pending", "recording"}).
			Order("id DESC").
			First(&active).Error; err == nil {
			targetUID = active.RecordingUID
		}
	}

	cmd, sentNow := s.dispatchCommandToDevice(dev, "stop_screen_record", map[string]any{
		"recordingUid": targetUID,
	}, ua.User.Username)

	OK(c, gin.H{
		"recordingUid": targetUID,
		"commandId":    cmd.CommandID,
		"sentNow":      sentNow,
		"status":       cmd.Status,
	})
}

func (s *Server) handleStreamDeviceRecording(c *gin.Context) {
	ua := getUserAccess(c)
	devID, ok1 := parseUintParam(c, "id")
	recID, ok2 := parseUintParam(c, "recId")
	if !ok1 || !ok2 {
		BadRequest(c, "无效的设备或录屏 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var rec model.DeviceRecording
	if err := s.db.Where("id = ? AND device_id = ?", recID, dev.ID).First(&rec).Error; err != nil {
		NotFound(c, "录屏记录不存在")
		return
	}
	if rec.Status != "ready" {
		BadRequest(c, "录屏文件尚未就绪")
		return
	}

	forceLocal := strings.EqualFold(strings.TrimSpace(c.Query("source")), "local")
	download := c.Query("download") == "1" || strings.EqualFold(strings.TrimSpace(c.Query("download")), "true")

	// Redirect to OSS/R2 cloud URL when synced and not explicitly forcing local playback/attachment
	cloudURL := ""
	if !forceLocal && rec.CloudSyncStatus == "synced" && strings.TrimSpace(rec.CloudObjectKey) != "" && s.otaSvc != nil {
		cloudURL = s.otaSvc.ResolveCloudObjectURL(rec.CloudObjectKey)
	}
	if cloudURL != "" && !download {
		c.Redirect(http.StatusFound, cloudURL)
		return
	}

	// Verify local file stays strictly inside {DataDir}/recordings
	recDir := s.recordingsDir()
	if !isPathWithinDir(recDir, rec.FilePath) {
		if cloudURL != "" {
			c.Redirect(http.StatusFound, cloudURL)
			return
		}
		Forbidden(c, "录屏文件路径非法")
		return
	}

	f, err := os.Open(rec.FilePath)
	if err != nil {
		if cloudURL != "" {
			c.Redirect(http.StatusFound, cloudURL)
			return
		}
		NotFound(c, "本地录屏文件不存在或已被清理")
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		NotFound(c, "本地录屏文件不可读")
		return
	}

	dlName := sanitizeRecordingDownloadName(rec.FileName, rec.RecordingUID)
	c.Header("Content-Type", "video/mp4")
	c.Header("Accept-Ranges", "bytes")
	c.Header("X-Content-Type-Options", "nosniff")
	if rec.Sha256 != "" {
		c.Header("X-Recording-Sha256", rec.Sha256)
	}
	if download {
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, dlName))
	} else {
		c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, dlName))
	}
	http.ServeContent(c.Writer, c.Request, dlName, fi.ModTime(), f)
}

func (s *Server) handleSyncDeviceRecordingCloud(c *gin.Context) {
	ua := getUserAccess(c)
	devID, ok1 := parseUintParam(c, "id")
	recID, ok2 := parseUintParam(c, "recId")
	if !ok1 || !ok2 {
		BadRequest(c, "无效的设备或录屏 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}
	if s.otaSvc == nil {
		BadRequest(c, "云存储服务未初始化")
		return
	}

	var rec model.DeviceRecording
	if err := s.db.Where("id = ? AND device_id = ?", recID, dev.ID).First(&rec).Error; err != nil {
		NotFound(c, "录屏记录不存在")
		return
	}
	if rec.Status != "ready" {
		BadRequest(c, "仅支持同步已就绪的录屏文件")
		return
	}
	if !isPathWithinDir(s.recordingsDir(), rec.FilePath) {
		Forbidden(c, "录屏文件路径非法")
		return
	}

	updated, err := s.syncRecordingToCloud(c.Request.Context(), &rec)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, updated)
}

func (s *Server) handleDeleteDeviceRecording(c *gin.Context) {
	ua := getUserAccess(c)
	devID, ok1 := parseUintParam(c, "id")
	recID, ok2 := parseUintParam(c, "recId")
	if !ok1 || !ok2 {
		BadRequest(c, "无效的设备或录屏 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, devID)
	if !allowed {
		NotFound(c, "设备不存在或无权访问")
		return
	}

	var rec model.DeviceRecording
	if err := s.db.Where("id = ? AND device_id = ?", recID, dev.ID).First(&rec).Error; err != nil {
		NotFound(c, "录屏记录不存在")
		return
	}

	// Optional remote cloud deletion when configured
	if rec.CloudObjectKey != "" && s.otaSvc != nil && s.otaSvc.ShouldDeleteRemoteCloudObject() {
		_ = s.otaSvc.DeleteCloudObject(c.Request.Context(), rec.CloudObjectKey)
	}

	// Delete local MP4 disk file safely first
	if rec.FilePath != "" && isPathWithinDir(s.recordingsDir(), rec.FilePath) {
		_ = os.Remove(rec.FilePath)
	}

	if err := s.db.Delete(&model.DeviceRecording{}, rec.ID).Error; err != nil {
		ServerError(c, "删除录屏记录失败: "+err.Error())
		return
	}
	OKMsg(c, "录屏记录已删除", nil)
}

// ======================== Cloud Sync & Helpers ========================

func (s *Server) syncRecordingToCloud(ctx context.Context, rec *model.DeviceRecording) (*model.DeviceRecording, error) {
	if s.otaSvc == nil {
		return nil, errors.New("云存储服务未初始化")
	}
	_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"cloud_sync_status": "uploading",
		"cloud_sync_error":  "",
	}).Error

	subFolder := fmt.Sprintf("recordings/%d", rec.DeviceID)
	fileName := rec.FileName
	if strings.TrimSpace(fileName) == "" {
		fileName = fmt.Sprintf("dev%d-%s.mp4", rec.DeviceID, sanitizeRecordingUID(rec.RecordingUID))
	}

	objKey, err := s.otaSvc.UploadMediaFileToCloud(ctx, rec.FilePath, subFolder, fileName, rec.Sha256, "video/mp4")
	if err != nil {
		errMsg := err.Error()
		if len(errMsg) > 480 {
			errMsg = errMsg[:480]
		}
		_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(map[string]any{
			"cloud_sync_status": "failed",
			"cloud_sync_error":  errMsg,
		}).Error
		_ = s.db.First(rec, rec.ID)
		return rec, err
	}

	now := time.Now().UTC()
	_ = s.db.Model(&model.DeviceRecording{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"cloud_object_key":  objKey,
		"cloud_sync_status": "synced",
		"cloud_sync_error":  "",
		"cloud_synced_at":   now,
	}).Error
	_ = s.db.First(rec, rec.ID)
	return rec, nil
}

func (s *Server) syncRecordingToCloudAsync(recID uint) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	var rec model.DeviceRecording
	if err := s.db.First(&rec, recID).Error; err != nil {
		return
	}
	if rec.Status != "ready" || !isPathWithinDir(s.recordingsDir(), rec.FilePath) {
		return
	}
	_, _ = s.syncRecordingToCloud(ctx, &rec)
}

// headPrefixWriter captures up to limit leading bytes of a stream without buffering the whole upload.
type headPrefixWriter struct {
	limit int
	buf   []byte
}

func (w *headPrefixWriter) Write(p []byte) (int, error) {
	if rem := w.limit - len(w.buf); rem > 0 {
		take := len(p)
		if take > rem {
			take = rem
		}
		w.buf = append(w.buf, p[:take]...)
	}
	return len(p), nil
}
