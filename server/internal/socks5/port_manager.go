package socks5

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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
	cfgMu       sync.RWMutex
	cfg         model.DeviceProxyPort
	deviceUUID  string
	ln          net.Listener
	activeConns atomic.Int64
	closed      atomic.Bool

	dialErrMu   sync.Mutex
	lastDialErr error
}

func (pl *portListener) getConfig() model.DeviceProxyPort {
	pl.cfgMu.RLock()
	defer pl.cfgMu.RUnlock()
	return pl.cfg
}

func (pl *portListener) setConfig(cfg model.DeviceProxyPort) {
	pl.cfgMu.Lock()
	pl.cfg = cfg
	pl.cfgMu.Unlock()
}

func (pl *portListener) getDeviceUUID() string {
	pl.cfgMu.RLock()
	defer pl.cfgMu.RUnlock()
	return pl.deviceUUID
}

func (pl *portListener) setDeviceUUID(uuid string) {
	pl.cfgMu.Lock()
	pl.deviceUUID = uuid
	pl.cfgMu.Unlock()
}

func (pl *portListener) setLastDialError(err error) {
	pl.dialErrMu.Lock()
	pl.lastDialErr = err
	pl.dialErrMu.Unlock()
}

func (pl *portListener) popLastDialError() error {
	pl.dialErrMu.Lock()
	err := pl.lastDialErr
	pl.lastDialErr = nil
	pl.dialErrMu.Unlock()
	return err
}

// DiagnosticStep represents one stage in the 4-step closed-loop proxy diagnostic check.
type DiagnosticStep struct {
	Key        string `json:"key"`        // local_port | tunnel | cellular_exit | target_url
	Title      string `json:"title"`
	Status     string `json:"status"`     // ok | failed | warning | skipped
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail"`
}

// ProxyTestOptions configures a single-device or batch 4G/5G proxy diagnostic run.
type ProxyTestOptions struct {
	Protocol      string `json:"protocol"`      // "socks5" (default) | "http"
	NetworkPolicy string `json:"networkPolicy"` // optional override
	TargetURL     string `json:"targetUrl"`     // optional http:// or https:// target website
}

// PortTestResult holds the live end-to-end 4-step diagnostic and exit IP test result.
type PortTestResult struct {
	Success         bool             `json:"success"`
	DeviceID        uint             `json:"deviceId"`
	DeviceName      string           `json:"deviceName,omitempty"`
	Port            int              `json:"port"`
	Listening       bool             `json:"listening"`
	Protocol        string           `json:"protocol"`
	NetworkPolicy   string           `json:"networkPolicy"`
	ExitIP          string           `json:"exitIp"`
	ISP             string           `json:"isp"`
	Location        string           `json:"location"`
	LatencyMs       int64            `json:"latencyMs"`
	ProbeURL        string           `json:"probeUrl"`
	ServerPublicIP  string           `json:"serverPublicIp,omitempty"`
	IPIsolated      bool             `json:"ipIsolated"`
	TargetURL       string           `json:"targetUrl,omitempty"`
	TargetStatus    int              `json:"targetStatus,omitempty"`
	TargetLatencyMs int64            `json:"targetLatencyMs,omitempty"`
	TargetBytes     int64            `json:"targetBytes,omitempty"`
	TargetError     string           `json:"targetError,omitempty"`
	ErrorCode       string           `json:"errorCode,omitempty"`
	Error           string           `json:"error,omitempty"`
	Steps           []DiagnosticStep `json:"steps"`
}

// BatchPortTestResult summarizes concurrent multi-device 4G/5G proxy diagnostic results.
type BatchPortTestResult struct {
	Total      int               `json:"total"`
	Succeeded  int               `json:"succeeded"`
	Failed     int               `json:"failed"`
	DurationMs int64             `json:"durationMs"`
	Results    []*PortTestResult `json:"results"`
}

// PortManager dynamically manages dedicated per-device SOCKS5 + HTTP/HTTPS Mixed-Port listeners (port pool 10000-19999).
type PortManager struct {
	db             *gorm.DB
	hub            *tunnel.Hub
	unified        *Server
	quota          QuotaChecker
	cfg            config.Socks5Config
	geo            *netiputil.GeoResolver
	probeEndpoints []string

	allocMu sync.Mutex

	policyMu     sync.RWMutex
	policyLoaded bool
	cachedPolicy DedicatedProxyPolicy

	serverIPMu        sync.Mutex
	cachedServerIP    string
	serverIPCheckedAt time.Time
	serverIPOverride  string
	serverIPProbing   atomic.Bool

	clientIPMu       sync.RWMutex
	clientIPResolver func(net.Addr) string

	mu        sync.RWMutex
	listeners map[uint]*portListener // deviceID -> active listener
	byPort    map[int]uint           // port -> deviceID
}

func NewPortManager(db *gorm.DB, hub *tunnel.Hub, unified *Server, cfg config.Socks5Config) *PortManager {
	if cfg.PortPoolMin <= 0 {
		cfg.PortPoolMin = 10000
	}
	if cfg.PortPoolMax < cfg.PortPoolMin {
		cfg.PortPoolMax = cfg.PortPoolMin + 9999
	}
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

// SetQuotaChecker attaches a TrafficQuotaGuard to enforce per-device daily/monthly traffic limits.
func (m *PortManager) SetQuotaChecker(q QuotaChecker) {
	m.quota = q
}

// SetProbeEndpoints overrides the plain-text public IP probe URLs (used in tests).
func (m *PortManager) SetProbeEndpoints(endpoints []string) {
	m.probeEndpoints = append([]string(nil), endpoints...)
}

// SetServerPublicIP overrides the cached server public IP (used in tests to verify ipIsolated without external network calls).
func (m *PortManager) SetServerPublicIP(ip string) {
	m.serverIPMu.Lock()
	m.serverIPOverride = strings.TrimSpace(ip)
	m.cachedServerIP = m.serverIPOverride
	m.serverIPCheckedAt = time.Now()
	m.serverIPMu.Unlock()
}

// SetClientIPResolver installs an optional remote-address extractor (used in security tests to simulate public/CGNAT/LAN client IPs).
func (m *PortManager) SetClientIPResolver(fn func(net.Addr) string) {
	m.clientIPMu.Lock()
	m.clientIPResolver = fn
	m.clientIPMu.Unlock()
}

func (m *PortManager) resolveClientIP(addr net.Addr) string {
	m.clientIPMu.RLock()
	fn := m.clientIPResolver
	m.clientIPMu.RUnlock()
	if fn != nil {
		return fn(addr)
	}
	return extractRemoteIP(addr)
}

// GetPolicy returns the active global dedicated port policy from memory cache (lazy-initializing into SystemSetting on first access).
func (m *PortManager) GetPolicy() DedicatedProxyPolicy {
	m.policyMu.RLock()
	if m.policyLoaded {
		p := m.cachedPolicy
		m.policyMu.RUnlock()
		return p
	}
	m.policyMu.RUnlock()

	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	if m.policyLoaded {
		return m.cachedPolicy
	}

	var row model.SystemSetting
	err := m.db.Where(&model.SystemSetting{Key: DedicatedPolicySettingKey}).First(&row).Error
	if err == nil && strings.TrimSpace(row.Value) != "" {
		var parsed DedicatedProxyPolicy
		if uErr := json.Unmarshal([]byte(row.Value), &parsed); uErr == nil {
			hadPwd := parsed.UnifiedPassword != ""
			norm, nErr := NormalizeDedicatedPolicy(parsed, parsed.UnifiedPassword)
			if nErr != nil {
				norm = DefaultDedicatedProxyPolicy()
				hadPwd = false
			}
			if !hadPwd {
				_ = m.persistPolicyLocked(norm)
			}
			m.cachedPolicy = norm
			m.policyLoaded = true
			return norm
		}
	}

	def := DefaultDedicatedProxyPolicy()
	_ = m.persistPolicyLocked(def)
	m.cachedPolicy = def
	m.policyLoaded = true
	return def
}

// SavePolicy validates, persists, and hot-reloads the global dedicated port policy.
func (m *PortManager) SavePolicy(next DedicatedProxyPolicy) (DedicatedProxyPolicy, error) {
	cur := m.GetPolicy()
	norm, err := NormalizeDedicatedPolicy(next, cur.UnifiedPassword)
	if err != nil {
		return cur, err
	}

	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	if err := m.persistPolicyLocked(norm); err != nil {
		return cur, err
	}
	m.cachedPolicy = norm
	m.policyLoaded = true
	return norm, nil
}

func (m *PortManager) persistPolicyLocked(p DedicatedProxyPolicy) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var existing model.SystemSetting
	if err := m.db.Where(&model.SystemSetting{Key: DedicatedPolicySettingKey}).First(&existing).Error; err == nil {
		return m.db.Model(&existing).Updates(map[string]any{
			"value":       string(raw),
			"description": "4G/5G 专属代理端口全局默认接入策略",
			"updated_at":  now,
		}).Error
	}
	return m.db.Create(&model.SystemSetting{
		Key:         DedicatedPolicySettingKey,
		Value:       string(raw),
		Description: "4G/5G 专属代理端口全局默认接入策略",
		UpdatedAt:   now,
	}).Error
}

// ResolvePortAuth resolves a port's live effective authentication parameters against the current global policy.
func (m *PortManager) ResolvePortAuth(portCfg model.DeviceProxyPort) ResolvedPortAuth {
	return ResolvePortAuth(portCfg, m.GetPolicy())
}

// GetCachedServerPublicIP returns the cached server public IP immediately without blocking HTTP handlers,
// triggering an asynchronous background probe if the 30-minute cache is cold or expired.
func (m *PortManager) GetCachedServerPublicIP() string {
	m.serverIPMu.Lock()
	if m.serverIPOverride != "" {
		ip := m.serverIPOverride
		m.serverIPMu.Unlock()
		return ip
	}
	ip := m.cachedServerIP
	fresh := !m.serverIPCheckedAt.IsZero() && time.Since(m.serverIPCheckedAt) < 30*time.Minute
	m.serverIPMu.Unlock()

	if !fresh && len(m.probeEndpoints) == 0 && m.serverIPProbing.CompareAndSwap(false, true) {
		go func() {
			defer m.serverIPProbing.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = m.GetServerPublicIP(ctx)
		}()
	}
	return ip
}

// GetServerPublicIP detects the server's own public IP with a 30-minute cache (failure never blocks proxy testing).
func (m *PortManager) GetServerPublicIP(ctx context.Context) string {
	m.serverIPMu.Lock()
	if m.serverIPOverride != "" {
		ip := m.serverIPOverride
		m.serverIPMu.Unlock()
		return ip
	}
	if !m.serverIPCheckedAt.IsZero() {
		ttl := 30 * time.Minute
		if m.cachedServerIP == "" {
			ttl = 3 * time.Minute
		}
		if time.Since(m.serverIPCheckedAt) < ttl {
			ip := m.cachedServerIP
			m.serverIPMu.Unlock()
			return ip
		}
	}
	m.serverIPMu.Unlock()

	// Avoid external internet calls when custom offline test endpoints are configured without serverIPOverride.
	if len(m.probeEndpoints) > 0 {
		return ""
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	detected, _, err := netiputil.DetectPublicIP(probeCtx)
	if err != nil {
		detected = ""
	}

	m.serverIPMu.Lock()
	if m.serverIPOverride == "" {
		if detected != "" || m.cachedServerIP == "" {
			m.cachedServerIP = detected
		}
		m.serverIPCheckedAt = time.Now()
	}
	res := m.cachedServerIP
	m.serverIPMu.Unlock()
	return res
}

// RefreshListenerConfigsFromDB synchronizes in-memory listener configurations with the latest database rows without dropping sockets.
func (m *PortManager) RefreshListenerConfigsFromDB() {
	var ports []model.DeviceProxyPort
	if err := m.db.Find(&ports).Error; err != nil {
		return
	}
	pMap := make(map[uint]model.DeviceProxyPort, len(ports))
	for _, p := range ports {
		pMap[p.DeviceID] = p
	}

	m.mu.RLock()
	activeIDs := make([]uint, 0, len(m.listeners))
	for devID, pl := range m.listeners {
		if cfg, ok := pMap[devID]; ok && cfg.Port == pl.getConfig().Port && cfg.Enabled {
			pl.setConfig(cfg)
		} else {
			activeIDs = append(activeIDs, devID)
		}
	}
	m.mu.RUnlock()

	for _, devID := range activeIDs {
		if cfg, ok := pMap[devID]; ok && cfg.Enabled {
			_ = m.StartPort(cfg)
		} else {
			m.StopPort(devID)
		}
	}
}

// SyncAllFromDB ensures ports for all active devices (when AutoAssignOnConnect is enabled)
// and starts listeners for all enabled DeviceProxyPort rows at server boot.
func (m *PortManager) SyncAllFromDB() error {
	policy := m.GetPolicy()
	if policy.AutoAssignOnConnect {
		var activeDevices []model.Device
		if err := m.db.Where("status >= 0 AND is_permanently_deleted = ?", false).Order("id ASC").Find(&activeDevices).Error; err == nil {
			for _, d := range activeDevices {
				_, _ = m.EnsureDevicePort(d.ID)
			}
		}
	}

	if !m.cfg.Enabled {
		return nil
	}

	var ports []model.DeviceProxyPort
	if err := m.db.Where("enabled = ?", true).Order("port ASC").Find(&ports).Error; err != nil {
		return err
	}
	for _, p := range ports {
		_ = m.StartPort(p)
	}
	return nil
}

func canBindTCPPort(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func (m *PortManager) isPortFreeForDevice(port int, deviceID uint) bool {
	if port < m.cfg.PortPoolMin || port > m.cfg.PortPoolMax {
		return false
	}
	var conflictCount int64
	m.db.Model(&model.DeviceProxyPort{}).Where("port = ? AND device_id <> ?", port, deviceID).Count(&conflictCount)
	if conflictCount > 0 {
		return false
	}
	m.mu.RLock()
	owner, occupied := m.byPort[port]
	m.mu.RUnlock()
	if occupied && owner != deviceID {
		return false
	}
	if m.cfg.Enabled && (!occupied || owner != deviceID) {
		if !canBindTCPPort(port) {
			return false
		}
	}
	return true
}

func (m *PortManager) preferredOrFreePort(deviceID uint) (int, error) {
	deterministic := m.cfg.PortPoolMin + int(deviceID)
	if m.isPortFreeForDevice(deterministic, deviceID) {
		return deterministic, nil
	}
	return m.FindFreePort()
}

// EnsureDevicePort guarantees a persistent dedicated proxy port exists for deviceID without altering
// an already-assigned port number or its manually configured Enabled flag.
func (m *PortManager) EnsureDevicePort(deviceID uint) (*model.DeviceProxyPort, error) {
	if deviceID == 0 {
		return nil, errors.New("invalid deviceId 0")
	}

	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	var dev model.Device
	if err := m.db.First(&dev, deviceID).Error; err != nil {
		return nil, fmt.Errorf("device %d not found: %w", deviceID, err)
	}
	if dev.Status < 0 || dev.IsPermanentlyDeleted {
		return nil, fmt.Errorf("device %d is disabled", deviceID)
	}

	var existing model.DeviceProxyPort
	if err := m.db.Where("device_id = ?", deviceID).First(&existing).Error; err == nil {
		if existing.Enabled && m.cfg.Enabled {
			_ = m.StartPort(existing)
		}
		return &existing, nil
	}

	policy := m.GetPolicy()
	port, err := m.preferredOrFreePort(deviceID)
	if err != nil {
		return nil, err
	}

	username := ""
	password := ""
	if policy.AuthMode == AuthModeRandomPerPort {
		username = fmt.Sprintf("dev%d", deviceID)
		password = GenerateReadablePassword(8)
	}

	created := model.DeviceProxyPort{
		DeviceID:      deviceID,
		Port:          port,
		Enabled:       policy.DefaultEnabled,
		AuthRequired:  policy.AuthMode != AuthModeNoAuth,
		AuthMode:      AuthModeInherit,
		Username:      username,
		Password:      password,
		NetworkPolicy: policy.DefaultNetPolicy,
	}
	if err := m.db.Create(&created).Error; err != nil {
		// Fallback if concurrent insert hit unique port constraint
		fallbackPort, fErr := m.FindFreePort()
		if fErr != nil {
			return nil, err
		}
		created.Port = fallbackPort
		if err2 := m.db.Create(&created).Error; err2 != nil {
			return nil, err2
		}
	}

	if created.Enabled && m.cfg.Enabled {
		if err := m.StartPort(created); err != nil {
			if fallbackPort, fErr := m.FindFreePort(); fErr == nil && fallbackPort != created.Port {
				created.Port = fallbackPort
				_ = m.db.Model(&created).Update("port", fallbackPort).Error
				_ = m.StartPort(created)
			}
		}
	}
	return &created, nil
}

// EnsureDevicePortIfAuto ensures an existing enabled port is listening, or auto-assigns a new fixed port
// when global AutoAssignOnConnect is enabled.
func (m *PortManager) EnsureDevicePortIfAuto(deviceID uint) {
	if deviceID == 0 {
		return
	}
	var existing model.DeviceProxyPort
	if err := m.db.Where("device_id = ?", deviceID).First(&existing).Error; err == nil {
		if existing.Enabled && m.cfg.Enabled {
			_ = m.StartPort(existing)
		}
		return
	}
	if !m.GetPolicy().AutoAssignOnConnect {
		return
	}
	_, _ = m.EnsureDevicePort(deviceID)
}

// StartPort binds and starts (or hot-updates in place) a dedicated Mixed-Port TCP listener for a device.
func (m *PortManager) StartPort(portCfg model.DeviceProxyPort) error {
	if !m.cfg.Enabled {
		return nil
	}
	var dev model.Device
	if err := m.db.First(&dev, portCfg.DeviceID).Error; err != nil {
		return fmt.Errorf("device %d not found: %w", portCfg.DeviceID, err)
	}
	if dev.Status < 0 || dev.IsPermanentlyDeleted {
		m.StopPort(portCfg.DeviceID)
		return fmt.Errorf("device %d is disabled", portCfg.DeviceID)
	}

	// Hot-update in place if already listening on the exact same TCP port
	m.mu.RLock()
	cur, hasCur := m.listeners[portCfg.DeviceID]
	m.mu.RUnlock()
	if hasCur && cur != nil && !cur.closed.Load() && cur.getConfig().Port == portCfg.Port {
		cur.setConfig(portCfg)
		cur.setDeviceUUID(dev.DeviceUUID)
		return nil
	}

	// Stop existing listener for this device first if bound on a different port
	m.StopPort(portCfg.DeviceID)

	m.mu.Lock()
	if owner, occupied := m.byPort[portCfg.Port]; occupied && owner != portCfg.DeviceID {
		m.mu.Unlock()
		return fmt.Errorf("port %d is already in use by device %d", portCfg.Port, owner)
	}
	m.mu.Unlock()

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", portCfg.Port))
	if err != nil {
		return fmt.Errorf("listen dedicated proxy port %d: %w", portCfg.Port, err)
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

// StopPort immediately stops and unbinds a device's dedicated proxy port listener.
func (m *PortManager) StopPort(deviceID uint) {
	m.mu.Lock()
	pl, ok := m.listeners[deviceID]
	if ok {
		delete(m.listeners, deviceID)
		delete(m.byPort, pl.getConfig().Port)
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

// ActivePortCount returns the count of live dedicated proxy listeners.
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

func (m *PortManager) popListenerDialErr(deviceID uint) error {
	m.mu.RLock()
	pl, ok := m.listeners[deviceID]
	m.mu.RUnlock()
	if !ok || pl == nil {
		return nil
	}
	return pl.popLastDialError()
}

// FindFreePort allocates the next unused port in [PortPoolMin, PortPoolMax] that is free in DB and OS.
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
		if used[port] {
			continue
		}
		if m.cfg.Enabled && !canBindTCPPort(port) {
			continue
		}
		return port, nil
	}
	return 0, fmt.Errorf("no free port available in pool %d-%d", m.cfg.PortPoolMin, m.cfg.PortPoolMax)
}

// AssignPort preserves the legacy method signature, assigning a custom-auth or no-auth dedicated port.
func (m *PortManager) AssignPort(deviceID uint, preferredPort int, authRequired bool, username, password, ipWhitelist, netPolicy string, enabled bool) (*model.DeviceProxyPort, error) {
	mode := AuthModeCustomAuth
	if !authRequired {
		mode = AuthModeNoAuth
	}
	return m.AssignPortWithMode(deviceID, preferredPort, mode, authRequired, username, password, ipWhitelist, netPolicy, enabled)
}

// AssignPortWithMode creates or updates a dedicated Mixed-Port configuration with explicit authMode support.
func (m *PortManager) AssignPortWithMode(deviceID uint, preferredPort int, authMode string, authRequired bool, username, password, ipWhitelist, netPolicy string, enabled bool) (*model.DeviceProxyPort, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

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
			p, pErr := m.preferredOrFreePort(deviceID)
			if pErr != nil {
				return nil, pErr
			}
			port = p
		}
	} else {
		var conflict model.DeviceProxyPort
		if err := m.db.Where("port = ? AND device_id <> ?", port, deviceID).First(&conflict).Error; err == nil {
			return nil, fmt.Errorf("端口 %d 已被设备 #%d 占用", port, conflict.DeviceID)
		}
	}

	policy := m.GetPolicy()
	if strings.TrimSpace(netPolicy) == "" {
		if !isNew && existing.NetworkPolicy != "" {
			netPolicy = existing.NetworkPolicy
		} else {
			netPolicy = policy.DefaultNetPolicy
		}
	}

	mode := strings.ToLower(strings.TrimSpace(authMode))
	switch mode {
	case "", AuthModeInherit:
		mode = AuthModeInherit
		authRequired = policy.AuthMode != AuthModeNoAuth
		if policy.AuthMode == AuthModeRandomPerPort {
			if strings.TrimSpace(username) == "" {
				if !isNew && existing.Username != "" {
					username = existing.Username
				} else {
					username = fmt.Sprintf("dev%d", deviceID)
				}
			}
			if password == "" {
				if !isNew && existing.Password != "" {
					password = existing.Password
				} else {
					password = GenerateReadablePassword(8)
				}
			}
		}
	case AuthModeNoAuth:
		authRequired = false
	case AuthModeLANNoAuth, AuthModeUnifiedAuth:
		authRequired = true
	case AuthModeRandomPerPort:
		authRequired = true
		if strings.TrimSpace(username) == "" {
			username = fmt.Sprintf("dev%d", deviceID)
		}
		if password == "" {
			if !isNew && existing.Password != "" {
				password = existing.Password
			} else {
				password = GenerateReadablePassword(8)
			}
		}
	case AuthModeCustomAuth:
		authRequired = true
		if strings.TrimSpace(username) == "" {
			if !isNew && existing.Username != "" {
				username = existing.Username
			} else {
				username = fmt.Sprintf("dev%d", deviceID)
			}
		}
		if password == "" {
			if !isNew && existing.Password != "" {
				password = existing.Password
			} else {
				password = GenerateReadablePassword(8)
			}
		}
	default:
		return nil, fmt.Errorf("不支持的端口鉴权模式: %s", authMode)
	}

	username = strings.TrimSpace(username)
	ipWhitelist = strings.TrimSpace(ipWhitelist)

	if isNew {
		existing = model.DeviceProxyPort{
			DeviceID:      deviceID,
			Port:          port,
			Enabled:       enabled,
			AuthRequired:  authRequired,
			AuthMode:      mode,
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
		existing.AuthMode = mode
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

func (m *PortManager) handleDedicatedConn(pl *portListener, rawConn net.Conn) {
	defer rawConn.Close()
	start := time.Now()
	clientIP := m.resolveClientIP(rawConn.RemoteAddr())
	pc := newPeekConn(rawConn)

	_ = pc.SetDeadline(time.Now().Add(15 * time.Second))
	firstByte, err := pc.PeekFirstByte()
	if err != nil {
		return
	}
	if isASCIIAlpha(firstByte) {
		m.handleDedicatedHTTPConn(pl, pc, clientIP, start)
		return
	}
	if firstByte != Version5 {
		return
	}
	m.handleDedicatedSOCKS5Conn(pl, pc, clientIP, start)
}

func (m *PortManager) handleDedicatedSOCKS5Conn(pl *portListener, pc *peekConn, clientIP string, start time.Time) {
	methods, err := readMethods(pc)
	if err != nil {
		return
	}

	portCfg := pl.getConfig()
	resolved := m.ResolvePortAuth(portCfg)
	allowNoAuth, ipAllowed, _ := resolved.EvaluateClient(clientIP)

	if !ipAllowed {
		_, _ = pc.Write([]byte{Version5, AuthNoAccept})
		m.unified.recordAccessLogWithProto(0, "", portCfg.DeviceID, portCfg.Port, "socks5", clientIP, "", 0, "auth_failed", "IP not in port whitelist", 0, 0, start)
		return
	}

	loggedUser := ""
	if resolved.EffectiveAuthMode == AuthModeNoAuth {
		if hasMethod(methods, AuthNone) {
			if _, err := pc.Write([]byte{Version5, AuthNone}); err != nil {
				return
			}
		} else if hasMethod(methods, AuthUserPass) {
			if _, err := pc.Write([]byte{Version5, AuthUserPass}); err != nil {
				return
			}
			u, _, err := readUserPassAuth(pc)
			if err != nil {
				return
			}
			loggedUser = u
			if err := writeUserPassReply(pc, 0x00); err != nil {
				return
			}
		} else {
			_, _ = pc.Write([]byte{Version5, AuthNoAccept})
			return
		}
	} else {
		// Modes with credentials configured (lan_no_auth, unified_auth, custom_auth, random_per_port):
		// - If client offers AuthUserPass (e.g. credentials configured or test probe), verify credentials.
		// - Else if allowNoAuth (trusted LAN / loopback / whitelisted IP in lan_no_auth), allow AuthNone.
		// - Otherwise (public non-whitelisted IP without credentials), reject with AuthNoAccept and audit log.
		if hasMethod(methods, AuthUserPass) && resolved.EffectiveUsername != "" {
			if _, err := pc.Write([]byte{Version5, AuthUserPass}); err != nil {
				return
			}
			u, p, err := readUserPassAuth(pc)
			if err != nil || u != resolved.EffectiveUsername || p != resolved.EffectivePassword {
				_ = writeUserPassReply(pc, 0x01)
				m.unified.recordAccessLogWithProto(0, u, portCfg.DeviceID, portCfg.Port, "socks5", clientIP, "", 0, "auth_failed", "invalid dedicated port credentials", 0, 0, start)
				return
			}
			loggedUser = u
			if err := writeUserPassReply(pc, 0x00); err != nil {
				return
			}
		} else if allowNoAuth && hasMethod(methods, AuthNone) {
			if _, err := pc.Write([]byte{Version5, AuthNone}); err != nil {
				return
			}
		} else {
			_, _ = pc.Write([]byte{Version5, AuthNoAccept})
			m.unified.recordAccessLogWithProto(0, "", portCfg.DeviceID, portCfg.Port, "socks5", clientIP, "", 0, "auth_failed", "authentication required", 0, 0, start)
			return
		}
	}

	req, repCode, err := readConnectRequest(pc)
	if err != nil {
		_ = writeReply(pc, repCode)
		return
	}

	if m.quota != nil {
		if blocked, reason := m.quota.IsBlocked(portCfg.DeviceID); blocked {
			qErr := &tunnel.StreamReplyError{Code: tunnel.ReplyErrQuotaExceeded, Msg: "quota_exceeded: " + reason}
			pl.setLastDialError(qErr)
			_ = writeReply(pc, RepConnectionNotAllow)
			m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, "socks5", clientIP, req.Host, int(req.Port), "quota_exceeded", reason, 0, 0, start)
			return
		}
	}

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(portCfg.NetworkPolicy)
	remoteStream, err := m.hub.DialDeviceIDProxy(dialCtx, portCfg.DeviceID, pl.getDeviceUUID(), netPolicy, req.Host, req.Port)
	cancel()
	if err != nil {
		pl.setLastDialError(err)
		_ = writeReply(pc, socks5ReplyForTunnelErr(err))
		logStatus := "dial_failed"
		if errCode, _ := tunnel.FriendlyReplyError(err); errCode == "quota_exceeded" {
			logStatus = "quota_exceeded"
		}
		m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, "socks5", clientIP, req.Host, int(req.Port), logStatus, err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	if err := writeReply(pc, RepSuccess); err != nil {
		return
	}
	_ = pc.SetDeadline(time.Time{})

	pl.activeConns.Add(1)
	tx, rx := relayBidirectional(pc, remoteStream)
	pl.activeConns.Add(-1)

	m.unified.totalTx.Add(tx)
	m.unified.totalRx.Add(rx)
	m.unified.updateTrafficCounters(0, portCfg.DeviceID, portCfg.ID, tx, rx)
	m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, "socks5", clientIP, req.Host, int(req.Port), "ok", "", tx, rx, start)
}

// ValidateTargetURL enforces strict SSRF prevention on user-supplied proxy test target URLs:
// only http:// or https:// is allowed, and loopback / private / link-local / CGNAT / internal hosts are rejected.
func ValidateTargetURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return nil, errors.New("目标网址格式无效，请输入完整的 http:// 或 https:// 网址")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("目标网址仅支持 http:// 或 https:// 协议")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, errors.New("目标网址缺少主机名")
	}
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		host == "metadata.google.internal" {
		return nil, fmt.Errorf("禁止测试内网或本机回环地址 (%s)", host)
	}
	if addr, pErr := netip.ParseAddr(cleanClientAddrString(host)); pErr == nil {
		unmapped := addr.Unmap()
		if !netiputil.IsPublicIP(unmapped.String()) || netiputil.IsPrivateIP(unmapped.String()) {
			return nil, fmt.Errorf("禁止测试私网、回环或保留 IP 地址 (%s)", unmapped.String())
		}
	}
	return u, nil
}

type localProxyAuthRoundTripper struct {
	base            http.RoundTripper
	basicAuthHeader string
	deviceID        uint
	pm              *PortManager
	onAuthErr       func(error)
	onTunnelErr     func(error)
	onProxyOK       func()
}

func (rt *localProxyAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if rt.basicAuthHeader != "" && strings.EqualFold(clone.URL.Scheme, "http") {
		clone.Header.Set("Proxy-Authorization", rt.basicAuthHeader)
	}
	resp, err := rt.base.RoundTrip(clone)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "proxy authentication required") || strings.Contains(lower, "407") || strings.Contains(lower, "forbidden") {
			authErr := fmt.Errorf("本地 HTTP 代理鉴权失败: %w", err)
			if rt.onAuthErr != nil {
				rt.onAuthErr(authErr)
			}
			return nil, authErr
		}
		if underlying := rt.pm.popListenerDialErr(rt.deviceID); underlying != nil {
			if rt.onProxyOK != nil {
				rt.onProxyOK()
			}
			if rt.onTunnelErr != nil {
				rt.onTunnelErr(underlying)
			}
			return nil, underlying
		}
		return nil, err
	}

	if pmErrCode := strings.TrimSpace(resp.Header.Get("X-PM-Proxy-Error")); pmErrCode != "" {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		bodyText := strings.TrimSpace(string(bodyBytes))
		if pmErrCode == "auth_failed" || pmErrCode == "ip_not_whitelisted" || resp.StatusCode == http.StatusProxyAuthRequired {
			authErr := fmt.Errorf("本地 HTTP 代理鉴权失败 (%d %s)", resp.StatusCode, bodyText)
			if rt.onAuthErr != nil {
				rt.onAuthErr(authErr)
			}
			return nil, authErr
		}
		if rt.onProxyOK != nil {
			rt.onProxyOK()
		}
		if underlying := rt.pm.popListenerDialErr(rt.deviceID); underlying != nil {
			if rt.onTunnelErr != nil {
				rt.onTunnelErr(underlying)
			}
			return nil, underlying
		}
		pErr := fmt.Errorf("%s (%s)", bodyText, pmErrCode)
		if rt.onTunnelErr != nil {
			rt.onTunnelErr(pErr)
		}
		return nil, pErr
	}

	if rt.onProxyOK != nil {
		rt.onProxyOK()
	}
	return resp, nil
}

// TestDeviceExit preserves backward compatibility with existing callers, executing a SOCKS5 4-step diagnostic.
func (m *PortManager) TestDeviceExit(ctx context.Context, deviceID uint, netPolicyStr string) (*PortTestResult, error) {
	return m.TestDeviceProxy(ctx, deviceID, ProxyTestOptions{
		Protocol:      "socks5",
		NetworkPolicy: netPolicyStr,
	})
}

// TestDeviceProxy performs a 4-step closed-loop real-port diagnostic (local port handshake & auth ->
// Smux tunnel -> phone 4G cellular exit IP & leak isolation check -> optional custom target URL probe).
func (m *PortManager) TestDeviceProxy(ctx context.Context, deviceID uint, opts ProxyTestOptions) (*PortTestResult, error) {
	var dev model.Device
	if err := m.db.First(&dev, deviceID).Error; err != nil {
		return nil, fmt.Errorf("device %d not found", deviceID)
	}

	proto := strings.ToLower(strings.TrimSpace(opts.Protocol))
	if proto == "https" || proto == "http" {
		proto = "http"
	} else {
		proto = "socks5"
	}

	targetURLStr := strings.TrimSpace(opts.TargetURL)
	if targetURLStr != "" {
		if _, vErr := ValidateTargetURL(targetURLStr); vErr != nil {
			return &PortTestResult{
				Success:   false,
				DeviceID:  deviceID,
				DeviceName: dev.Name,
				Protocol:  proto,
				TargetURL: targetURLStr,
				TargetError: vErr.Error(),
				ErrorCode: "invalid_target_url",
				Error:     vErr.Error(),
				Steps: []DiagnosticStep{
					{Key: "local_port", Title: "本地专属端口与协议鉴权", Status: "skipped", Detail: "目标网址校验未通过，未发起拨测"},
					{Key: "tunnel", Title: "PM-Tunnel 反向隧道会话", Status: "skipped", Detail: "目标网址校验未通过，未发起拨测"},
					{Key: "cellular_exit", Title: "手机 4G/5G 蜂窝网卡出网", Status: "skipped", Detail: "目标网址校验未通过，未发起拨测"},
					{Key: "target_url", Title: "目标网址连通性校验", Status: "failed", Detail: vErr.Error()},
				},
			}, nil
		}
	}

	var portCfg model.DeviceProxyPort
	hasPort := m.db.Where("device_id = ?", deviceID).First(&portCfg).Error == nil
	globalPolicy := m.GetPolicy()

	netPolicyStr := strings.TrimSpace(opts.NetworkPolicy)
	if netPolicyStr == "" {
		if hasPort && portCfg.NetworkPolicy != "" {
			netPolicyStr = portCfg.NetworkPolicy
		} else {
			netPolicyStr = globalPolicy.DefaultNetPolicy
		}
	}
	netPolicy := tunnel.ParseNetPolicy(netPolicyStr)
	resolvedAuth := ResolvePortAuth(portCfg, globalPolicy)

	// Start server public IP lookup concurrently so it adds zero latency
	srvIPCh := make(chan string, 1)
	go func() {
		srvIPCh <- m.GetServerPublicIP(ctx)
	}()

	steps := []DiagnosticStep{
		{Key: "local_port", Title: "本地专属端口与协议鉴权", Status: "skipped"},
		{Key: "tunnel", Title: "PM-Tunnel 反向隧道会话", Status: "skipped"},
		{Key: "cellular_exit", Title: "手机 4G/5G 蜂窝网卡出网", Status: "skipped"},
		{Key: "target_url", Title: "目标网址连通性校验", Status: "skipped"},
	}

	listening, _ := m.IsListening(deviceID)
	useRealPort := false

	// Step 1 pre-check: ensure or classify local dedicated port state
	if !hasPort {
		steps[0].Status = "warning"
		steps[0].Detail = "该设备当前未分配专属端口（请先生成端口；本次通过内部隧道直测手机 4G 出网）"
	} else if !portCfg.Enabled {
		steps[0].Status = "warning"
		steps[0].Detail = fmt.Sprintf("专属端口 :%d 当前已手动停用，外部软件暂无法连接（本次通过内部隧道直测手机 4G 出网）", portCfg.Port)
	} else if !m.cfg.Enabled {
		steps[0].Status = "skipped"
		steps[0].Detail = fmt.Sprintf("服务端代理监听未开启（端口配置 :%d，直测内部隧道）", portCfg.Port)
	} else {
		if !listening {
			if startErr := m.StartPort(portCfg); startErr != nil {
				steps[0].Status = "failed"
				steps[0].Detail = fmt.Sprintf("专属端口 :%d 监听启动失败: %v", portCfg.Port, startErr)
				steps[1].Detail = "因本地专属端口启动失败已跳过"
				steps[2].Detail = "因本地专属端口启动失败已跳过"
				steps[3].Detail = "因本地专属端口启动失败已跳过"
				res := &PortTestResult{
					Success:       false,
					DeviceID:      deviceID,
					DeviceName:    dev.Name,
					Port:          portCfg.Port,
					Listening:     false,
					Protocol:      proto,
					NetworkPolicy: netPolicyStr,
					ErrorCode:     "port_listen_failed",
					Error:         steps[0].Detail,
					Steps:         steps,
				}
				m.persistPortTestFailure(deviceID, hasPort, res.Error)
				return res, nil
			}
			listening, _ = m.IsListening(deviceID)
		}
		useRealPort = listening && strings.EqualFold(netPolicyStr, portCfg.NetworkPolicy)
	}

	// Step 2 check: verify reverse Smux v2 tunnel session
	t2Start := time.Now()
	sess, online := m.hub.GetByDeviceID(dev.ID)
	if !online {
		sess, online = m.hub.GetByUUID(dev.DeviceUUID)
	}
	steps[1].DurationMs = time.Since(t2Start).Milliseconds()

	if !online {
		if hasPort && portCfg.Enabled && listening {
			t1Start := time.Now()
			if c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", portCfg.Port), 2*time.Second); dErr == nil {
				_ = c.Close()
				steps[0].Status = "ok"
				steps[0].DurationMs = time.Since(t1Start).Milliseconds()
				steps[0].Detail = fmt.Sprintf("专属端口 :%d 本地 TCP 监听正常（生效模式: %s）", portCfg.Port, resolvedAuth.EffectiveAuthMode)
			}
		}
		steps[1].Status = "failed"
		steps[1].Detail = "设备 Smux v2 反向隧道当前离线，请确认手机客户端在线"
		steps[2].Detail = "因反向隧道离线已跳过"
		steps[3].Detail = "因反向隧道离线已跳过"
		res := &PortTestResult{
			Success:       false,
			DeviceID:      deviceID,
			DeviceName:    dev.Name,
			Port:          portCfg.Port,
			Listening:     listening,
			Protocol:      proto,
			NetworkPolicy: netPolicyStr,
			TargetURL:     targetURLStr,
			ErrorCode:     "tunnel_offline",
			Error:         "设备隧道未在线",
			Steps:         steps,
		}
		m.persistPortTestFailure(deviceID, hasPort, res.Error)
		return res, nil
	}
	steps[1].Status = "ok"
	steps[1].Detail = fmt.Sprintf("Smux v2 反向隧道在线（活跃并发流: %d）", sess.ActiveStreams())

	// Clear stale dial error before starting real-port closed-loop probe
	_ = m.popListenerDialErr(deviceID)

	var (
		step1Once    sync.Once
		step1Ms      atomic.Int64
		step1OK      atomic.Bool
		errMu        sync.Mutex
		portAuthErr  error
		tunnelRawErr error
	)
	recordPortAuthErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if portAuthErr == nil {
			portAuthErr = e
		}
		errMu.Unlock()
	}
	recordTunnelErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if tunnelRawErr == nil {
			tunnelRawErr = e
		}
		errMu.Unlock()
	}

	// If networkPolicy was temporarily overridden away from portCfg.NetworkPolicy, still verify real local port handshake first!
	if hasPort && portCfg.Enabled && listening && !useRealPort {
		t1Start := time.Now()
		if hErr := m.verifyLocalPortHandshakeOnly(ctx, portCfg.Port, proto, resolvedAuth); hErr != nil {
			steps[0].Status = "failed"
			steps[0].DurationMs = time.Since(t1Start).Milliseconds()
			steps[0].Detail = hErr.Error()
			steps[2].Detail = "因本地专属端口握手失败已跳过"
			steps[3].Detail = "因本地专属端口握手失败已跳过"
			res := &PortTestResult{
				Success:       false,
				DeviceID:      deviceID,
				DeviceName:    dev.Name,
				Port:          portCfg.Port,
				Listening:     listening,
				Protocol:      proto,
				NetworkPolicy: netPolicyStr,
				ErrorCode:     "port_auth_failed",
				Error:         hErr.Error(),
				Steps:         steps,
			}
			m.persistPortTestFailure(deviceID, hasPort, res.Error)
			return res, nil
		}
		step1Ms.Store(time.Since(t1Start).Milliseconds())
		step1OK.Store(true)
	}

	// Build HTTP client & dialer for Step 3 (public IP race) and Step 4 (optional custom targetUrl)
	localAddr := fmt.Sprintf("127.0.0.1:%d", portCfg.Port)
	var probeClient *http.Client
	var tr *http.Transport

	if useRealPort && proto == "http" {
		proxyURL := &url.URL{
			Scheme: "http",
			Host:   localAddr,
		}
		basicHdr := ""
		connectHdr := http.Header{}
		if resolvedAuth.EffectiveAuthMode != AuthModeNoAuth && resolvedAuth.EffectiveUsername != "" {
			proxyURL.User = url.UserPassword(resolvedAuth.EffectiveUsername, resolvedAuth.EffectivePassword)
			token := base64.StdEncoding.EncodeToString([]byte(resolvedAuth.EffectiveUsername + ":" + resolvedAuth.EffectivePassword))
			basicHdr = "Basic " + token
			connectHdr.Set("Proxy-Authorization", basicHdr)
		}

		tr = &http.Transport{
			Proxy:              http.ProxyURL(proxyURL),
			ProxyConnectHeader: connectHdr,
			DisableKeepAlives:  true,
			DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				t1 := time.Now()
				var d net.Dialer
				c, dErr := d.DialContext(dialCtx, network, addr)
				if dErr != nil {
					recordPortAuthErr(fmt.Errorf("连接本地专属端口 %s 失败: %w", localAddr, dErr))
					return nil, dErr
				}
				step1Once.Do(func() {
					step1Ms.Store(time.Since(t1).Milliseconds())
				})
				return c, nil
			},
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 6 * time.Second,
		}
		defer tr.CloseIdleConnections()

		probeClient = &http.Client{
			Transport: &localProxyAuthRoundTripper{
				base:            tr,
				basicAuthHeader: basicHdr,
				deviceID:        deviceID,
				pm:              m,
				onAuthErr:       recordPortAuthErr,
				onTunnelErr:     recordTunnelErr,
				onProxyOK:       func() { step1OK.Store(true) },
			},
			Timeout: 8 * time.Second,
		}
	} else {
		var dialFn func(ctx context.Context, network, addr string) (net.Conn, error)
		if useRealPort {
			// Real-port closed-loop SOCKS5 dialer (ATYP=0x03 Domain preserved end-to-end!)
			dialFn = func(dialCtx context.Context, _, addr string) (net.Conn, error) {
				host, portStr, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					return nil, splitErr
				}
				portNum, pErr := strconv.Atoi(portStr)
				if pErr != nil || portNum <= 0 || portNum > 65535 {
					return nil, fmt.Errorf("invalid port %q", portStr)
				}

				t1 := time.Now()
				var d net.Dialer
				conn, dErr := d.DialContext(dialCtx, "tcp", localAddr)
				if dErr != nil {
					pErr := fmt.Errorf("连接本地专属端口 %s 失败: %w", localAddr, dErr)
					recordPortAuthErr(pErr)
					return nil, pErr
				}

				dl := time.Now().Add(10 * time.Second)
				if ctxDL, ok := dialCtx.Deadline(); ok && ctxDL.Before(dl) {
					dl = ctxDL
				}
				_ = conn.SetDeadline(dl)

				if hErr := performLocalSocks5Auth(conn, resolvedAuth); hErr != nil {
					_ = conn.Close()
					recordPortAuthErr(hErr)
					return nil, hErr
				}
				step1Once.Do(func() {
					step1Ms.Store(time.Since(t1).Milliseconds())
					step1OK.Store(true)
				})

				// SOCKS5 CONNECT with ATYP=0x03 (Domain) so zero local DNS resolution occurs
				hostClean := strings.Trim(host, "[]")
				reqBuf := make([]byte, 0, 7+len(hostClean))
				reqBuf = append(reqBuf, Version5, CmdConnect, 0x00, AtypDomain, byte(len(hostClean)))
				reqBuf = append(reqBuf, []byte(hostClean)...)
				var pBytes [2]byte
				binary.BigEndian.PutUint16(pBytes[:], uint16(portNum))
				reqBuf = append(reqBuf, pBytes[:]...)

				if _, wErr := conn.Write(reqBuf); wErr != nil {
					_ = conn.Close()
					return nil, wErr
				}
				var connRep [10]byte
				if _, rErr := io.ReadFull(conn, connRep[:]); rErr != nil {
					_ = conn.Close()
					return nil, rErr
				}
				if connRep[1] != RepSuccess {
					_ = conn.Close()
					if underlying := m.popListenerDialErr(deviceID); underlying != nil {
						recordTunnelErr(underlying)
						return nil, underlying
					}
					mapped := mapSocks5RepToTunnelErr(connRep[1])
					recordTunnelErr(mapped)
					return nil, mapped
				}
				_ = conn.SetDeadline(time.Time{})
				return conn, nil
			}
		} else {
			// Direct Smux tunnel dialer (used only when dedicated port is disabled/unassigned)
			dialFn = func(dialCtx context.Context, _, addr string) (net.Conn, error) {
				if m.quota != nil {
					if blocked, reason := m.quota.IsBlocked(dev.ID); blocked {
						qErr := &tunnel.StreamReplyError{Code: tunnel.ReplyErrQuotaExceeded, Msg: "quota_exceeded: " + reason}
						recordTunnelErr(qErr)
						return nil, qErr
					}
				}
				host, portStr, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					return nil, splitErr
				}
				portNum, pErr := strconv.Atoi(portStr)
				if pErr != nil || portNum <= 0 || portNum > 65535 {
					return nil, fmt.Errorf("invalid port %q", portStr)
				}
				c, dErr := m.hub.DialDeviceIDProxy(dialCtx, dev.ID, dev.DeviceUUID, netPolicy, strings.Trim(host, "[]"), uint16(portNum))
				if dErr != nil {
					recordTunnelErr(dErr)
					return nil, dErr
				}
				return c, nil
			}
		}

		tr = &http.Transport{
			DialContext:           dialFn,
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
		}
		defer tr.CloseIdleConnections()
		probeClient = &http.Client{
			Transport: tr,
			Timeout:   8 * time.Second,
		}
	}

	// Step 3: Race plain-text public IP discovery endpoints over the proxy
	endpoints := m.probeEndpoints
	if len(endpoints) == 0 {
		endpoints = netiputil.DefaultPublicIPEndpoints()
	}

	t3Start := time.Now()
	exitIP, winEndpoint, probeErr := netiputil.DetectPublicIPWithEndpoints(ctx, probeClient, endpoints)
	exitLatency := time.Since(t3Start).Milliseconds()

	var serverPublicIP string
	select {
	case serverPublicIP = <-srvIPCh:
	case <-time.After(1200 * time.Millisecond):
		serverPublicIP = m.GetCachedServerPublicIP()
	}

	// Populate Step 1 result if dedicated port was active
	if hasPort && portCfg.Enabled && listening {
		errMu.Lock()
		pAuthErr := portAuthErr
		errMu.Unlock()

		steps[0].DurationMs = step1Ms.Load()
		if pAuthErr != nil && !step1OK.Load() {
			steps[0].Status = "failed"
			steps[0].Detail = pAuthErr.Error()
			steps[2].Detail = "因本地专属端口握手或鉴权失败已跳过"
			steps[3].Detail = "因本地专属端口握手或鉴权失败已跳过"
			res := &PortTestResult{
				Success:        false,
				DeviceID:       deviceID,
				DeviceName:     dev.Name,
				Port:           portCfg.Port,
				Listening:      listening,
				Protocol:       proto,
				NetworkPolicy:  netPolicyStr,
				ServerPublicIP: serverPublicIP,
				TargetURL:      targetURLStr,
				ErrorCode:      "port_auth_failed",
				Error:          pAuthErr.Error(),
				Steps:          steps,
			}
			m.persistPortTestFailure(deviceID, hasPort, res.Error)
			return res, nil
		}
		protoLabel := "SOCKS5"
		if proto == "http" {
			protoLabel = "HTTP/HTTPS"
		}
		steps[0].Status = "ok"
		steps[0].Detail = fmt.Sprintf("专属端口 :%d %s 协议握手与凭据校验通过（模式: %s）", portCfg.Port, protoLabel, resolvedAuth.EffectiveAuthMode)
	}

	if probeErr != nil {
		errMu.Lock()
		cause := tunnelRawErr
		errMu.Unlock()
		if cause == nil {
			if underlying := m.popListenerDialErr(deviceID); underlying != nil {
				cause = underlying
			} else {
				cause = probeErr
			}
		}
		errCode, zhMsg := tunnel.FriendlyReplyError(cause)
		steps[2].Status = "failed"
		steps[2].DurationMs = exitLatency
		steps[2].Detail = zhMsg
		steps[3].Detail = "因 4G/5G 蜂窝出网探测失败已跳过"

		res := &PortTestResult{
			Success:        false,
			DeviceID:       deviceID,
			DeviceName:     dev.Name,
			Port:           portCfg.Port,
			Listening:      listening,
			Protocol:       proto,
			NetworkPolicy:  netPolicyStr,
			LatencyMs:      exitLatency,
			ServerPublicIP: serverPublicIP,
			TargetURL:      targetURLStr,
			ErrorCode:      errCode,
			Error:          zhMsg,
			Steps:          steps,
		}
		m.persistPortTestFailure(deviceID, hasPort, zhMsg)
		return res, nil
	}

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

	ipIsolated := exitIP != "" && serverPublicIP != "" && exitIP != serverPublicIP
	steps[2].DurationMs = exitLatency
	locIsp := strings.TrimSpace(location + " " + isp)
	if locIsp == "" {
		locIsp = "移动公网出口"
	}
	if serverPublicIP != "" && exitIP == serverPublicIP {
		steps[2].Status = "warning"
		steps[2].Detail = fmt.Sprintf("出口 IP %s（%s）与服务端公网 IP 相同，请确认是否使用了 system_default 回退 WiFi", exitIP, locIsp)
	} else if ipIsolated {
		steps[2].Status = "ok"
		steps[2].Detail = fmt.Sprintf("4G/5G 独立出口 IP: %s（%s），已确认与服务端 IP (%s) 隔离无泄漏", exitIP, locIsp, serverPublicIP)
	} else {
		steps[2].Status = "ok"
		steps[2].Detail = fmt.Sprintf("4G/5G 独立出口 IP: %s（%s）", exitIP, locIsp)
	}

	res := &PortTestResult{
		Success:        true,
		DeviceID:       deviceID,
		DeviceName:     dev.Name,
		Port:           portCfg.Port,
		Listening:      listening,
		Protocol:       proto,
		NetworkPolicy:  netPolicyStr,
		ExitIP:         exitIP,
		ISP:            isp,
		Location:       location,
		LatencyMs:      exitLatency,
		ProbeURL:       winEndpoint,
		ServerPublicIP: serverPublicIP,
		IPIsolated:     ipIsolated,
		TargetURL:      targetURLStr,
	}

	// Step 4: Optional custom target URL end-to-end check with redirect SSRF protection
	if targetURLStr == "" {
		steps[3].Status = "skipped"
		steps[3].Detail = fmt.Sprintf("未指定自定义目标网址（已通过公网探针 %s 验证连通）", winEndpoint)
	} else {
		t4Start := time.Now()
		targetClient := &http.Client{
			Transport: probeClient.Transport,
			Timeout:   10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("目标网址重定向次数过多 (>5)")
				}
				_, rErr := ValidateTargetURL(req.URL.String())
				return rErr
			},
		}
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		tReq, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURLStr, nil)
		if reqErr == nil {
			tReq.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14) PhoneManager-Diag/2.2")
			tReq.Header.Set("Accept", "*/*")
		}

		var tResp *http.Response
		var doErr error
		if reqErr != nil {
			doErr = reqErr
		} else {
			tResp, doErr = targetClient.Do(tReq)
		}
		t4Ms := time.Since(t4Start).Milliseconds()
		res.TargetLatencyMs = t4Ms
		steps[3].DurationMs = t4Ms

		if doErr != nil {
			cancel()
			cause := doErr
			if underlying := m.popListenerDialErr(deviceID); underlying != nil {
				cause = underlying
			}
			errCode, zhMsg := tunnel.FriendlyReplyError(cause)
			res.Success = false
			res.TargetError = zhMsg
			res.ErrorCode = errCode
			res.Error = fmt.Sprintf("目标网址请求失败: %s", zhMsg)
			steps[3].Status = "failed"
			steps[3].Detail = fmt.Sprintf("请求 %s 失败: %s", targetURLStr, zhMsg)
		} else {
			nBytes, _ := io.Copy(io.Discard, io.LimitReader(tResp.Body, 64*1024))
			_ = tResp.Body.Close()
			cancel()

			res.TargetStatus = tResp.StatusCode
			res.TargetBytes = nBytes
			if tResp.StatusCode >= 200 && tResp.StatusCode < 400 {
				steps[3].Status = "ok"
				steps[3].Detail = fmt.Sprintf("目标站点响应 HTTP %d（耗时 %d ms，读取 %d B）", tResp.StatusCode, t4Ms, nBytes)
			} else {
				steps[3].Status = "warning"
				steps[3].Detail = fmt.Sprintf("目标站点已连通但返回 HTTP %d（耗时 %d ms，读取 %d B）", tResp.StatusCode, t4Ms, nBytes)
			}
		}
	}

	res.Steps = steps

	// Persist exit IP & latest diagnostic status to DeviceProxyPort and Device
	now := time.Now().UTC()
	testStatus := "ok"
	testErrStr := ""
	if !res.Success {
		testStatus = "failed"
		testErrStr = truncateStr(res.Error, 250)
	}
	if hasPort {
		_ = m.db.Model(&model.DeviceProxyPort{}).Where("device_id = ?", deviceID).Updates(map[string]any{
			"last_exit_ip":       exitIP,
			"last_exit_location": location,
			"last_exit_isp":      isp,
			"last_latency_ms":    exitLatency,
			"last_test_status":   testStatus,
			"last_test_error":    testErrStr,
			"last_tested_at":     now,
		}).Error
	}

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

	return res, nil
}

// TestBatchDevices executes concurrent 4-step proxy diagnostics across deviceIDs (max 6 workers).
func (m *PortManager) TestBatchDevices(ctx context.Context, deviceIDs []uint, opts ProxyTestOptions) *BatchPortTestResult {
	start := time.Now()
	results := make([]*PortTestResult, len(deviceIDs))
	if len(deviceIDs) == 0 {
		return &BatchPortTestResult{
			Results: []*PortTestResult{},
		}
	}

	const maxConcurrency = 6
	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup

	for idx, devID := range deviceIDs {
		wg.Add(1)
		go func(i int, id uint) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i] = &PortTestResult{
					Success:   false,
					DeviceID:  id,
					ErrorCode: "canceled",
					Error:     "批量测试已取消或超时",
				}
				return
			}
			defer func() { <-sem }()

			r, err := m.TestDeviceProxy(ctx, id, opts)
			if err != nil {
				results[i] = &PortTestResult{
					Success:   false,
					DeviceID:  id,
					ErrorCode: "test_error",
					Error:     err.Error(),
				}
				return
			}
			results[i] = r
		}(idx, devID)
	}
	wg.Wait()

	var succeeded, failed int
	for _, r := range results {
		if r != nil && r.Success {
			succeeded++
		} else {
			failed++
		}
	}

	return &BatchPortTestResult{
		Total:      len(results),
		Succeeded:  succeeded,
		Failed:     failed,
		DurationMs: time.Since(start).Milliseconds(),
		Results:    results,
	}
}

func (m *PortManager) persistPortTestFailure(deviceID uint, hasPort bool, errMsg string) {
	if !hasPort {
		return
	}
	now := time.Now().UTC()
	_ = m.db.Model(&model.DeviceProxyPort{}).Where("device_id = ?", deviceID).Updates(map[string]any{
		"last_test_status": "failed",
		"last_test_error":  truncateStr(errMsg, 250),
		"last_tested_at":   now,
	}).Error
}

func performLocalSocks5Auth(conn net.Conn, resolvedAuth ResolvedPortAuth) error {
	if resolvedAuth.EffectiveAuthMode != AuthModeNoAuth && resolvedAuth.EffectiveUsername != "" {
		if _, err := conn.Write([]byte{Version5, 0x01, AuthUserPass}); err != nil {
			return fmt.Errorf("本地 SOCKS5 握手写入失败: %w", err)
		}
		var rep [2]byte
		if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[0] != Version5 || rep[1] != AuthUserPass {
			return fmt.Errorf("本地 SOCKS5 鉴权协商失败 (reply=0x%02x)", rep[1])
		}
		authBuf := make([]byte, 0, 3+len(resolvedAuth.EffectiveUsername)+len(resolvedAuth.EffectivePassword))
		authBuf = append(authBuf, 0x01, byte(len(resolvedAuth.EffectiveUsername)))
		authBuf = append(authBuf, []byte(resolvedAuth.EffectiveUsername)...)
		authBuf = append(authBuf, byte(len(resolvedAuth.EffectivePassword)))
		authBuf = append(authBuf, []byte(resolvedAuth.EffectivePassword)...)
		if _, err := conn.Write(authBuf); err != nil {
			return fmt.Errorf("本地 SOCKS5 凭据发送失败: %w", err)
		}
		if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[1] != 0x00 {
			return errors.New("本地专属端口 SOCKS5 账号密码校验未通过")
		}
		return nil
	}

	if _, err := conn.Write([]byte{Version5, 0x01, AuthNone}); err != nil {
		return fmt.Errorf("本地 SOCKS5 免密握手写入失败: %w", err)
	}
	var rep [2]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[0] != Version5 || rep[1] != AuthNone {
		return fmt.Errorf("本地专属端口拒绝了免密握手 (reply=0x%02x)", rep[1])
	}
	return nil
}

func (m *PortManager) verifyLocalPortHandshakeOnly(ctx context.Context, port int, proto string, resolvedAuth ResolvedPortAuth) error {
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("连接本地专属端口 :%d 失败: %w", port, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if proto == "socks5" {
		return performLocalSocks5Auth(conn, resolvedAuth)
	}
	return nil
}

func mapSocks5RepToTunnelErr(rep byte) error {
	switch rep {
	case RepConnectionNotAllow:
		return tunnel.ReplyError(tunnel.ReplyErrQuotaExceeded)
	case RepNetworkUnreachable:
		return tunnel.ReplyError(tunnel.ReplyErrNoCell)
	case RepConnectionRefused:
		return tunnel.ReplyError(tunnel.ReplyErrConnect)
	default:
		return tunnel.ReplyError(tunnel.ReplyErrGeneral)
	}
}

func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}
