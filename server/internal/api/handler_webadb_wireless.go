package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/remote"
)

func boolOrDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

// handleCreateWirelessAdbPairSession starts a 90s QR wireless debugging pairing session and
// instructs the online Agent to start NsdManager discovery for _adb-tls-pairing._tcp & _adb-tls-connect._tcp.
// POST /api/v1/devices/:id/webadb/pair-session
func (s *Server) handleCreateWirelessAdbPairSession(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.wirelessAdb == nil {
		ServerError(c, "无线调试配对服务未初始化")
		return
	}

	var req struct {
		AutoGrantPermissions *bool `json:"autoGrantPermissions"`
		AutoSwitchTcpip5555  *bool `json:"autoSwitchTcpip5555"`
		OpenSettings         *bool `json:"openSettings"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "配对会话参数格式错误")
		return
	}

	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		Fail(c, http.StatusConflict, 409, "设备当前不在线，请先确认手机端 Agent 已上线后再发起无线调试配对")
		return
	}

	sess, err := s.wirelessAdb.CreatePairSession(dev, remote.CreatePairSessionOptions{
		AutoGrantPermissions: boolOrDefault(req.AutoGrantPermissions, true),
		AutoSwitchTcpip5555:  boolOrDefault(req.AutoSwitchTcpip5555, true),
		OpenSettings:         boolOrDefault(req.OpenSettings, false),
	})
	if err != nil {
		Fail(c, http.StatusBadGateway, 502, err.Error())
		return
	}
	OK(c, sess)
}

// handleGetWirelessAdbPairSession returns the current status snapshot of a QR/code pairing session.
// GET /api/v1/devices/:id/webadb/pair-session/:sessionId
func (s *Server) handleGetWirelessAdbPairSession(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.wirelessAdb == nil {
		ServerError(c, "无线调试配对服务未初始化")
		return
	}

	sessionID := strings.TrimSpace(c.Param("sessionId"))
	if sessionID == "" {
		BadRequest(c, "配对会话 ID 不能为空")
		return
	}
	sess, found := s.wirelessAdb.GetSession(dev.ID, sessionID)
	if !found {
		NotFound(c, "配对会话不存在或已过期清理")
		return
	}
	OK(c, sess)
}

// handleCancelWirelessAdbPairSession cancels a pairing session and sends stop_wireless_adb_pair_watch to Agent.
// DELETE /api/v1/devices/:id/webadb/pair-session/:sessionId
func (s *Server) handleCancelWirelessAdbPairSession(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.wirelessAdb == nil {
		ServerError(c, "无线调试配对服务未初始化")
		return
	}

	sessionID := strings.TrimSpace(c.Param("sessionId"))
	if sessionID == "" {
		BadRequest(c, "配对会话 ID 不能为空")
		return
	}
	s.wirelessAdb.CancelSession(dev, sessionID)
	OK(c, gin.H{"cancelled": true})
}

// handlePairWirelessAdbByCode pairs with an Android 11+ device using manual pairingPort + 6-digit pairingCode.
// POST /api/v1/devices/:id/webadb/pair-code
func (s *Server) handlePairWirelessAdbByCode(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.wirelessAdb == nil {
		ServerError(c, "无线调试配对服务未初始化")
		return
	}

	var req struct {
		PairingPort          int    `json:"pairingPort"`
		PairingCode          string `json:"pairingCode"`
		ConnectPort          int    `json:"connectPort"`
		AutoGrantPermissions *bool  `json:"autoGrantPermissions"`
		AutoSwitchTcpip5555  *bool  `json:"autoSwitchTcpip5555"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "配对码参数格式错误")
		return
	}
	if req.PairingPort <= 0 || req.PairingPort > 65535 {
		BadRequest(c, "配对端口 pairingPort 无效（须在 1~65535 之间）")
		return
	}
	if strings.TrimSpace(req.PairingCode) == "" {
		BadRequest(c, "6 位配对码 pairingCode 不能为空")
		return
	}
	if req.ConnectPort < 0 || req.ConnectPort > 65535 {
		BadRequest(c, "无线调试主端口 connectPort 无效")
		return
	}
	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		Fail(c, http.StatusConflict, 409, "设备当前不在线，无法通过反向隧道连接手机配对端口")
		return
	}

	sess, err := s.wirelessAdb.PairByCode(c.Request.Context(), dev, remote.PairByCodeOptions{
		PairingPort:          req.PairingPort,
		PairingCode:          strings.TrimSpace(req.PairingCode),
		ConnectPort:          req.ConnectPort,
		AutoGrantPermissions: boolOrDefault(req.AutoGrantPermissions, true),
		AutoSwitchTcpip5555:  boolOrDefault(req.AutoSwitchTcpip5555, true),
	})
	if err != nil {
		Fail(c, http.StatusBadGateway, 502, err.Error())
		return
	}
	OK(c, sess)
}

// handleRunWirelessAdbAutoSetup connects via persisted TLS cert or tcpip:5555 and runs permission
// grants + optional tcpip:5555 switch on demand (e.g., after enabling HyperOS Security Settings).
// POST /api/v1/devices/:id/webadb/auto-setup
func (s *Server) handleRunWirelessAdbAutoSetup(c *gin.Context) {
	ua := getUserAccess(c)
	id, ok := parseUintParam(c, "id")
	if !ok {
		BadRequest(c, "无效的设备 ID")
		return
	}
	dev, allowed := auth.CanAccessDevice(s.db, ua.Scope, id)
	if !allowed {
		Forbidden(c, "设备不存在或无权访问")
		return
	}
	if s.wirelessAdb == nil {
		ServerError(c, "无线调试配对服务未初始化")
		return
	}

	var req struct {
		Port             int   `json:"port"`
		GrantPermissions *bool `json:"grantPermissions"`
		SwitchTcpip5555  *bool `json:"switchTcpip5555"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, "自动配置参数格式错误")
		return
	}
	if req.Port < 0 || req.Port > 65535 {
		BadRequest(c, "ADB 端口 port 无效")
		return
	}
	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		Fail(c, http.StatusConflict, 409, "设备当前不在线，无法执行远程 ADB 自动配置")
		return
	}

	res, err := s.wirelessAdb.RunAutoSetupOnDevice(c.Request.Context(), dev, remote.AutoSetupOptions{
		Port:             req.Port,
		GrantPermissions: boolOrDefault(req.GrantPermissions, true),
		SwitchTcpip5555:  boolOrDefault(req.SwitchTcpip5555, true),
	})
	if err != nil {
		Fail(c, http.StatusBadGateway, 502, err.Error())
		return
	}
	OK(c, res)
}
