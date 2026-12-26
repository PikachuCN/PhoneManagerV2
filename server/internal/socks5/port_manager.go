package socks5

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

type portListener struct {
	cfg         model.DeviceProxyPort
	deviceUUID  string
	ln          net.Listener
	activeConns atomic.Int64
	closed      atomic.Bool
}

// PortTestResult holds the live end-to-end exit IP test result through a device's 4G tunnel.
type PortTestResult struct {
	Success   bool   `json:"success"`
	DeviceID  uint   `json:"deviceId"`
	ExitIP    string `json:"exitIp"`
	ISP       string `json:"isp"`
	Location  string `json:"location"`
	LatencyMs int64  `json:"latencyMs"`
	ProbeURL  string `json:"probeUrl"`
	Error     string `json:"error,omitempty"`
}

// PortManager dynamically manages dedicated per-device SOCKS5 listeners (port pool 10000-19999).
type PortManager struct {
	db             *gorm.DB
	hub            *tunnel.Hub
	unified        *Server
	cfg            config.Socks5Config
	geo            *netiputil.GeoResolver
	probeEndpoints []string

	mu        sync.RWMutex
	listeners map[uint]*portListener // deviceID -> active listener
	byPort    map[int]uint           // port -> deviceID
}

func NewPortManager(db *gorm.DB, hub *tunnel.Hub, unified *Server, cfg config.Socks5Config) *PortManager {
	return &PortManager{
		db:        db,
		hub:       hub,
		unified:   unified,
		cfg:       cfg,
		listeners: make(map[uint]*portListener),
		byPort:    make(map[int]uint),
	}
}

// SetGeoResolver attaches the offline OwnCore GeoIP/ASN/QQWry resolver for exit IP enrichment.
func (m *PortManager) SetGeoResolver(geo *netiputil.GeoResolver) {
	m.geo = geo
}

// SetProbeEndpoints overrides the plain-text public IP probe URLs (used in tests).
func (m *PortManager) SetProbeEndpoints(endpoints []string) {
	m.probeEndpoints = append([]string(nil), endpoints...)
}

// SyncAllFromDB starts listeners for all enabled DeviceProxyPort rows at server boot.
func (m *PortManager) SyncAllFromDB() error {
	if !m.cfg.Enabled {
		return nil
	}
	var ports []model.DeviceProxyPort
	if err := m.db.Where("enabled = ?", true).Find(&ports).Error; err != nil {
		return err
	}
	for _, p := range ports {
		_ = m.StartPort(p)
	}
	return nil
}

// StartPort binds and starts a dedicated SOCKS5 TCP listener for the specified device port config.
func (m *PortManager) StartPort(portCfg model.DeviceProxyPort) error {
	if !m.cfg.Enabled {
		return nil
	}
	var dev model.Device
	if err := m.db.First(&dev, portCfg.DeviceID).Error; err != nil {
		return fmt.Errorf("device %d not found: %w", portCfg.DeviceID, err)
	}

	// Stop existing listener for this device first if running
	m.StopPort(portCfg.DeviceID)

	m.mu.Lock()
	if owner, occupied := m.byPort[portCfg.Port]; occupied && owner != portCfg.DeviceID {
		m.mu.Unlock()
		return fmt.Errorf("port %d is already in use by device %d", portCfg.Port, owner)
	}
	m.mu.Unlock()

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", portCfg.Port))
	if err != nil {
		return fmt.Errorf("listen dedicated socks5 port %d: %w", portCfg.Port, err)
	}

	pl := &portListener{
		cfg:        portCfg,
		deviceUUID: dev.DeviceUUID,
		ln:         ln,
	}

	m.mu.Lock()
	m.listeners[portCfg.DeviceID] = pl
	m.byPort[portCfg.Port] = portCfg.DeviceID
	m.mu.Unlock()

	go m.acceptDedicatedLoop(pl)
	return nil
}

// StopPort immediately stops and unbinds a device's dedicated SOCKS5 port listener.
func (m *PortManager) StopPort(deviceID uint) {
	m.mu.Lock()
	pl, ok := m.listeners[deviceID]
	if ok {
		delete(m.listeners, deviceID)
		delete(m.byPort, pl.cfg.Port)
	}
	m.mu.Unlock()

	if ok && pl != nil {
		pl.closed.Store(true)
		_ = pl.ln.Close()
	}
}

// CloseAll shuts down all active dedicated port listeners.
func (m *PortManager) CloseAll() {
	m.mu.Lock()
	list := make([]*portListener, 0, len(m.listeners))
	for _, pl := range m.listeners {
		list = append(list, pl)
	}
	m.listeners = make(map[uint]*portListener)
	m.byPort = make(map[int]uint)
	m.mu.Unlock()

	for _, pl := range list {
		pl.closed.Store(true)
		_ = pl.ln.Close()
	}
}

// IsListening reports whether a dedicated listener is live for deviceID and returns its active connection count.
func (m *PortManager) IsListening(deviceID uint) (bool, int64) {
	m.mu.RLock()
	pl, ok := m.listeners[deviceID]
	m.mu.RUnlock()
	if !ok || pl.closed.Load() {
		return false, 0
	}
	return true, pl.activeConns.Load()
}

// ActivePortCount returns the count of live dedicated SOCKS5 listeners.
func (m *PortManager) ActivePortCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.listeners)
}

// TotalActiveConns returns total active connections across all dedicated port listeners.
func (m *PortManager) TotalActiveConns() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var total int64
	for _, pl := range m.listeners {
		total += pl.activeConns.Load()
	}
	return total
}

// FindFreePort allocates the next unused port in [PortPoolMin, PortPoolMax].
func (m *PortManager) FindFreePort() (int, error) {
	var usedPorts []int
	m.db.Model(&model.DeviceProxyPort{}).Pluck("port", &usedPorts)
	used := make(map[int]bool, len(usedPorts))
	for _, p := range usedPorts {
		used[p] = true
	}

	m.mu.RLock()
	for p := range m.byPort {
		used[p] = true
	}
	m.mu.RUnlock()

	for port := m.cfg.PortPoolMin; port <= m.cfg.PortPoolMax; port++ {
		if !used[port] {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free port available in pool %d-%d", m.cfg.PortPoolMin, m.cfg.PortPoolMax)
}

// AssignPort creates or updates a dedicated SOCKS5 port for a device and starts it if enabled.
func (m *PortManager) AssignPort(deviceID uint, preferredPort int, authRequired bool, username, password, ipWhitelist, netPolicy string, enabled bool) (*model.DeviceProxyPort, error) {
	var dev model.Device
	if err := m.db.First(&dev, deviceID).Error; err != nil {
		return nil, fmt.Errorf("device %d not found", deviceID)
	}

	var existing model.DeviceProxyPort
	err := m.db.Where("device_id = ?", deviceID).First(&existing).Error
	isNew := errors.Is(err, gorm.ErrRecordNotFound)

	port := preferredPort
	if port <= 0 {
		if !isNew && existing.Port > 0 {
			port = existing.Port
		} else {
			p, pErr := m.FindFreePort()
			if pErr != nil {
				return nil, pErr
			}
			port = p
		}
	} else {
		// Conflict check against other devices
		var conflict model.DeviceProxyPort
		if err := m.db.Where("port = ? AND device_id <> ?", port, deviceID).First(&conflict).Error; err == nil {
			return nil, fmt.Errorf("端口 %d 已被设备 #%d 占用", port, conflict.DeviceID)
		}
	}

	if netPolicy == "" {
		netPolicy = "cellular_strict"
	}
	if authRequired && username == "" {
		username = fmt.Sprintf("dev%d", deviceID)
	}

	if isNew {
		existing = model.DeviceProxyPort{
			DeviceID:      deviceID,
			Port:          port,
			Enabled:       enabled,
			AuthRequired:  authRequired,
			Username:      username,
			Password:      password,
			IPWhitelist:   ipWhitelist,
			NetworkPolicy: netPolicy,
		}
		if err := m.db.Create(&existing).Error; err != nil {
			return nil, err
		}
	} else {
		existing.Port = port
		existing.Enabled = enabled
		existing.AuthRequired = authRequired
		existing.Username = username
		existing.Password = password
		existing.IPWhitelist = ipWhitelist
		existing.NetworkPolicy = netPolicy
		if err := m.db.Save(&existing).Error; err != nil {
			return nil, err
		}
	}

	if existing.Enabled {
		if err := m.StartPort(existing); err != nil {
			return &existing, err
		}
	} else {
		m.StopPort(deviceID)
	}
	return &existing, nil
}

func (m *PortManager) acceptDedicatedLoop(pl *portListener) {
	for {
		conn, err := pl.ln.Accept()
		if err != nil {
			if pl.closed.Load() {
				return
			}
			continue
		}
		go m.handleDedicatedConn(pl, conn)
	}
}

func (m *PortManager) handleDedicatedConn(pl *portListener, conn net.Conn) {
	defer conn.Close()
	start := time.Now()
	clientIP := extractRemoteIP(conn.RemoteAddr())

	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	methods, err := readMethods(conn)
	if err != nil {
		return
	}

	// IP whitelist check first
	if strings.TrimSpace(pl.cfg.IPWhitelist) != "" && !MatchIPWhitelist(clientIP, pl.cfg.IPWhitelist, false) {
		_, _ = conn.Write([]byte{Version5, AuthNoAccept})
		m.unified.recordAccessLog(0, "", pl.cfg.DeviceID, pl.cfg.Port, clientIP, "", 0, "auth_failed", "IP not in port whitelist", 0, 0, start)
		return
	}

	if pl.cfg.AuthRequired && pl.cfg.Username != "" {
		if !hasMethod(methods, AuthUserPass) {
			_, _ = conn.Write([]byte{Version5, AuthNoAccept})
			return
		}
		if _, err := conn.Write([]byte{Version5, AuthUserPass}); err != nil {
			return
		}
		u, p, err := readUserPassAuth(conn)
		if err != nil || u != pl.cfg.Username || p != pl.cfg.Password {
			_ = writeUserPassReply(conn, 0x01)
			m.unified.recordAccessLog(0, u, pl.cfg.DeviceID, pl.cfg.Port, clientIP, "", 0, "auth_failed", "invalid dedicated port credentials", 0, 0, start)
			return
		}
		if err := writeUserPassReply(conn, 0x00); err != nil {
			return
		}
	} else {
		if !hasMethod(methods, AuthNone) {
			_, _ = conn.Write([]byte{Version5, AuthNoAccept})
			return
		}
		if _, err := conn.Write([]byte{Version5, AuthNone}); err != nil {
			return
		}
	}

	req, repCode, err := readConnectRequest(conn)
	if err != nil {
		_ = writeReply(conn, repCode)
		return
	}

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(pl.cfg.NetworkPolicy)
	remoteStream, err := m.hub.DialDeviceProxy(dialCtx, pl.deviceUUID, netPolicy, req.Host, req.Port)
	cancel()
	if err != nil {
		_ = writeReply(conn, RepHostUnreachable)
		m.unified.recordAccessLog(0, pl.cfg.Username, pl.cfg.DeviceID, pl.cfg.Port, clientIP, req.Host, int(req.Port), "dial_failed", err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	if err := writeReply(conn, RepSuccess); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})

	pl.activeConns.Add(1)
	tx, rx := relayBidirectional(conn, remoteStream)
	pl.activeConns.Add(-1)

	m.unified.totalTx.Add(tx)
	m.unified.totalRx.Add(rx)
	m.unified.updateTrafficCounters(0, pl.cfg.DeviceID, pl.cfg.ID, tx, rx)
	m.unified.recordAccessLog(0, pl.cfg.Username, pl.cfg.DeviceID, pl.cfg.Port, clientIP, req.Host, int(req.Port), "ok", "", tx, rx, start)
}

// TestDeviceExit performs a live end-to-end parallel plain-text public IP race (OwnCore.Ping strategy)
// routed directly through the phone's Smux v2 PROXY_TCP stream (forcing cellular_strict unless overridden),
// followed by instant offline GeoIP / ASN / QQWry location and carrier enrichment.
func (m *PortManager) TestDeviceExit(ctx context.Context, deviceID uint, netPolicyStr string) (*PortTestResult, error) {
	var dev model.Device
	if err := m.db.First(&dev, deviceID).Error; err != nil {
		return nil, fmt.Errorf("device %d not found", deviceID)
	}
	if !m.hub.IsOnline(dev.DeviceUUID) {
		return &PortTestResult{
			Success:  false,
			DeviceID: deviceID,
			Error:    "设备隧道未在线",
		}, nil
	}

	if netPolicyStr == "" {
		var portCfg model.DeviceProxyPort
		if err := m.db.Where("device_id = ?", deviceID).First(&portCfg).Error; err == nil && portCfg.NetworkPolicy != "" {
			netPolicyStr = portCfg.NetworkPolicy
		} else {
			netPolicyStr = "cellular_strict"
		}
	}
	netPolicy := tunnel.ParseNetPolicy(netPolicyStr)

	endpoints := m.probeEndpoints
	if len(endpoints) == 0 {
		endpoints = netiputil.DefaultPublicIPEndpoints()
	}

	start := time.Now()
	dialFn := func(dialCtx context.Context, _, addr string) (net.Conn, error) {
		host, portStr, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			return nil, splitErr
		}
		portNum, pErr := strconv.Atoi(portStr)
		if pErr != nil || portNum <= 0 || portNum > 65535 {
			return nil, fmt.Errorf("invalid port %q", portStr)
		}
		return m.hub.DialDeviceProxy(dialCtx, dev.DeviceUUID, netPolicy, host, uint16(portNum))
	}

	exitIP, winEndpoint, err := netiputil.DetectPublicIPViaDialer(ctx, dialFn, endpoints)
	if err != nil {
		return &PortTestResult{
			Success:  false,
			DeviceID: deviceID,
			Error:    err.Error(),
		}, nil
	}
	latency := time.Since(start).Milliseconds()

	var location, isp string
	var riskScore int
	var riskLevel string
	if m.geo != nil {
		info := m.geo.LookupIP(exitIP)
		location = info.LocationDisplay
		isp = info.ISPDisplay
		riskScore = info.RiskScore
		riskLevel = info.RiskLevel
	} else {
		isp = netiputil.IdentifyCarrier(exitIP, 0, "")
		riskScore = 10
		riskLevel = "low"
	}

	now := time.Now().UTC()
	_ = m.db.Model(&model.DeviceProxyPort{}).Where("device_id = ?", deviceID).Updates(map[string]any{
		"last_exit_ip":       exitIP,
		"last_exit_location": location,
		"last_exit_isp":      isp,
		"last_latency_ms":    latency,
		"last_tested_at":     now,
	}).Error

	devUpdates := map[string]any{
		"public_ip":            exitIP,
		"public_ip_checked_at": now,
		"public_ip_risk_score": riskScore,
		"public_ip_risk_level": riskLevel,
	}
	if location != "" {
		devUpdates["public_ip_location"] = location
	}
	if isp != "" {
		devUpdates["public_ip_isp"] = isp
	}
	_ = m.db.Model(&model.Device{}).Where("id = ?", deviceID).Updates(devUpdates).Error

	return &PortTestResult{
		Success:   true,
		DeviceID:  deviceID,
		ExitIP:    exitIP,
		ISP:       isp,
		Location:  location,
		LatencyMs: latency,
		ProbeURL:  winEndpoint,
	}, nil
}
