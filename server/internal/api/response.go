package api

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/netdiag"
)

// Envelope is the uniform JSON response wrapper across all PhoneManager v2 APIs.
type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

// PageData is the standard paginated list payload inside Envelope.Data.
type PageData struct {
	List     any   `json:"list"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"pageSize"`
}

func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Envelope{
		Code:    0,
		Message: "ok",
		Data:    data,
	})
}

func OKMsg(c *gin.Context, msg string, data any) {
	c.JSON(http.StatusOK, Envelope{
		Code:    0,
		Message: msg,
		Data:    data,
	})
}

func Fail(c *gin.Context, httpStatus int, code int, msg string) {
	c.JSON(httpStatus, Envelope{
		Code:    code,
		Message: msg,
		Data:    nil,
	})
}

func BadRequest(c *gin.Context, msg string) {
	Fail(c, http.StatusBadRequest, 400, msg)
}

func Unauthorized(c *gin.Context, msg string) {
	Fail(c, http.StatusUnauthorized, 401, msg)
}

func Forbidden(c *gin.Context, msg string) {
	Fail(c, http.StatusForbidden, 403, msg)
}

func NotFound(c *gin.Context, msg string) {
	Fail(c, http.StatusNotFound, 404, msg)
}

func ServerError(c *gin.Context, msg string) {
	Fail(c, http.StatusInternalServerError, 500, msg)
}

// parsePagination reads Ant Design Pro (`current` / `page`) and `pageSize` query parameters.
func parsePagination(c *gin.Context) (page, pageSize, offset int) {
	page = 1
	pageSize = 20
	if p := c.Query("page"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			page = n
		}
	} else if cur := c.Query("current"); cur != "" {
		if n, err := strconv.Atoi(cur); err == nil && n > 0 {
			page = n
		}
	}
	if ps := c.Query("pageSize"); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil && n > 0 {
			pageSize = n
		}
	}
	if pageSize > 500 {
		pageSize = 500
	}
	offset = (page - 1) * pageSize
	return page, pageSize, offset
}

func parseUintParam(c *gin.Context, name string) (uint, bool) {
	v, err := strconv.ParseUint(strings.TrimSpace(c.Param(name)), 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return uint(v), true
}

func externalBaseURL(c *gin.Context, configured string) string {
	cfgURL := strings.TrimRight(strings.TrimSpace(configured), "/")
	if cfgURL != "" && !netdiag.IsLoopbackHost(cfgURL) {
		return cfgURL
	}

	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(c.Request.Host)
	}
	if host != "" && !netdiag.IsLoopbackHost(host) {
		return scheme + "://" + host
	}

	// Substitute loopback host (localhost / 127.0.0.1 / [::1]) with recommended non-loopback LAN IP
	if lanIP := netdiag.BestNonLoopbackHost(); lanIP != "" {
		port := extractHostPort(host)
		if port == "" && cfgURL != "" {
			if p := netdiag.ExtractPort(cfgURL); p > 0 {
				port = strconv.Itoa(p)
			}
		}
		if port != "" && !((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
			return scheme + "://" + net.JoinHostPort(lanIP, port)
		}
		if strings.Contains(lanIP, ":") {
			return scheme + "://[" + lanIP + "]"
		}
		return scheme + "://" + lanIP
	}

	if cfgURL != "" {
		return cfgURL
	}
	return scheme + "://" + host
}

func extractHostPort(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if _, p, err := net.SplitHostPort(host); err == nil {
		return p
	}
	return ""
}
