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

const (
	ctxUserAccessKey          = "userAccess"
	ctxSkipAuditMiddlewareKey = "skipAuditMiddleware"
	ctxAuditHandledKey        = "auditHandled"
)

func getUserAccess(c *gin.Context) *auth.UserAccess {
	if v, ok := c.Get(ctxUserAccessKey); ok {
		if ua, ok := v.(*auth.UserAccess); ok {
			return ua
		}
	}
	return nil
}

// CORSMiddleware allows cross-origin requests for dev servers and WebSocket handshakes.
func CORSMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Credentials", "true")
		} else {
			c.Header("Access-Control-Allow-Origin", "*")
		}
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Device-UUID, X-Device-Secret, X-Access-Key, X-Secret-Key, X-Requested-With")
		c.Header("Access-Control-Expose-Headers", "Content-Disposition, X-Apk-Sha256, X-Apk-Signature-Checksum, X-Apk-Version-Name, X-Apk-Version-Code, X-Keystore-Alias, X-Keystore-Checksum")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// JWTAuthMiddleware validates Bearer tokens (or ?token= for WebSocket/download requests)
// and attaches the resolved UserAccess (RBAC permissions + Group DataScope) onto the context.
func (s *Server) JWTAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenStr := ""
		authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			tokenStr = strings.TrimSpace(authHeader[7:])
		}
		if tokenStr == "" {
			tokenStr = strings.TrimSpace(c.Query("token"))
		}
		if tokenStr == "" {
			Unauthorized(c, "未提供认证令牌")
			c.Abort()
			return
		}

		claims, err := s.jwt.Parse(tokenStr)
		if err != nil {
			Unauthorized(c, "登录令牌无效或已过期")
			c.Abort()
			return
		}

		access, err := auth.LoadUserAccess(s.db, claims.UserID)
		if err != nil || access.User.Status != 1 {
			Unauthorized(c, "账号不存在或已被停用")
			c.Abort()
			return
		}

		c.Set(ctxUserAccessKey, access)
		c.Next()
	}
}

// RequirePerm enforces that the authenticated caller holds at least one of the listed permission codes.
func (s *Server) RequirePerm(codes ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ua := getUserAccess(c)
		if ua == nil {
			Unauthorized(c, "未认证")
			c.Abort()
			return
		}
		for _, code := range codes {
			if ua.HasPerm(code) {
				c.Next()
				return
			}
		}
		Forbidden(c, fmt.Sprintf("权限不足，需要权限: %s", strings.Join(codes, " 或 ")))
		c.Abort()
	}
}

// AuditMiddleware records mutating management console operations into SysAuditLog.
func (s *Server) AuditMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
			c.Next()
			return
		}

		start := time.Now()
		c.Next()

		if c.GetBool(ctxSkipAuditMiddlewareKey) || c.GetBool(ctxAuditHandledKey) {
			return
		}

		ua := getUserAccess(c)
		var userID uint
		username := "anonymous"
		if ua != nil {
			userID = ua.User.ID
			username = ua.User.Username
		}

		path := c.Request.URL.Path
		resource := inferResourceFromPath(path)
		resourceID := c.Param("id")
		if resourceID == "" {
			resourceID = c.Param("deviceId")
		}

		_ = s.db.Create(&model.SysAuditLog{
			UserID:     userID,
			Username:   username,
			Action:     method + " " + c.FullPath(),
			Resource:   resource,
			ResourceID: resourceID,
			Method:     method,
			Path:       path,
			StatusCode: c.Writer.Status(),
			ClientIP:   c.ClientIP(),
			DurationMs: time.Since(start).Milliseconds(),
			CreatedAt:  time.Now().UTC(),
		}).Error
	}
}

func inferResourceFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/api/v1/")
	parts := strings.Split(trimmed, "/")
	if len(parts) > 0 && parts[0] != "" {
		return parts[0]
	}
	return "system"
}
