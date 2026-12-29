package remote

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

// AOSP packages/modules/adb/pairing_connection/pairing_connection.cpp constants.
const (
	pairingPacketHeaderSize = 6
	pairingPacketVersion    = 1
	pairingPacketSpake2Msg  = 0
	pairingPacketPeerInfo   = 1
	pairingMaxPayloadSize   = 32768
	pairingPeerInfoSize     = 8192

	peerInfoAdbRsaPubKey  byte = 0
	peerInfoAdbDeviceGuid byte = 1

	// AOSP tls_connection.cpp passes sizeof("adb-label") = 10 (including NUL terminator).
	adbTLSExporterLabel = "adb-label\x00"
	adbTLSExporterLen   = 64

	defaultPairSessionDuration = 90 * time.Second
)

// connectPortDiscoverWait controls how long post-pairing setup waits for a fresh NsdManager
// _adb-tls-connect._tcp report before falling back to cached endpoint/DB ports.
var connectPortDiscoverWait = 4 * time.Second

// liveConnectDiscoverTimeout controls how long on-demand DiscoverLiveConnectPort waits for an Agent
// NsdManager _adb-tls-connect._tcp response when cached random wireless ports are stale.
var liveConnectDiscoverTimeout = 3500 * time.Millisecond

// postPairingConnectRetryDelays defines the backoff schedule (up to 5 total attempts = 1 initial + 4 retries)
// right after SPAKE2+ pairing completes, giving Android system_server (AdbDebuggingManager) time to
// persist adb_temp_keys.xml and push the newly authorized RSA key into adbd.
var postPairingConnectRetryDelays = []time.Duration{
	350 * time.Millisecond,
	550 * time.Millisecond,
	800 * time.Millisecond,
	1000 * time.Millisecond,
}

// Pairing session status enum shared with Web frontend (WirelessAdbPairModal.tsx).
const (
	PairStatusWaitingScan         = "waiting_scan"
	PairStatusPairing             = "pairing"
	PairStatusGrantingPermissions = "granting_permissions"
	PairStatusSwitchingTcpip      = "switching_tcpip"
	PairStatusReady               = "ready"
	PairStatusFailed              = "failed"
	PairStatusExpired             = "expired"
)

// WirelessAdbPairSession represents the public API snapshot of a QR or pairing-code session.
type WirelessAdbPairSession struct {
	SessionID               string                      `json:"sessionId"`
	DeviceID                uint                        `json:"deviceId"`
	ServiceName             string                      `json:"serviceName"`
	Password                string                      `json:"password"`
	QRContent               string                      `json:"qrContent"`
	Status                  string                      `json:"status"`
	Message                 string                      `json:"message"`
	PairingPort             int                         `json:"pairingPort,omitempty"`
	ConnectPort             int                         `json:"connectPort,omitempty"`
	FinalAdbPort            int                         `json:"finalAdbPort,omitempty"`
	SecuritySettingsBlocked bool                        `json:"securitySettingsBlocked,omitempty"`
	PermissionSteps         []WirelessAdbPermissionStep `json:"permissionSteps,omitempty"`
	ExpiresAt               time.Time                   `json:"expiresAt"`
	UpdatedAt               time.Time                   `json:"updatedAt"`
}

// CreatePairSessionOptions configures a new QR wireless ADB pairing session.
type CreatePairSessionOptions struct {
	AutoGrantPermissions bool
	AutoSwitchTcpip5555  bool
	OpenSettings         bool
}

// PairByCodeOptions configures manual 6-digit pairing code execution.
type PairByCodeOptions struct {
	PairingPort          int
	PairingCode          string
	ConnectPort          int
	AutoGrantPermissions bool
	AutoSwitchTcpip5555  bool
}

// AutoSetupOptions configures standalone post-pairing auto-setup execution.
type AutoSetupOptions struct {
	Port             int
	GrantPermissions bool
	SwitchTcpip5555  bool
}

// WirelessAdbEndpoint caches the latest live ADB endpoint reported by an Agent via heartbeat or NSD.
type WirelessAdbEndpoint struct {
	AdbdPort      int
	AdbdTlsPort   int
	AdbdMode      string // "tcpip" | "tls" | "none"
	AdbdListening bool
	UpdatedAt     time.Time
}

type wirelessDiscoveredEvent struct {
	SessionID   string `json:"sessionId"`
	ServiceType string `json:"serviceType"` // "pairing" | "connect"
	ServiceName string `json:"serviceName"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	PairingPort int    `json:"pairingPort"`
	ConnectPort int    `json:"connectPort"`
}

type pairSessionEntry struct {
	mu                   sync.Mutex
	session              WirelessAdbPairSession
	deviceUUID           string
	autoGrantPermissions bool
	autoSwitchTcpip5555  bool
	connectPortCh        chan int
	cancel               context.CancelFunc
	ctx                  context.Context
	started              bool
	watchStarted         bool
	stoppedWatch         bool
}

func (e *pairSessionEntry) snapshot() WirelessAdbPairSession {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := e.session
	if len(e.session.PermissionSteps) > 0 {
		cp.PermissionSteps = append([]WirelessAdbPermissionStep(nil), e.session.PermissionSteps...)
	}
	return cp
}

type discoverWaiter struct {
	deviceID uint
	ch       chan int
}

// WirelessAdbManager coordinates Android 11+ wireless ADB pairing sessions (QR & pairing code),
// live NSD/heartbeat endpoint caching, and post-pairing automatic permission grants + tcpip:5555 switch.
type WirelessAdbManager struct {
	db     *gorm.DB
	hub    *tunnel.Hub
	keyMgr *AdbKeyManager

	mu              sync.RWMutex
	sessions        map[string]*pairSessionEntry
	endpoints       map[uint]*WirelessAdbEndpoint
	discoverWaiters map[string]*discoverWaiter
}

func NewWirelessAdbManager(db *gorm.DB, hub *tunnel.Hub, keyMgr *AdbKeyManager) *WirelessAdbManager {
	if keyMgr == nil {
		keyMgr = NewAdbKeyManager("./data")
	}
	return &WirelessAdbManager{
		db:              db,
		hub:             hub,
		keyMgr:          keyMgr,
		sessions:        make(map[string]*pairSessionEntry),
		endpoints:       make(map[uint]*WirelessAdbEndpoint),
		discoverWaiters: make(map[string]*discoverWaiter),
	}
}

func (m *WirelessAdbManager) KeyManager() *AdbKeyManager {
	return m.keyMgr
}

// UpdateHeartbeatEndpoint refreshes the in-memory wireless ADB endpoint cache from Agent heartbeats.
func (m *WirelessAdbManager) UpdateHeartbeatEndpoint(deviceID uint, adbdPort, adbdTlsPort int, adbdMode string, adbdListening bool) {
	if deviceID == 0 {
		return
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()

	ep, ok := m.endpoints[deviceID]
	if !ok {
		ep = &WirelessAdbEndpoint{}
		m.endpoints[deviceID] = ep
	}
	if adbdPort > 0 {
		ep.AdbdPort = adbdPort
	}
	if adbdTlsPort > 0 {
		ep.AdbdTlsPort = adbdTlsPort
	} else if strings.EqualFold(adbdMode, "tls") && adbdPort > 0 && adbdPort != 5555 {
		ep.AdbdTlsPort = adbdPort
	}
	if strings.TrimSpace(adbdMode) != "" {
		ep.AdbdMode = strings.ToLower(strings.TrimSpace(adbdMode))
	}
	ep.AdbdListening = adbdListening
	ep.UpdatedAt = now
}

// GetLiveEndpoint returns the most recently observed TLS wireless ADB port and mode for a device.
func (m *WirelessAdbManager) GetLiveEndpoint(deviceID uint) (tlsPort int, mode string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ep, ok := m.endpoints[deviceID]
	if !ok {
		return 0, ""
	}
	// Consider cached TLS dynamic port fresh for 30 minutes (or updated by heartbeat).
	if ep.AdbdTlsPort > 0 && time.Since(ep.UpdatedAt) <= 30*time.Minute {
		return ep.AdbdTlsPort, ep.AdbdMode
	}
	return 0, ep.AdbdMode
}

// CreatePairSession creates a 90-second QR wireless debugging pairing session and instructs the online
// Android Agent to start native NsdManager discovery for _adb-tls-pairing._tcp and _adb-tls-connect._tcp.
func (m *WirelessAdbManager) CreatePairSession(dev *model.Device, opts CreatePairSessionOptions) (*WirelessAdbPairSession, error) {
	if dev == nil {
		return nil, errors.New("device is nil")
	}
	if m.hub == nil || !m.hub.IsOnline(dev.DeviceUUID) {
		return nil, errors.New("设备当前不在线，无法启动无线调试配对监听")
	}
	if err := m.keyMgr.EnsureLoaded(); err != nil {
		return nil, fmt.Errorf("初始化服务端 ADB 密钥失败: %w", err)
	}

	m.cleanupOldSessionsLocked()

	sessionID := "wadb-" + randomAlphaNum(12)
	serviceName := "studio-" + randomAlphaNum(10)
	password := randomAlphaNum(10)
	qrContent := fmt.Sprintf("WIFI:T:ADB;S:%s;P:%s;;", serviceName, password)
	now := time.Now().UTC()
	expiresAt := now.Add(defaultPairSessionDuration)

	ctx, cancel := context.WithCancel(context.Background())
	entry := &pairSessionEntry{
		session: WirelessAdbPairSession{
			SessionID:   sessionID,
			DeviceID:    dev.ID,
			ServiceName: serviceName,
			Password:    password,
			QRContent:   qrContent,
			Status:      PairStatusWaitingScan,
			Message:     "等待手机「开发者选项 → 无线调试 → 使用二维码配对设备」扫描二维码...",
			ExpiresAt:   expiresAt,
			UpdatedAt:   now,
		},
		deviceUUID:           dev.DeviceUUID,
		autoGrantPermissions: opts.AutoGrantPermissions,
		autoSwitchTcpip5555:  opts.AutoSwitchTcpip5555,
		connectPortCh:        make(chan int, 4),
		cancel:               cancel,
		ctx:                  ctx,
		watchStarted:         true,
	}

	m.mu.Lock()
	m.sessions[sessionID] = entry
	m.mu.Unlock()

	if err := m.sendStartPairWatch(dev.DeviceUUID, sessionID, serviceName, int(defaultPairSessionDuration.Seconds()), opts.OpenSettings); err != nil {
		cancel()
		m.mu.Lock()
		delete(m.sessions, sessionID)
		m.mu.Unlock()
		return nil, fmt.Errorf("下发无线调试监听指令失败: %w", err)
	}

	// Automatically expire session if user doesn't scan within 90s.
	go func() {
		timer := time.NewTimer(defaultPairSessionDuration)
		defer timer.Stop()
		select {
		case <-timer.C:
			entry.mu.Lock()
			if entry.session.Status == PairStatusWaitingScan {
				entry.session.Status = PairStatusExpired
				entry.session.Message = "配对二维码已超时失效（90秒），请点击刷新二维码重试"
				entry.session.UpdatedAt = time.Now().UTC()
				shouldStop := !entry.stoppedWatch
				entry.stoppedWatch = true
				entry.mu.Unlock()
				if shouldStop {
					m.sendStopPairWatch(entry.deviceUUID, sessionID)
				}
				return
			}
			entry.mu.Unlock()
		case <-ctx.Done():
			return
		}
	}()

	snap := entry.snapshot()
	return &snap, nil
}

// GetSession returns the latest status snapshot of a pairing session belonging to deviceID.
func (m *WirelessAdbManager) GetSession(deviceID uint, sessionID string) (*WirelessAdbPairSession, bool) {
	m.mu.RLock()
	entry, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}

	entry.mu.Lock()
	if entry.session.DeviceID != deviceID {
		entry.mu.Unlock()
		return nil, false
	}
	if entry.session.Status == PairStatusWaitingScan && time.Now().UTC().After(entry.session.ExpiresAt) {
		entry.session.Status = PairStatusExpired
		entry.session.Message = "配对二维码已超时失效（90秒），请点击刷新二维码重试"
		entry.session.UpdatedAt = time.Now().UTC()
		if !entry.stoppedWatch {
			entry.stoppedWatch = true
			go m.sendStopPairWatch(entry.deviceUUID, sessionID)
		}
	}
	cp := entry.session
	if len(entry.session.PermissionSteps) > 0 {
		cp.PermissionSteps = append([]WirelessAdbPermissionStep(nil), entry.session.PermissionSteps...)
	}
	entry.mu.Unlock()
	return &cp, true
}

// CancelSession cancels an active QR pairing session and instructs the Agent to stop NsdManager discovery.
func (m *WirelessAdbManager) CancelSession(dev *model.Device, sessionID string) bool {
	if dev == nil {
		return false
	}
	m.mu.RLock()
	entry, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	if !ok {
		// Best-effort stop watch even if session was already evicted
		m.sendStopPairWatch(dev.DeviceUUID, sessionID)
		return false
	}

	entry.mu.Lock()
	if entry.session.DeviceID != dev.ID {
		entry.mu.Unlock()
		return false
	}
	if entry.session.Status == PairStatusWaitingScan || entry.session.Status == PairStatusPairing {
		entry.session.Status = PairStatusFailed
		entry.session.Message = "配对会话已取消"
		entry.session.UpdatedAt = time.Now().UTC()
	}
	shouldStop := !entry.stoppedWatch
	entry.stoppedWatch = true
	cancel := entry.cancel
	entry.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if shouldStop {
		m.sendStopPairWatch(dev.DeviceUUID, sessionID)
	}
	return true
}

// HandleWirelessDiscovered processes Smux 0x03 "adb_wireless_discovered" events emitted by the Android Agent.
func (m *WirelessAdbManager) HandleWirelessDiscovered(sess *tunnel.AgentSession, raw json.RawMessage) {
	if sess == nil || len(raw) == 0 {
		return
	}
	var ev wirelessDiscoveredEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		log.Printf("[wireless-adb] decode adb_wireless_discovered failed (device=%d): %v", sess.DeviceID, err)
		return
	}

	pairingPort := ev.PairingPort
	if pairingPort <= 0 && strings.EqualFold(ev.ServiceType, "pairing") && ev.Port > 0 {
		pairingPort = ev.Port
	}
	connectPort := ev.ConnectPort
	if connectPort <= 0 && strings.EqualFold(ev.ServiceType, "connect") && ev.Port > 0 {
		connectPort = ev.Port
	}

	if connectPort > 0 && connectPort <= 65535 {
		m.UpdateHeartbeatEndpoint(sess.DeviceID, 0, connectPort, "tls", true)
		m.notifyDiscoverWaiters(sess.DeviceID, ev.SessionID, connectPort)
	}

	entry := m.matchSessionForDiscovered(sess.DeviceID, ev.SessionID, ev.ServiceName)
	if entry == nil {
		return
	}

	var shouldStart bool
	entry.mu.Lock()
	if connectPort > 0 && connectPort <= 65535 {
		entry.session.ConnectPort = connectPort
		entry.session.UpdatedAt = time.Now().UTC()
		select {
		case entry.connectPortCh <- connectPort:
		default:
		}
	}
	if pairingPort > 0 && pairingPort <= 65535 && entry.session.Status == PairStatusWaitingScan && !entry.started {
		entry.started = true
		entry.session.PairingPort = pairingPort
		entry.session.Status = PairStatusPairing
		entry.session.Message = fmt.Sprintf("已发现本机配对端口 %d，正在通过反向隧道执行 SPAKE2+ 安全配对...", pairingPort)
		entry.session.UpdatedAt = time.Now().UTC()
		shouldStart = true
	}
	entry.mu.Unlock()

	if shouldStart {
		go m.executePairAndSetup(entry)
	}
}

func (m *WirelessAdbManager) notifyDiscoverWaiters(deviceID uint, sessionID string, connectPort int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, w := range m.discoverWaiters {
		if w.deviceID != deviceID {
			continue
		}
		if sessionID == "" || id == sessionID {
			select {
			case w.ch <- connectPort:
			default:
			}
		}
	}
}

// DiscoverLiveConnectPort triggers a short on-demand Agent NsdManager scan (openSettings=false) to
// resolve the phone's current random _adb-tls-connect._tcp port when Xiaomi/Android rotated ports.
func (m *WirelessAdbManager) DiscoverLiveConnectPort(ctx context.Context, dev *model.Device, wait time.Duration) (int, error) {
	if dev == nil {
		return 0, errors.New("device is nil")
	}
	if m.hub == nil || !m.hub.IsOnline(dev.DeviceUUID) {
		return 0, errors.New("device tunnel offline")
	}
	if wait <= 0 {
		wait = liveConnectDiscoverTimeout
		if wait <= 0 {
			wait = 3500 * time.Millisecond
		}
	}

	watchID := "wadb-probe-" + randomAlphaNum(10)
	waiter := &discoverWaiter{
		deviceID: dev.ID,
		ch:       make(chan int, 2),
	}

	m.mu.Lock()
	m.discoverWaiters[watchID] = waiter
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.discoverWaiters, watchID)
		m.mu.Unlock()
	}()

	if err := m.sendStartPairWatch(dev.DeviceUUID, watchID, "", 15, false); err != nil {
		return 0, err
	}
	defer m.sendStopPairWatch(dev.DeviceUUID, watchID)

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case port := <-waiter.ch:
		if port > 0 && port <= 65535 {
			m.persistDeviceAdbPort(dev.ID, port, "tls")
			return port, nil
		}
		return 0, errors.New("invalid discovered connect port")
	case <-timer.C:
		return 0, errors.New("timed out waiting for NsdManager wireless ADB port discovery")
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (m *WirelessAdbManager) matchSessionForDiscovered(deviceID uint, sessionID, serviceName string) *pairSessionEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if sessionID != "" {
		if e, ok := m.sessions[sessionID]; ok {
			e.mu.Lock()
			match := e.session.DeviceID == deviceID
			e.mu.Unlock()
			if match {
				return e
			}
		}
	}

	var fallback *pairSessionEntry
	var fallbackUpdated time.Time
	for _, e := range m.sessions {
		e.mu.Lock()
		sameDev := e.session.DeviceID == deviceID
		active := e.session.Status == PairStatusWaitingScan || e.session.Status == PairStatusPairing
		svcMatch := serviceName != "" && e.session.ServiceName != "" &&
			(strings.EqualFold(e.session.ServiceName, serviceName) || strings.Contains(serviceName, e.session.ServiceName))
		updated := e.session.UpdatedAt
		e.mu.Unlock()

		if !sameDev || !active {
			continue
		}
		if svcMatch {
			return e
		}
		if fallback == nil || updated.After(fallbackUpdated) {
			fallback = e
			fallbackUpdated = updated
		}
	}
	return fallback
}

// PairByCode performs immediate wireless ADB pairing using the phone's displayed pairingPort and 6-digit pairingCode.
func (m *WirelessAdbManager) PairByCode(ctx context.Context, dev *model.Device, opts PairByCodeOptions) (*WirelessAdbPairSession, error) {
	if dev == nil {
		return nil, errors.New("device is nil")
	}
	if opts.PairingPort <= 0 || opts.PairingPort > 65535 {
		return nil, errors.New("配对端口 pairingPort 无效（须在 1~65535 之间）")
	}
	code := strings.TrimSpace(opts.PairingCode)
	if code == "" {
		return nil, errors.New("6 位配对码 pairingCode 不能为空")
	}
	if m.hub == nil || !m.hub.IsOnline(dev.DeviceUUID) {
		return nil, errors.New("设备当前不在线，无法通过反向隧道连接手机配对端口")
	}
	if err := m.keyMgr.EnsureLoaded(); err != nil {
		return nil, fmt.Errorf("初始化服务端 ADB 密钥失败: %w", err)
	}

	m.cleanupOldSessionsLocked()

	now := time.Now().UTC()
	sessionID := "wadb-code-" + randomAlphaNum(10)
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	entry := &pairSessionEntry{
		session: WirelessAdbPairSession{
			SessionID:   sessionID,
			DeviceID:    dev.ID,
			ServiceName: "manual-code",
			Password:    code,
			Status:      PairStatusPairing,
			Message:     fmt.Sprintf("正在连接配对端口 %d 执行 SPAKE2+ 配对...", opts.PairingPort),
			PairingPort: opts.PairingPort,
			ConnectPort: opts.ConnectPort,
			ExpiresAt:   now.Add(45 * time.Second),
			UpdatedAt:   now,
		},
		deviceUUID:           dev.DeviceUUID,
		autoGrantPermissions: opts.AutoGrantPermissions,
		autoSwitchTcpip5555:  opts.AutoSwitchTcpip5555,
		connectPortCh:        make(chan int, 4),
		cancel:               cancel,
		ctx:                  runCtx,
		started:              true,
	}

	m.mu.Lock()
	m.sessions[sessionID] = entry
	m.mu.Unlock()

	// If caller did not provide connectPort and wants auto-setup, always trigger NsdManager discovery
	// in parallel so a fresh _adb-tls-connect._tcp port is captured (avoiding stale cached TLS ports
	// after the user toggles Wireless Debugging off/on).
	if opts.ConnectPort <= 0 && (opts.AutoGrantPermissions || opts.AutoSwitchTcpip5555) {
		if err := m.sendStartPairWatch(dev.DeviceUUID, sessionID, "", 20, false); err == nil {
			entry.mu.Lock()
			entry.watchStarted = true
			entry.mu.Unlock()
		}
	}

	m.executePairAndSetup(entry)
	snap := entry.snapshot()
	return &snap, nil
}

func (m *WirelessAdbManager) executePairAndSetup(entry *pairSessionEntry) {
	entry.mu.Lock()
	devID := entry.session.DeviceID
	devUUID := entry.deviceUUID
	sessionID := entry.session.SessionID
	pairingPort := entry.session.PairingPort
	password := entry.session.Password
	autoGrant := entry.autoGrantPermissions
	autoSwitch := entry.autoSwitchTcpip5555
	baseCtx := entry.ctx
	entry.mu.Unlock()

	if baseCtx == nil {
		baseCtx = context.Background()
	}

	stopWatchOnce := func() {
		entry.mu.Lock()
		shouldStop := entry.watchStarted && !entry.stoppedWatch
		entry.stoppedWatch = true
		entry.mu.Unlock()
		if shouldStop {
			m.sendStopPairWatch(devUUID, sessionID)
		}
	}

	fail := func(msg string) {
		entry.mu.Lock()
		entry.session.Status = PairStatusFailed
		entry.session.Message = msg
		entry.session.UpdatedAt = time.Now().UTC()
		entry.mu.Unlock()
		stopWatchOnce()
	}

	// 1. Dial phone's pairing port over Smux 0x02 LOCAL_ADB tunnel
	dialCtx, dialCancel := context.WithTimeout(baseCtx, 12*time.Second)
	rawConn, err := m.hub.DialDeviceLocalADB(dialCtx, devUUID, uint16(pairingPort))
	dialCancel()
	if err != nil {
		fail(fmt.Sprintf("连接手机配对端口 %d 失败：%v（请确认手机停留在无线调试配对界面且 Agent 在线）", pairingPort, err))
		return
	}

	// 2. Run TLS 1.3 + BoringSSL SPAKE2+ + encrypted PeerInfo exchange
	pairCtx, pairCancel := context.WithTimeout(baseCtx, 15*time.Second)
	_, err = PairOverConn(pairCtx, rawConn, password, m.keyMgr)
	pairCancel()
	_ = rawConn.Close()
	if err != nil {
		fail(fmt.Sprintf("无线调试 SPAKE2+ 配对握手失败：%v（请检查配对码是否正确或二维码是否已过期）", err))
		return
	}

	// 3. Resolve ordered connect port candidates (fresh NsdManager report first, then cached/DB fallbacks)
	connectCandidates := m.resolveConnectPortsForSession(baseCtx, entry, devID)
	primaryPort := 0
	if len(connectCandidates) > 0 {
		primaryPort = connectCandidates[0]
		entry.mu.Lock()
		entry.session.ConnectPort = primaryPort
		entry.mu.Unlock()
	}

	// 4. If no auto-setup requested, pairing itself is complete!
	if !autoGrant && !autoSwitch {
		stopWatchOnce()
		if primaryPort > 0 {
			m.persistDeviceAdbPort(devID, primaryPort, "tls")
		}
		entry.mu.Lock()
		entry.session.Status = PairStatusReady
		entry.session.FinalAdbPort = primaryPort
		entry.session.Message = "无线调试安全配对成功！服务端持久化证书已授信，后续可直接连接远程 WebADB"
		entry.session.UpdatedAt = time.Now().UTC()
		entry.mu.Unlock()
		return
	}

	if len(connectCandidates) == 0 {
		stopWatchOnce()
		entry.mu.Lock()
		entry.session.Status = PairStatusReady
		entry.session.FinalAdbPort = 0
		entry.session.Message = "无线调试配对成功！但未自动探测到无线调试主端口，请确认手机「无线调试」开关已打开后点击「一键补权」"
		entry.session.UpdatedAt = time.Now().UTC()
		entry.mu.Unlock()
		return
	}

	// 5. Connect to phone's wireless TLS ADB port via STLS (retrying any fallback/newly discovered ports)
	initialStatus := PairStatusGrantingPermissions
	initialMsg := fmt.Sprintf("配对成功！正在连接端口 %d 自动补授管控权限...", primaryPort)
	if !autoGrant && autoSwitch {
		initialStatus = PairStatusSwitchingTcpip
		initialMsg = fmt.Sprintf("配对成功！正在连接端口 %d 切换持久 tcpip:5555...", primaryPort)
	}
	entry.mu.Lock()
	entry.session.Status = initialStatus
	entry.session.Message = initialMsg
	entry.session.UpdatedAt = time.Now().UTC()
	entry.mu.Unlock()

	adbClient, connectPort, err := m.dialFirstConnectCandidate(baseCtx, entry, devUUID, connectCandidates)
	stopWatchOnce()
	if err != nil {
		// Pairing itself succeeded; expose partial success clearly rather than pretending pairing failed.
		m.persistDeviceAdbPort(devID, primaryPort, "tls")
		entry.mu.Lock()
		entry.session.Status = PairStatusReady
		entry.session.FinalAdbPort = primaryPort
		entry.session.Message = fmt.Sprintf("配对已成功，但自动连接端口 %v 执行补权时失败（%v）；您可直接尝试连接 WebADB 或稍后点击「一键补权」", connectCandidates, err)
		entry.session.UpdatedAt = time.Now().UTC()
		entry.mu.Unlock()
		return
	}
	defer adbClient.Close()

	entry.mu.Lock()
	entry.session.ConnectPort = connectPort
	entry.mu.Unlock()

	setupCtx, setupCancel := context.WithTimeout(baseCtx, 35*time.Second)
	defer setupCancel()

	var result *WirelessAdbAutoSetupResult
	if autoGrant && autoSwitch {
		// Run permissions first, then update session status to switching_tcpip before tcpip:5555
		permRes := RunAutoSetup(setupCtx, adbClient, true, false, connectPort)
		entry.mu.Lock()
		entry.session.Status = PairStatusSwitchingTcpip
		entry.session.PermissionSteps = append([]WirelessAdbPermissionStep(nil), permRes.PermissionSteps...)
		entry.session.SecuritySettingsBlocked = permRes.SecuritySettingsBlocked
		entry.session.Message = "权限补授完成，正在切换持久端口 tcpip:5555..."
		entry.session.UpdatedAt = time.Now().UTC()
		entry.mu.Unlock()

		tcpRes := RunAutoSetup(setupCtx, adbClient, false, true, connectPort)
		result = permRes
		result.PermissionSteps = append(result.PermissionSteps, tcpRes.PermissionSteps...)
		result.FinalAdbPort = tcpRes.FinalAdbPort
		result.AdbdMode = tcpRes.AdbdMode
		if result.SecuritySettingsBlocked {
			result.Message = permRes.Message
		} else {
			result.Message = tcpRes.Message
		}
	} else {
		result = RunAutoSetup(setupCtx, adbClient, autoGrant, autoSwitch, connectPort)
	}

	finalPort := result.FinalAdbPort
	if finalPort <= 0 {
		finalPort = connectPort
	}
	m.persistDeviceAdbPort(devID, finalPort, result.AdbdMode)

	entry.mu.Lock()
	entry.session.Status = PairStatusReady
	entry.session.FinalAdbPort = finalPort
	entry.session.SecuritySettingsBlocked = result.SecuritySettingsBlocked
	entry.session.PermissionSteps = result.PermissionSteps
	entry.session.Message = result.Message
	entry.session.UpdatedAt = time.Now().UTC()
	entry.mu.Unlock()
}

func (m *WirelessAdbManager) resolveConnectPortsForSession(ctx context.Context, entry *pairSessionEntry, deviceID uint) []int {
	seen := make(map[int]struct{})
	var out []int
	add := func(p int) {
		if p <= 0 || p > 65535 {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	entry.mu.Lock()
	explicitOrDiscovered := entry.session.ConnectPort
	watchActive := entry.watchStarted
	entry.mu.Unlock()

	// Drain any freshly arrived NSD connect port first (takes priority over stale caches).
	if explicitOrDiscovered <= 0 {
		select {
		case p := <-entry.connectPortCh:
			if p > 0 {
				explicitOrDiscovered = p
			}
		default:
		}
	}

	// If an NsdManager watch is active and no fresh connect port has arrived yet, wait briefly
	// for live discovery BEFORE falling back to potentially stale cached GetLiveEndpoint ports.
	if explicitOrDiscovered <= 0 && watchActive {
		waitDur := connectPortDiscoverWait
		if waitDur <= 0 {
			waitDur = 4 * time.Second
		}
		waitTimer := time.NewTimer(waitDur)
		select {
		case port := <-entry.connectPortCh:
			if port > 0 {
				explicitOrDiscovered = port
			}
		case <-waitTimer.C:
		case <-ctx.Done():
		}
		waitTimer.Stop()
	}

	add(explicitOrDiscovered)
	if tlsPort, _ := m.GetLiveEndpoint(deviceID); tlsPort > 0 {
		add(tlsPort)
	}
	if m.db != nil {
		var dev model.Device
		if err := m.db.Select("id", "adbd_port", "adbd_listening").First(&dev, deviceID).Error; err == nil {
			if dev.AdbdPort > 0 && dev.AdbdListening {
				add(dev.AdbdPort)
			}
		}
	}
	return out
}

func (m *WirelessAdbManager) dialFirstConnectCandidate(ctx context.Context, entry *pairSessionEntry, devUUID string, candidates []int) (*AdbClient, int, error) {
	var lastErr error
	ordered := append([]int(nil), candidates...)
	hasCandidate := func(port int) bool {
		for _, existing := range ordered {
			if existing == port {
				return true
			}
		}
		return false
	}
	drainFreshPorts := func() {
		for {
			select {
			case freshPort := <-entry.connectPortCh:
				if freshPort > 0 && freshPort <= 65535 && !hasCandidate(freshPort) {
					// Prepend freshly discovered NSD port so rotated ports take top priority.
					ordered = append([]int{freshPort}, ordered...)
				}
			default:
				return
			}
		}
	}

	delays := postPairingConnectRetryDelays
	maxRounds := 1 + len(delays)
	for round := 0; round < maxRounds; round++ {
		if round > 0 {
			select {
			case <-time.After(delays[round-1]):
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			}
		}
		drainFreshPorts()
		for _, p := range ordered {
			client, err := m.dialAndConnectAdbOnce(ctx, devUUID, p)
			if err == nil {
				return client, p, nil
			}
			lastErr = err
		}
		if !isRetryablePostPairConnectError(lastErr) {
			break
		}
	}
	return nil, 0, lastErr
}

func isRetryablePostPairConnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func (m *WirelessAdbManager) dialAndConnectAdbOnce(ctx context.Context, devUUID string, port int) (*AdbClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	rawConn, err := m.hub.DialDeviceLocalADB(dialCtx, devUUID, uint16(port))
	cancel()
	if err != nil {
		return nil, err
	}
	connCtx, connCancel := context.WithTimeout(ctx, 12*time.Second)
	client, err := ConnectAdb(connCtx, rawConn, m.keyMgr)
	connCancel()
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return client, nil
}

func (m *WirelessAdbManager) dialAndConnectAdbWithRetry(ctx context.Context, devUUID string, port int, maxAttempts int) (*AdbClient, error) {
	if maxAttempts <= 1 {
		return m.dialAndConnectAdbOnce(ctx, devUUID, port)
	}
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := 450 * time.Millisecond
			if attempt-1 < len(postPairingConnectRetryDelays) {
				delay = postPairingConnectRetryDelays[attempt-1]
			}
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		client, err := m.dialAndConnectAdbOnce(ctx, devUUID, port)
		if err == nil {
			return client, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// RunAutoSetupOnDevice connects to an already-paired (TLS) or tcpip:5555 device and runs permission
// grants and/or tcpip:5555 switching. If all cached/known ports fail, it triggers an on-demand
// NsdManager scan to discover Xiaomi/Android's rotated random wireless TLS port.
func (m *WirelessAdbManager) RunAutoSetupOnDevice(ctx context.Context, dev *model.Device, opts AutoSetupOptions) (*WirelessAdbAutoSetupResult, error) {
	if dev == nil {
		return nil, errors.New("device is nil")
	}
	if m.hub == nil || !m.hub.IsOnline(dev.DeviceUUID) {
		return nil, errors.New("设备当前不在线，无法执行远程 ADB 自动配置")
	}
	if err := m.keyMgr.EnsureLoaded(); err != nil {
		return nil, fmt.Errorf("初始化服务端 ADB 密钥失败: %w", err)
	}

	ports := m.candidateConnectPorts(dev, opts.Port)
	tried := make(map[int]struct{}, len(ports)+1)
	var (
		adbClient *AdbClient
		usedPort  int
		lastErr   error
	)
	for _, p := range ports {
		tried[p] = struct{}{}
		client, err := m.dialAndConnectAdbOnce(ctx, dev.DeviceUUID, p)
		if err == nil {
			adbClient = client
			usedPort = p
			break
		}
		lastErr = err
	}
	if adbClient == nil {
		if freshPort, discErr := m.DiscoverLiveConnectPort(ctx, dev, 0); discErr == nil && freshPort > 0 {
			if _, already := tried[freshPort]; !already {
				ports = append(ports, freshPort)
				client, err := m.dialAndConnectAdbWithRetry(ctx, dev.DeviceUUID, freshPort, 2)
				if err == nil {
					adbClient = client
					usedPort = freshPort
				} else {
					lastErr = err
				}
			}
		}
	}
	if adbClient == nil {
		if len(ports) == 0 {
			return nil, errors.New("未找到可用的设备 ADB 端口，请先完成无线调试配对或手动指定端口")
		}
		return nil, fmt.Errorf("连接设备 ADB 端口 %v 失败：%v（若尚未配对请先使用无线调试二维码/配对码配对）", ports, lastErr)
	}
	defer adbClient.Close()

	runCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	result := RunAutoSetup(runCtx, adbClient, opts.GrantPermissions, opts.SwitchTcpip5555, usedPort)
	finalPort := result.FinalAdbPort
	if finalPort <= 0 {
		finalPort = usedPort
	}
	m.persistDeviceAdbPort(dev.ID, finalPort, result.AdbdMode)
	return result, nil
}

func (m *WirelessAdbManager) candidateConnectPorts(dev *model.Device, explicitPort int) []int {
	seen := make(map[int]struct{})
	var out []int
	add := func(p int) {
		if p <= 0 || p > 65535 {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	if explicitPort > 0 {
		add(explicitPort)
	}

	tlsPort, mode := m.GetLiveEndpoint(dev.ID)
	if mode == "tls" && tlsPort > 0 {
		add(tlsPort)
		add(dev.AdbdPort)
		add(5555)
	} else {
		add(dev.AdbdPort)
		add(tlsPort)
		add(5555)
	}
	return out
}

func (m *WirelessAdbManager) persistDeviceAdbPort(deviceID uint, port int, mode string) {
	if deviceID == 0 || port <= 0 {
		return
	}
	if m.db != nil {
		_ = m.db.Model(&model.Device{}).Where("id = ?", deviceID).Updates(map[string]any{
			"adbd_port":      port,
			"adbd_listening": true,
		}).Error
	}
	tlsPort := 0
	if mode == "tls" && port != 5555 {
		tlsPort = port
	}
	m.UpdateHeartbeatEndpoint(deviceID, port, tlsPort, mode, true)
}

func (m *WirelessAdbManager) sendStartPairWatch(deviceUUID, sessionID, serviceName string, durationSec int, openSettings bool) error {
	if m.hub == nil {
		return errors.New("tunnel hub not configured")
	}
	cmdID := "wadb-watch-" + randomAlphaNum(8)
	return m.hub.SendRPC(deviceUUID, tunnel.MsgCommand, cmdID, map[string]any{
		"commandId":   cmdID,
		"commandType": "start_wireless_adb_pair_watch",
		"payload": map[string]any{
			"sessionId":    sessionID,
			"serviceName":  serviceName,
			"durationSec":  durationSec,
			"openSettings": openSettings,
		},
	})
}

func (m *WirelessAdbManager) sendStopPairWatch(deviceUUID, sessionID string) {
	if m.hub == nil || deviceUUID == "" {
		return
	}
	cmdID := "wadb-stop-" + randomAlphaNum(8)
	_ = m.hub.SendRPC(deviceUUID, tunnel.MsgCommand, cmdID, map[string]any{
		"commandId":   cmdID,
		"commandType": "stop_wireless_adb_pair_watch",
		"payload": map[string]any{
			"sessionId": sessionID,
		},
	})
}

func (m *WirelessAdbManager) cleanupOldSessionsLocked() {
	cutoff := time.Now().UTC().Add(-15 * time.Minute)
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, entry := range m.sessions {
		entry.mu.Lock()
		old := entry.session.UpdatedAt.Before(cutoff) && entry.session.Status != PairStatusWaitingScan && entry.session.Status != PairStatusPairing
		entry.mu.Unlock()
		if old {
			delete(m.sessions, id)
		}
	}
}

// PairOverConn runs the full AOSP PairingConnectionCtx client (Alice) protocol over rawConn:
// TLS 1.3 handshake -> ExportKeyingMaterial("adb-label\x00", 64) -> SPAKE2+ -> encrypted 8192B PeerInfo.
func PairOverConn(ctx context.Context, rawConn net.Conn, password string, keyMgr *AdbKeyManager) (string, error) {
	if rawConn == nil {
		return "", errors.New("nil pairing connection")
	}
	if keyMgr == nil {
		return "", errors.New("nil adb key manager")
	}
	tlsCfg, err := keyMgr.ClientTLSConfig()
	if err != nil {
		return "", fmt.Errorf("load adb tls config: %w", err)
	}
	pubKeyBytes, err := keyMgr.AndroidPublicKeyBytes()
	if err != nil {
		return "", fmt.Errorf("encode android rsa pubkey: %w", err)
	}
	if len(pubKeyBytes) > pairingPeerInfoSize-1 {
		return "", fmt.Errorf("android rsa pubkey too large: %d", len(pubKeyBytes))
	}

	applyConnDeadline(ctx, rawConn, 15*time.Second)
	defer clearConnDeadline(rawConn)

	tlsConn := tls.Client(rawConn, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("pairing TLS 1.3 handshake: %w", err)
	}

	state := tlsConn.ConnectionState()
	exported, err := state.ExportKeyingMaterial(adbTLSExporterLabel, nil, adbTLSExporterLen)
	if err != nil {
		return "", fmt.Errorf("export TLS keying material: %w", err)
	}

	spakePassword := make([]byte, 0, len(password)+len(exported))
	spakePassword = append(spakePassword, []byte(password)...)
	spakePassword = append(spakePassword, exported...)

	spake, err := NewAdbPairingSpake2(Spake2RoleAlice)
	if err != nil {
		return "", err
	}
	ourMsg, err := spake.GenerateMsg(spakePassword)
	if err != nil {
		return "", fmt.Errorf("spake2 generate msg: %w", err)
	}

	if err := writePairingPacket(tlsConn, pairingPacketSpake2Msg, ourMsg); err != nil {
		return "", fmt.Errorf("send SPAKE2_MSG: %w", err)
	}

	pktType, peerMsg, err := readPairingPacket(tlsConn)
	if err != nil {
		return "", fmt.Errorf("read peer SPAKE2_MSG: %w", err)
	}
	if pktType != pairingPacketSpake2Msg {
		return "", fmt.Errorf("unexpected pairing packet type %d (want SPAKE2_MSG=0)", pktType)
	}

	sharedKey, err := spake.ProcessMsg(peerMsg)
	if err != nil {
		return "", fmt.Errorf("spake2 process peer msg: %w", err)
	}
	pairingCipher, err := NewAdbPairingCipher(sharedKey)
	if err != nil {
		return "", fmt.Errorf("init pairing cipher: %w", err)
	}

	// Build 8192-byte PeerInfo struct: [type:1B = ADB_RSA_PUB_KEY(0)][data:8191B zero-padded]
	var ourPeerInfo [pairingPeerInfoSize]byte
	ourPeerInfo[0] = peerInfoAdbRsaPubKey
	copy(ourPeerInfo[1:], pubKeyBytes)

	encPeerInfo, err := pairingCipher.Encrypt(ourPeerInfo[:])
	if err != nil {
		return "", fmt.Errorf("encrypt PeerInfo: %w", err)
	}
	if err := writePairingPacket(tlsConn, pairingPacketPeerInfo, encPeerInfo); err != nil {
		return "", fmt.Errorf("send PEER_INFO: %w", err)
	}

	pktType, peerEncInfo, err := readPairingPacket(tlsConn)
	if err != nil {
		return "", fmt.Errorf("read peer PEER_INFO: %w", err)
	}
	if pktType != pairingPacketPeerInfo {
		return "", fmt.Errorf("unexpected pairing packet type %d (want PEER_INFO=1)", pktType)
	}

	decPeerInfo, err := pairingCipher.Decrypt(peerEncInfo)
	if err != nil {
		return "", fmt.Errorf("decrypt peer PEER_INFO (wrong pairing password?): %w", err)
	}
	if len(decPeerInfo) != pairingPeerInfoSize {
		return "", fmt.Errorf("unexpected decrypted PeerInfo size %d (want %d)", len(decPeerInfo), pairingPeerInfoSize)
	}

	// Extract NUL-terminated device GUID string from decPeerInfo[1:]
	guidRaw := decPeerInfo[1:]
	if idx := strings.IndexByte(string(guidRaw), 0); idx >= 0 {
		guidRaw = guidRaw[:idx]
	}
	return strings.TrimSpace(string(guidRaw)), nil
}

// HandlePairingServerOverConn implements the symmetric Android adbd pairing server (Bob) role over
// TLS 1.3 for end-to-end loopback tests and protocol verification.
func HandlePairingServerOverConn(ctx context.Context, rawConn net.Conn, password string, serverCert tls.Certificate, deviceGUID string) (string, error) {
	applyConnDeadline(ctx, rawConn, 15*time.Second)
	defer clearConnDeadline(rawConn)

	tlsConn := tls.Server(rawConn, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		MinVersion:   tls.VersionTLS13,
	})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("server pairing TLS 1.3 handshake: %w", err)
	}

	state := tlsConn.ConnectionState()
	exported, err := state.ExportKeyingMaterial(adbTLSExporterLabel, nil, adbTLSExporterLen)
	if err != nil {
		return "", fmt.Errorf("server export TLS keying material: %w", err)
	}
	spakePassword := make([]byte, 0, len(password)+len(exported))
	spakePassword = append(spakePassword, []byte(password)...)
	spakePassword = append(spakePassword, exported...)

	spake, err := NewAdbPairingSpake2(Spake2RoleBob)
	if err != nil {
		return "", err
	}
	ourMsg, err := spake.GenerateMsg(spakePassword)
	if err != nil {
		return "", err
	}

	pktType, clientMsg, err := readPairingPacket(tlsConn)
	if err != nil {
		return "", err
	}
	if pktType != pairingPacketSpake2Msg {
		return "", fmt.Errorf("server expected SPAKE2_MSG, got %d", pktType)
	}
	if err := writePairingPacket(tlsConn, pairingPacketSpake2Msg, ourMsg); err != nil {
		return "", err
	}

	sharedKey, err := spake.ProcessMsg(clientMsg)
	if err != nil {
		return "", err
	}
	pairingCipher, err := NewAdbPairingCipher(sharedKey)
	if err != nil {
		return "", err
	}

	pktType, clientEncPeer, err := readPairingPacket(tlsConn)
	if err != nil {
		return "", err
	}
	if pktType != pairingPacketPeerInfo {
		return "", fmt.Errorf("server expected PEER_INFO, got %d", pktType)
	}
	decClientPeer, err := pairingCipher.Decrypt(clientEncPeer)
	if err != nil {
		return "", err
	}
	if len(decClientPeer) != pairingPeerInfoSize || decClientPeer[0] != peerInfoAdbRsaPubKey {
		return "", fmt.Errorf("invalid client PeerInfo: len=%d type=%d", len(decClientPeer), decClientPeer[0])
	}

	var serverPeerInfo [pairingPeerInfoSize]byte
	serverPeerInfo[0] = peerInfoAdbDeviceGuid
	copy(serverPeerInfo[1:], []byte(deviceGUID))
	encServerPeer, err := pairingCipher.Encrypt(serverPeerInfo[:])
	if err != nil {
		return "", err
	}
	if err := writePairingPacket(tlsConn, pairingPacketPeerInfo, encServerPeer); err != nil {
		return "", err
	}

	pubRaw := decClientPeer[1:]
	if idx := strings.IndexByte(string(pubRaw), 0); idx >= 0 {
		pubRaw = pubRaw[:idx]
	}
	return string(pubRaw), nil
}

func writePairingPacket(w io.Writer, pktType byte, payload []byte) error {
	if len(payload) > pairingMaxPayloadSize {
		return fmt.Errorf("pairing payload too large: %d", len(payload))
	}
	frame := make([]byte, pairingPacketHeaderSize+len(payload))
	frame[0] = pairingPacketVersion
	frame[1] = pktType
	binary.BigEndian.PutUint32(frame[2:6], uint32(len(payload)))
	copy(frame[6:], payload)
	_, err := w.Write(frame)
	return err
}

func readPairingPacket(r io.Reader) (byte, []byte, error) {
	var hdr [pairingPacketHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if hdr[0] != pairingPacketVersion {
		return 0, nil, fmt.Errorf("unsupported pairing packet version %d", hdr[0])
	}
	payloadLen := binary.BigEndian.Uint32(hdr[2:6])
	if payloadLen == 0 || payloadLen > pairingMaxPayloadSize {
		return 0, nil, fmt.Errorf("invalid pairing packet payload length %d", payloadLen)
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[1], payload, nil
}

const alphaNumChars = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randomAlphaNum(n int) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(alphaNumChars)))
	for i := 0; i < n; i++ {
		num, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = alphaNumChars[i%len(alphaNumChars)]
			continue
		}
		out[i] = alphaNumChars[num.Int64()]
	}
	return string(out)
}
