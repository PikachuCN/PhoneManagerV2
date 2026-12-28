package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xtaci/smux"
)

// AuthFunc validates an incoming tunnel device credential (uuid + secret) and returns the DB deviceID.
type AuthFunc func(deviceUUID, deviceSecret string) (uint, error)

// Hub manages all active Smux v2 reverse tunnel sessions across connected phones.
type Hub struct {
	mu       sync.RWMutex
	byUUID   map[string]*AgentSession
	byID     map[uint]*AgentSession
	nextSeq  atomic.Uint64
	tlsLn    net.Listener
	tlsClose sync.Once

	// Lifecycle and Control RPC callbacks wired by the application layer
	OnConnect          func(sess *AgentSession)
	OnDisconnect       func(sess *AgentSession)
	OnHeartbeat        func(sess *AgentSession, payload json.RawMessage) (any, error)
	OnCommandAck       func(sess *AgentSession, payload json.RawMessage)
	OnLogs             func(sess *AgentSession, payload json.RawMessage)
	OnAccMessage       func(sess *AgentSession, msg *ControlMessage)
	OnSnapshot              func(sess *AgentSession, payload json.RawMessage)
	OnProjectionStream      func(sess *AgentSession, stream *smux.Stream)
	OnRecordStatus          func(sess *AgentSession, payload json.RawMessage)
	OnWirelessAdbDiscovered func(sess *AgentSession, payload json.RawMessage)
}

func NewHub() *Hub {
	return &Hub{
		byUUID: make(map[string]*AgentSession),
		byID:   make(map[uint]*AgentSession),
	}
}

// ServeWebSocket wraps an already-authenticated WebSocket connection in Smux v2 and blocks until disconnect.
func (h *Hub) ServeWebSocket(ws *websocket.Conn, deviceID uint, deviceUUID string) error {
	conn := NewWSNetConn(ws)
	return h.ServeConn(conn, deviceID, deviceUUID)
}

// ServeConn starts a Smux v2 server session over an authenticated net.Conn (WS or TLS TCP)
// and blocks until the tunnel closes.
func (h *Hub) ServeConn(conn net.Conn, deviceID uint, deviceUUID string) error {
	smuxSess, err := smux.Server(conn, SmuxConfig())
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smux server init: %w", err)
	}

	sessID := h.nextSeq.Add(1)
	remoteAddr := ""
	if conn.RemoteAddr() != nil {
		remoteAddr = conn.RemoteAddr().String()
	}
	agentSess := newAgentSession(sessID, deviceID, deviceUUID, remoteAddr, smuxSess, h)

	h.register(agentSess)
	agentSess.RunAcceptLoop()
	return nil
}

func (h *Hub) register(s *AgentSession) {
	h.mu.Lock()
	old := h.byUUID[s.DeviceUUID]
	var oldByID *AgentSession
	if s.DeviceID > 0 {
		oldByID = h.byID[s.DeviceID]
		if oldByID != nil && oldByID.DeviceUUID != s.DeviceUUID {
			delete(h.byUUID, oldByID.DeviceUUID)
		}
		h.byID[s.DeviceID] = s
	}
	h.byUUID[s.DeviceUUID] = s
	h.mu.Unlock()

	// Evict previous half-open session for the same device without racing against unregister.
	if old != nil && old.SessionID != s.SessionID {
		go old.Close()
	}
	if oldByID != nil && oldByID != old && oldByID.SessionID != s.SessionID {
		go oldByID.Close()
	}
	if h.OnConnect != nil {
		h.OnConnect(s)
	}
}

func (h *Hub) unregister(s *AgentSession) {
	h.mu.Lock()
	removed := false
	if cur, ok := h.byUUID[s.DeviceUUID]; ok && cur.SessionID == s.SessionID {
		delete(h.byUUID, s.DeviceUUID)
		removed = true
	}
	if s.DeviceID > 0 {
		if cur, ok := h.byID[s.DeviceID]; ok && cur.SessionID == s.SessionID {
			delete(h.byID, s.DeviceID)
		}
	}
	h.mu.Unlock()

	if removed && h.OnDisconnect != nil {
		h.OnDisconnect(s)
	}
}

// GetByUUID returns the active tunnel session for a device UUID.
func (h *Hub) GetByUUID(deviceUUID string) (*AgentSession, bool) {
	h.mu.RLock()
	s, ok := h.byUUID[deviceUUID]
	h.mu.RUnlock()
	if !ok || s.IsClosed() {
		return nil, false
	}
	return s, true
}

// GetByDeviceID returns the active tunnel session for a device database ID.
func (h *Hub) GetByDeviceID(deviceID uint) (*AgentSession, bool) {
	h.mu.RLock()
	s, ok := h.byID[deviceID]
	h.mu.RUnlock()
	if !ok || s.IsClosed() {
		return nil, false
	}
	return s, true
}

// IsOnline reports whether a device currently has an open Smux v2 reverse tunnel.
func (h *Hub) IsOnline(deviceUUID string) bool {
	_, ok := h.GetByUUID(deviceUUID)
	return ok
}

// IsDeviceIDOnline reports whether a device ID currently has an open tunnel.
func (h *Hub) IsDeviceIDOnline(deviceID uint) bool {
	_, ok := h.GetByDeviceID(deviceID)
	return ok
}

// OnlineCount returns the count of currently connected devices.
func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	count := 0
	for _, s := range h.byUUID {
		if !s.IsClosed() {
			count++
		}
	}
	return count
}

// TotalActiveStreams returns the sum of active Smux streams across all connected phones.
func (h *Hub) TotalActiveStreams() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	total := 0
	for _, s := range h.byUUID {
		total += s.ActiveStreams()
	}
	return total
}

// OnlineDeviceIDs returns a snapshot slice of all currently connected device IDs.
func (h *Hub) OnlineDeviceIDs() []uint {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]uint, 0, len(h.byID))
	for id, s := range h.byID {
		if !s.IsClosed() {
			ids = append(ids, id)
		}
	}
	return ids
}

// DialDeviceProxy opens a 4G/5G PROXY_TCP stream to the target device by UUID.
func (h *Hub) DialDeviceProxy(ctx context.Context, deviceUUID string, netPolicy byte, host string, port uint16) (net.Conn, error) {
	sess, ok := h.GetByUUID(deviceUUID)
	if !ok {
		return nil, errors.New("device tunnel offline")
	}
	return sess.DialProxyTCP(ctx, netPolicy, host, port)
}

// DialDeviceIDProxy opens a 4G/5G PROXY_TCP stream looking up the active Smux session primarily by deviceID
// and falling back to fallbackUUID (preventing stale cached UUID failures after factory-reset device merges).
func (h *Hub) DialDeviceIDProxy(ctx context.Context, deviceID uint, fallbackUUID string, netPolicy byte, host string, port uint16) (net.Conn, error) {
	if deviceID > 0 {
		if sess, ok := h.GetByDeviceID(deviceID); ok {
			return sess.DialProxyTCP(ctx, netPolicy, host, port)
		}
	}
	if strings.TrimSpace(fallbackUUID) != "" {
		if sess, ok := h.GetByUUID(fallbackUUID); ok {
			return sess.DialProxyTCP(ctx, netPolicy, host, port)
		}
	}
	return nil, errors.New("device tunnel offline")
}

// DialDeviceLocalADB opens a LOCAL_ADB stream to 127.0.0.1:<port> on the target device.
func (h *Hub) DialDeviceLocalADB(ctx context.Context, deviceUUID string, adbPort uint16) (net.Conn, error) {
	sess, ok := h.GetByUUID(deviceUUID)
	if !ok {
		return nil, errors.New("device tunnel offline")
	}
	return sess.DialLocalADB(ctx, adbPort)
}

// SendRPC sends a control RPC message to a connected device.
func (h *Hub) SendRPC(deviceUUID, msgType, id string, payload any) error {
	sess, ok := h.GetByUUID(deviceUUID)
	if !ok {
		return errors.New("device tunnel offline")
	}
	return sess.SendRPC(msgType, id, payload)
}

// StartTLSListener starts an optional raw TCP+TLS tunnel listener for direct low-latency connections.
// Handshake line: "AUTH <deviceUuid> <deviceSecret>\n" -> server replies "OK\n" then upgrades to Smux v2.
func (h *Hub) StartTLSListener(addr, certFile, keyFile string, authFn AuthFunc) error {
	if strings.TrimSpace(addr) == "" {
		return nil
	}
	var ln net.Listener
	var err error
	if certFile != "" && keyFile != "" {
		cert, loadErr := tls.LoadX509KeyPair(certFile, keyFile)
		if loadErr != nil {
			return fmt.Errorf("load tunnel TLS cert: %w", loadErr)
		}
		ln, err = tls.Listen("tcp", addr, &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		})
	} else {
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("listen raw tunnel %s: %w", addr, err)
	}
	h.tlsLn = ln

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go h.handleRawConn(conn, authFn)
		}
	}()
	return nil
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

func (h *Hub) handleRawConn(conn net.Conn, authFn AuthFunc) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	parts := strings.Fields(strings.TrimSpace(line))
	if len(parts) != 3 || parts[0] != "AUTH" {
		_, _ = conn.Write([]byte("ERR invalid handshake\n"))
		_ = conn.Close()
		return
	}
	devID, err := authFn(parts[1], parts[2])
	if err != nil {
		_, _ = conn.Write([]byte("ERR unauthorized\n"))
		_ = conn.Close()
		return
	}
	if _, err := conn.Write([]byte("OK\n")); err != nil {
		_ = conn.Close()
		return
	}

	wrapped := &bufferedConn{Conn: conn, r: br}
	if err := h.ServeConn(wrapped, devID, parts[1]); err != nil {
		log.Printf("[tunnel] raw session closed for %s: %v", parts[1], err)
	}
}

// CloseAll gracefully closes all active device tunnel sessions and optional raw listener.
func (h *Hub) CloseAll() {
	h.tlsClose.Do(func() {
		if h.tlsLn != nil {
			_ = h.tlsLn.Close()
		}
	})
	h.mu.RLock()
	sessions := make([]*AgentSession, 0, len(h.byUUID))
	for _, s := range h.byUUID {
		sessions = append(sessions, s)
	}
	h.mu.RUnlock()

	for _, s := range sessions {
		_ = s.Close()
	}
}
