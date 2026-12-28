package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
)

// ======================== Agent Source Auto-Build ========================

func (s *Server) handleGetSourceBuildConfig(c *gin.Context) {
	OK(c, s.otaSvc.GetSourceBuildConfig())
}

func (s *Server) handleUpdateSourceBuildConfig(c *gin.Context) {
	var req ota.SourceBuildConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "源码自动构建配置格式错误: "+err.Error())
		return
	}
	saved, err := s.otaSvc.SaveSourceBuildConfig(req)
	if err != nil {
		ServerError(c, "保存源码自动构建配置失败: "+err.Error())
		return
	}
	OK(c, saved)
}

func (s *Server) handleGetSourceBuildEnv(c *gin.Context) {
	OK(c, s.otaSvc.DetectBuildEnvironment())
}

func (s *Server) handleTriggerSourceBuild(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		Force         bool   `json:"force"`
		Branch        string `json:"branch"`
		TargetChannel string `json:"targetChannel"`
		Engine        string `json:"engine"`
	}
	_ = c.ShouldBindJSON(&req)

	res, err := s.otaSvc.TriggerSourceBuild(c.Request.Context(), ota.SourceBuildTriggerRequest{
		TriggerType:   "manual",
		TriggerBy:     ua.User.Username,
		Force:         req.Force,
		Branch:        req.Branch,
		TargetChannel: req.TargetChannel,
		Engine:        req.Engine,
	}, externalBaseURL(c, s.effectiveExternalURL()))
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

func (s *Server) handleListSourceBuildTasks(c *gin.Context) {
	page, pageSize, _ := parsePagination(c)
	list, total := s.otaSvc.ListBuildTasks(page, pageSize)
	OK(c, PageData{
		List:     list,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	})
}

func (s *Server) handleGetSourceBuildTask(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的构建任务 ID")
		return
	}
	task, err := s.otaSvc.GetBuildTask(id)
	if err != nil {
		NotFound(c, "构建任务不存在")
		return
	}
	OK(c, task)
}

func (s *Server) handleCancelSourceBuildTask(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的构建任务 ID")
		return
	}
	if err := s.otaSvc.CancelBuild(id); err != nil {
		BadRequest(c, err.Error())
		return
	}
	OKMsg(c, "已发送中止构建指令", nil)
}

// ======================== Managed Enterprise Keystore ========================

func (s *Server) handleGetKeystoreInfo(c *gin.Context) {
	OK(c, s.otaSvc.GetKeystoreInfo())
}

func (s *Server) handleUploadKeystore(c *gin.Context) {
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		BadRequest(c, "请上传 Keystore 文件 (field=file)")
		return
	}
	defer file.Close()

	storePass := c.PostForm("storePassword")
	alias := c.PostForm("alias")
	keyPass := c.PostForm("keyPassword")
	fallbackChecksum := c.PostForm("signatureChecksum")

	info, upErr := s.otaSvc.UploadKeystore(file, storePass, alias, keyPass, fallbackChecksum)
	if upErr != nil {
		BadRequest(c, upErr.Error())
		return
	}
	OK(c, info)
}

func (s *Server) handleGenerateKeystore(c *gin.Context) {
	var req ota.GenerateKeystoreRequest
	_ = c.ShouldBindJSON(&req)

	info, err := s.otaSvc.GenerateKeystore(req)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, info)
}

// handleExportKeystore verifies the authenticated administrator's login password and returns a ZIP
// archive containing agent-release.keystore, certificate.pem, and keystore-recovery-info.txt.
func (s *Server) handleExportKeystore(c *gin.Context) {
	ua := getUserAccess(c)
	if ua == nil {
		Unauthorized(c, "未认证")
		return
	}
	var req struct {
		ConfirmPassword string `json:"confirmPassword" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ConfirmPassword) == "" {
		BadRequest(c, "请输入当前管理员登录密码以确认导出企业签名密钥")
		return
	}
	if !auth.VerifyPassword(req.ConfirmPassword, ua.User.PasswordHash) {
		BadRequest(c, "当前管理员登录密码不正确，拒绝导出企业签名密钥")
		return
	}

	zipBytes, info, err := s.otaSvc.ExportKeystoreBackupZip(ua.User.Username)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}

	// Explicit high-risk audit trail for private signing keystore export
	_ = s.db.Create(&model.SysAuditLog{
		UserID:     ua.User.ID,
		Username:   ua.User.Username,
		Action:     "ota_keystore_export",
		Resource:   "ota",
		ResourceID: info.Alias,
		Method:     http.MethodPost,
		Path:       c.Request.URL.Path,
		StatusCode: http.StatusOK,
		ClientIP:   c.ClientIP(),
		Detail:     fmt.Sprintf("管理员 %s 导出企业签名密钥备份包 alias=%s checksum=%s", ua.User.Username, info.Alias, info.SignatureChecksum),
		CreatedAt:  time.Now().UTC(),
	}).Error

	c.Header("Content-Disposition", `attachment; filename="phonemanager-enterprise-keystore-backup.zip"`)
	c.Header("X-Keystore-Alias", info.Alias)
	c.Header("X-Keystore-Checksum", info.SignatureChecksum)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/zip", zipBytes)
}

// ======================== Beta-to-Stable Promote ========================

func (s *Server) handlePromoteOtaRelease(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的版本 ID")
		return
	}
	var req struct {
		TargetChannel      string `json:"targetChannel"`
		TriggerAutoUpgrade *bool  `json:"triggerAutoUpgrade"`
	}
	_ = c.ShouldBindJSON(&req)

	triggerAuto := true
	if req.TriggerAutoUpgrade != nil {
		triggerAuto = *req.TriggerAutoUpgrade
	}

	res, err := s.otaSvc.PromoteRelease(id, req.TargetChannel, ua.User.Username, externalBaseURL(c, s.effectiveExternalURL()), triggerAuto)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	OK(c, res)
}

// ======================== GitHub Push Webhook ========================

func (s *Server) handleWebhookAgentSourceBuild(c *gin.Context) {
	secret := s.otaSvc.GetSourceBuildWebhookSecret()
	if secret == "" {
		Forbidden(c, "未配置源码自动构建 Webhook Secret，拒绝触发")
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 2<<20))
	if err != nil {
		BadRequest(c, "读取 Webhook 请求体失败")
		return
	}

	sigHeader := strings.TrimSpace(c.GetHeader("X-Hub-Signature-256"))
	if !verifyGitHubHMAC256(body, secret, sigHeader) {
		Unauthorized(c, "Webhook X-Hub-Signature-256 签名校验失败")
		return
	}

	ghEvent := strings.ToLower(strings.TrimSpace(c.GetHeader("X-GitHub-Event")))
	if ghEvent == "ping" {
		OK(c, gin.H{
			"triggered": false,
			"event":     "ping",
			"message":   "pong",
		})
		return
	}
	if ghEvent != "" && ghEvent != "push" {
		OK(c, gin.H{
			"triggered": false,
			"reason":    "ignored_event:" + ghEvent,
		})
		return
	}

	var payload struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		HeadCommit struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		} `json:"head_commit"`
		Commits []struct {
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
			Removed  []string `json:"removed"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		BadRequest(c, "解析 GitHub Push Payload 失败")
		return
	}

	cfg := s.otaSvc.GetSourceBuildConfig()
	pushedBranch := strings.TrimPrefix(strings.TrimSpace(payload.Ref), "refs/heads/")
	if pushedBranch == "" || pushedBranch != cfg.Branch {
		OK(c, gin.H{
			"triggered": false,
			"reason":    "branch_ignored",
			"branch":    pushedBranch,
			"expected":  cfg.Branch,
		})
		return
	}

	watchPrefix := strings.Trim(strings.TrimSpace(cfg.WatchPath), "/")
	if watchPrefix == "" {
		watchPrefix = "android"
	}
	pathMatched := false
	for _, commit := range payload.Commits {
		allFiles := make([]string, 0, len(commit.Added)+len(commit.Modified)+len(commit.Removed))
		allFiles = append(allFiles, commit.Added...)
		allFiles = append(allFiles, commit.Modified...)
		allFiles = append(allFiles, commit.Removed...)
		for _, f := range allFiles {
			cleanF := strings.TrimLeft(strings.ReplaceAll(f, "\\", "/"), "/")
			if cleanF == watchPrefix || strings.HasPrefix(cleanF, watchPrefix+"/") {
				pathMatched = true
				break
			}
		}
		if pathMatched {
			break
		}
	}
	if !pathMatched {
		OK(c, gin.H{
			"triggered": false,
			"reason":    "watch_path_unchanged",
			"watchPath": watchPrefix,
		})
		return
	}

	commitSHA := strings.TrimSpace(payload.After)
	if commitSHA == "" {
		commitSHA = strings.TrimSpace(payload.HeadCommit.ID)
	}
	commitMsg := strings.TrimSpace(payload.HeadCommit.Message)
	if idx := strings.IndexByte(commitMsg, '\n'); idx >= 0 {
		commitMsg = strings.TrimSpace(commitMsg[:idx])
	}

	res, err := s.otaSvc.TriggerSourceBuild(c.Request.Context(), ota.SourceBuildTriggerRequest{
		TriggerType:   "webhook",
		TriggerBy:     "github-webhook",
		Force:         true,
		Branch:        pushedBranch,
		CommitSHA:     commitSHA,
		CommitMessage: commitMsg,
	}, externalBaseURL(c, s.effectiveExternalURL()))
	if err != nil {
		c.JSON(http.StatusConflict, Envelope{
			Code:    409,
			Message: err.Error(),
			Data:    nil,
		})
		return
	}
	OK(c, res)
}

func verifyGitHubHMAC256(body []byte, secret, sigHeader string) bool {
	if !strings.HasPrefix(strings.ToLower(sigHeader), "sha256=") {
		return false
	}
	providedHex := strings.TrimSpace(sigHeader[len("sha256="):])
	providedBytes, err := hex.DecodeString(providedHex)
	if err != nil || len(providedBytes) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(expected, providedBytes)
}
