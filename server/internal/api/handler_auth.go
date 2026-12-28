package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
)

func buildUserProfile(access *auth.UserAccess) model.SysUser {
	u := access.User
	u.Roles = access.Roles
	for _, r := range access.Roles {
		u.RoleIDs = append(u.RoleIDs, r.ID)
	}
	u.Permissions = access.PermList
	if access.Scope.All {
		u.DataScope = "all"
	} else {
		u.DataScope = "custom_groups"
		u.GroupIDs = access.Scope.AllowedGroupIDs
	}
	u.MustChangePassword = u.Username == "admin" && auth.VerifyPassword("admin123", u.PasswordHash)
	return u
}

func (s *Server) buildUserProfile(access *auth.UserAccess) model.SysUser {
	return buildUserProfile(access)
}

func (s *Server) handleBootstrapStatus(c *gin.Context) {
	hasApk := false
	latestVer := ""
	var rel model.ApkRelease
	if s.otaSvc != nil {
		if activeRel, err := s.otaSvc.PickActiveRelease("stable", "universal"); err == nil && activeRel != nil {
			rel = *activeRel
			hasApk = true
		}
	}
	if !hasApk {
		if err := s.db.Where("is_agent_package = ?", true).Order("version_code DESC").First(&rel).Error; err == nil {
			hasApk = true
		}
	}
	if hasApk {
		latestVer = rel.VersionName
	}

	brand := s.bootstrapSiteView()
	OK(c, gin.H{
		"initialized":          true,
		"setupRequired":        false,
		"setupTokenRequired":   false,
		"passkeyEnabled":       s.getPasskeys() != nil,
		"hasAgentApk":          hasApk,
		"latestApkVersion":     latestVer,
		"latestApkDownloadUrl": "/api/v1/agent/download-latest",
		"siteName":             brand.SiteName,
		"siteSubtitle":         brand.SiteSubtitle,
		"siteFooter":           brand.SiteFooter,
		"loginShowApkDownload": brand.LoginShowApkDownload,
	})
}

func (s *Server) handleLogin(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "请输入用户名和密码")
		return
	}

	var user model.SysUser
	if err := s.db.Where("username = ?", strings.TrimSpace(req.Username)).First(&user).Error; err != nil {
		Unauthorized(c, "用户名或密码错误")
		return
	}
	if user.Status != 1 {
		Unauthorized(c, "该账号已被停用")
		return
	}
	if !auth.VerifyPassword(req.Password, user.PasswordHash) {
		Unauthorized(c, "用户名或密码错误")
		return
	}

	now := time.Now().UTC()
	_ = s.db.Model(&model.SysUser{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_login_at": now,
		"last_login_ip": c.ClientIP(),
	}).Error

	token, exp, err := s.jwt.Generate(user.ID, user.Username, user.IsSuperAdmin)
	if err != nil {
		ServerError(c, "签发登录令牌失败")
		return
	}

	access, err := auth.LoadUserAccess(s.db, user.ID)
	if err != nil {
		ServerError(c, "加载用户权限失败")
		return
	}

	OK(c, gin.H{
		"token":     token,
		"expiresAt": exp,
		"user":      s.buildUserProfile(access),
	})
}

func (s *Server) handleMe(c *gin.Context) {
	ua := getUserAccess(c)
	OK(c, s.buildUserProfile(ua))
}

func (s *Server) handleChangePassword(c *gin.Context) {
	ua := getUserAccess(c)
	var req struct {
		OldPassword string `json:"oldPassword" binding:"required"`
		NewPassword string `json:"newPassword" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "参数不完整")
		return
	}
	if len(req.NewPassword) < 6 {
		BadRequest(c, "新密码长度至少 6 位")
		return
	}
	if !auth.VerifyPassword(req.OldPassword, ua.User.PasswordHash) {
		BadRequest(c, "原密码不正确")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		ServerError(c, "密码加密失败")
		return
	}
	if err := s.db.Model(&model.SysUser{}).Where("id = ?", ua.User.ID).Update("password_hash", hash).Error; err != nil {
		ServerError(c, "更新密码失败")
		return
	}
	OKMsg(c, "密码已修改", nil)
}

func (s *Server) handleListMyPasskeys(c *gin.Context) {
	ua := getUserAccess(c)
	var list []model.SysPasskey
	s.db.Where("user_id = ?", ua.User.ID).Order("id DESC").Find(&list)
	OK(c, list)
}

func (s *Server) handleDeleteMyPasskey(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的 Passkey ID")
		return
	}
	res := s.db.Where("id = ? AND user_id = ?", id, ua.User.ID).Delete(&model.SysPasskey{})
	if res.RowsAffected == 0 {
		NotFound(c, "Passkey 不存在")
		return
	}
	OKMsg(c, "已删除 Passkey", nil)
}

func (s *Server) handlePasskeyRegisterBegin(c *gin.Context) {
	passkeys := s.getPasskeys()
	if passkeys == nil {
		ServerError(c, "WebAuthn 未启用")
		return
	}
	ua := getUserAccess(c)
	sessionID, options, err := passkeys.BeginRegistration(ua.User.ID)
	if err != nil {
		ServerError(c, "初始化 Passkey 注册失败: "+err.Error())
		return
	}
	OK(c, gin.H{
		"sessionId": sessionID,
		"options":   options,
	})
}

func (s *Server) handlePasskeyRegisterFinish(c *gin.Context) {
	passkeys := s.getPasskeys()
	if passkeys == nil {
		ServerError(c, "WebAuthn 未启用")
		return
	}
	ua := getUserAccess(c)
	sessionID := strings.TrimSpace(c.Query("sessionId"))
	if sessionID == "" {
		sessionID = strings.TrimSpace(c.GetHeader("X-WebAuthn-Session"))
	}
	name := strings.TrimSpace(c.Query("name"))
	if sessionID == "" {
		BadRequest(c, "缺少 sessionId")
		return
	}

	pk, err := passkeys.FinishRegistration(ua.User.ID, sessionID, name, c.Request)
	if err != nil {
		BadRequest(c, "完成 Passkey 注册失败: "+err.Error())
		return
	}
	OK(c, pk)
}

func (s *Server) handlePasskeyLoginBegin(c *gin.Context) {
	passkeys := s.getPasskeys()
	if passkeys == nil {
		ServerError(c, "WebAuthn 未启用")
		return
	}
	var req struct {
		Username string `json:"username"`
	}
	_ = c.ShouldBindJSON(&req)
	sessionID, options, err := passkeys.BeginLogin(strings.TrimSpace(req.Username))
	if err != nil {
		BadRequest(c, "初始化 Passkey 登录失败: "+err.Error())
		return
	}
	OK(c, gin.H{
		"sessionId": sessionID,
		"options":   options,
	})
}

func (s *Server) handlePasskeyLoginFinish(c *gin.Context) {
	passkeys := s.getPasskeys()
	if passkeys == nil {
		ServerError(c, "WebAuthn 未启用")
		return
	}
	sessionID := strings.TrimSpace(c.Query("sessionId"))
	if sessionID == "" {
		sessionID = strings.TrimSpace(c.GetHeader("X-WebAuthn-Session"))
	}
	if sessionID == "" {
		BadRequest(c, "缺少 sessionId")
		return
	}
	user, err := passkeys.FinishLogin(sessionID, c.Request)
	if err != nil {
		Unauthorized(c, fmt.Sprintf("Passkey 验证失败: %v", err))
		return
	}

	now := time.Now().UTC()
	_ = s.db.Model(&model.SysUser{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_login_at": now,
		"last_login_ip": c.ClientIP(),
	}).Error

	token, exp, err := s.jwt.Generate(user.ID, user.Username, user.IsSuperAdmin)
	if err != nil {
		ServerError(c, "签发登录令牌失败")
		return
	}
	access, err := auth.LoadUserAccess(s.db, user.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, Envelope{Code: 500, Message: "加载权限失败"})
		return
	}
	OK(c, gin.H{
		"token":     token,
		"expiresAt": exp,
		"user":      s.buildUserProfile(access),
	})
}
