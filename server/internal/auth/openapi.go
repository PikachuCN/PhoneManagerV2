package auth

import (
	"crypto/rand"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

const keyAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// OpenApiPermissionDef documents a permission available to external OpenAPI keys.
type OpenApiPermissionDef struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Module      string `json:"module"`
	Description string `json:"description"`
}

// OpenApiPermissionCatalog returns all supported external OpenAPI permission codes.
func OpenApiPermissionCatalog() []OpenApiPermissionDef {
	return []OpenApiPermissionDef{
		{Code: "openapi:device:list", Name: "查询设备列表", Module: "设备接口", Description: "分页查询托管设备状态、在线态与硬件指纹"},
		{Code: "openapi:device:detail", Name: "查询设备详情", Module: "设备接口", Description: "按 ID、UUID 或资产编号查询单台设备详情"},
		{Code: "openapi:proxy:list", Name: "查询可用代理池", Module: "代理接口", Description: "查询当前在线且蜂窝就绪的 SOCKS5 代理节点列表"},
	}
}

func randomAlphaNum(n int) string {
	max := big.NewInt(int64(len(keyAlphabet)))
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		num, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = keyAlphabet[i%len(keyAlphabet)]
			continue
		}
		out[i] = keyAlphabet[num.Int64()]
	}
	return string(out)
}

// GenerateAccessKeyPair follows MCMS V5 convention: ak_<20 chars> and sk_<40 chars>.
func GenerateAccessKeyPair() (accessKeyID, secretKey string) {
	return "ak_" + randomAlphaNum(20), "sk_" + randomAlphaNum(40)
}

// ParsePermissions decodes the JSON permission array stored on OpenApiKey.
func ParsePermissions(raw string) []string {
	var list []string
	if strings.TrimSpace(raw) == "" {
		return list
	}
	_ = json.Unmarshal([]byte(raw), &list)
	return list
}

// OpenApiAuthMiddleware authenticates /api/open/v1/* requests using X-Access-Key + X-Secret-Key,
// checks the required permission code, records OpenApiLog, and updates key usage statistics.
func OpenApiAuthMiddleware(db *gorm.DB, requiredPerm string) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		ak := strings.TrimSpace(c.GetHeader("X-Access-Key"))
		sk := strings.TrimSpace(c.GetHeader("X-Secret-Key"))
		clientIP := c.ClientIP()

		recordLog := func(keyName string, status int, errMsg string) {
			_ = db.Create(&model.OpenApiLog{
				AccessKeyID: ak,
				KeyName:     keyName,
				Method:      c.Request.Method,
				Endpoint:    c.Request.URL.Path,
				StatusCode:  status,
				DurationMs:  time.Since(start).Milliseconds(),
				ClientIP:    clientIP,
				ErrorMsg:    errMsg,
				CreatedAt:   time.Now().UTC(),
			}).Error
		}

		if ak == "" || sk == "" {
			recordLog("", http.StatusUnauthorized, "missing X-Access-Key or X-Secret-Key")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "missing X-Access-Key or X-Secret-Key header",
				"data":    nil,
			})
			return
		}

		var key model.OpenApiKey
		if err := db.Where("access_key_id = ?", ak).First(&key).Error; err != nil {
			recordLog("", http.StatusUnauthorized, "invalid access key")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "invalid access key",
				"data":    nil,
			})
			return
		}

		if !key.Enabled {
			recordLog(key.Name, http.StatusUnauthorized, "access key disabled")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "access key disabled",
				"data":    nil,
			})
			return
		}

		if key.ExpiresAt != nil && time.Now().UTC().After(*key.ExpiresAt) {
			recordLog(key.Name, http.StatusUnauthorized, "access key expired")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "access key expired",
				"data":    nil,
			})
			return
		}

		if !VerifyPassword(sk, key.SecretHash) {
			recordLog(key.Name, http.StatusUnauthorized, "invalid secret key")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "invalid secret key",
				"data":    nil,
			})
			return
		}

		if requiredPerm != "" {
			perms := ParsePermissions(key.Permissions)
			allowed := false
			for _, p := range perms {
				if p == requiredPerm || p == "*" {
					allowed = true
					break
				}
			}
			if !allowed {
				recordLog(key.Name, http.StatusForbidden, "permission denied: "+requiredPerm)
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"code":    403,
					"message": "access key lacks permission: " + requiredPerm,
					"data":    nil,
				})
				return
			}
		}

		c.Set("openApiKey", &key)
		c.Next()

		now := time.Now().UTC()
		_ = db.Model(&model.OpenApiKey{}).Where("id = ?", key.ID).Updates(map[string]any{
			"call_count":   gorm.Expr("call_count + 1"),
			"last_used_at": now,
			"last_used_ip": clientIP,
		}).Error

		recordLog(key.Name, c.Writer.Status(), "")
	}
}
