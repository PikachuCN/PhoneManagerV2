package socks5

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Server runs the Unified Smart Routing SOCKS5 listener (e.g. :1080) and coordinates
// traffic accounting shared with PortManager.
type Server struct {
	db     *gorm.DB
	hub    *tunnel.Hub
	cfg    config.Socks5Config
	router *Router

	mu        sync.Mutex
	ln        net.Listener
	boundAddr string
	closed    atomic.Bool

	activeConns atomic.Int64
	totalTx     atomic.Int64
	totalRx     atomic.Int64
	acctConns   sync.Map // accountID (uint) -> *atomic.Int64
}

func NewServer(db *gorm.DB, hub *tunnel.Hub, cfg config.Socks5Config) *Server {
	return &Server{
		db:     db,
		hub:    hub,
		cfg:    cfg,
		router: NewRouter(db, hub, time.Duration(cfg.StickyTTLSeconds)*time.Second),
	}
}

// Start begins listening on cfg.UnifiedAddr (if enabled).
func (s *Server) Start() error {
	if !s.cfg.Enabled || strings.TrimSpace(s.cfg.UnifiedAddr) == "" {
		return nil
	}
	ln, err := net.Listen("tcp", s.cfg.UnifiedAddr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ln = ln
	s.boundAddr = ln.Addr().String()
	s.mu.Unlock()

	go s.acceptLoop(ln)
	return nil
}

// Addr returns the actual bound TCP address of the unified SOCKS5 server.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundAddr
}

// Close shuts down the unified SOCKS5 listener.
func (s *Server) Close() error {
	s.closed.Store(true)
	s.mu.Lock()
	ln := s.ln
	s.ln = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// Stats returns live unified SOCKS5 metrics.
func (s *Server) Stats() (activeConns, totalTx, totalRx int64) {
	return s.activeConns.Load(), s.totalTx.Load(), s.totalRx.Load()
}

// AccountActiveConns returns current concurrent connections for an account.
func (s *Server) AccountActiveConns(accountID uint) int64 {
	if v, ok := s.acctConns.Load(accountID); ok {
		return v.(*atomic.Int64).Load()
	}
	return 0
}

func (s *Server) incAccountConn(accountID uint, delta int64) int64 {
	v, _ := s.acctConns.LoadOrStore(accountID, &atomic.Int64{})
	return v.(*atomic.Int64).Add(delta)
}

func (s *Server) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.closed.Load() {
				return
			}
			continue
		}
		go s.handleUnifiedConn(conn)
	}
}

func (s *Server) handleUnifiedConn(conn net.Conn) {
	defer conn.Close()
	start := time.Now()
	clientIP := extractRemoteIP(conn.RemoteAddr())

	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	methods, err := readMethods(conn)
	if err != nil {
		return
	}

	var acc *model.ProxyAccount
	var dir RouteDirective

	if hasMethod(methods, AuthUserPass) {
		if _, err := conn.Write([]byte{Version5, AuthUserPass}); err != nil {
			return
		}
		rawUser, password, err := readUserPassAuth(conn)
		if err != nil {
			return
		}
		dir = ParseUsernameRoute(rawUser)
		acc, err = s.authenticateAccount(dir.BaseUser, password, clientIP)
		if err != nil {
			_ = writeUserPassReply(conn, 0x01)
			s.recordAccessLog(0, dir.BaseUser, 0, 0, clientIP, "", 0, "auth_failed", err.Error(), 0, 0, start)
			return
		}
		if err := writeUserPassReply(conn, 0x00); err != nil {
			return
		}
	} else if hasMethod(methods, AuthNone) {
		// Support IP-whitelist passwordless authentication when an enabled account explicitly whitelists clientIP
		acc, err = s.authenticateByIPWhitelist(clientIP)
		if err != nil {
			_, _ = conn.Write([]byte{Version5, AuthNoAccept})
			return
		}
		if _, err := conn.Write([]byte{Version5, AuthNone}); err != nil {
			return
		}
		dir = RouteDirective{BaseUser: acc.Username}
	} else {
		_, _ = conn.Write([]byte{Version5, AuthNoAccept})
		return
	}

	req, repCode, err := readConnectRequest(conn)
	if err != nil {
		_ = writeReply(conn, repCode)
		return
	}

	// Concurrency guard
	curConns := s.incAccountConn(acc.ID, 1)
	defer s.incAccountConn(acc.ID, -1)
	if acc.MaxConcurrency > 0 && int(curConns) > acc.MaxConcurrency {
		_ = writeReply(conn, RepConnectionNotAllow)
		s.recordAccessLog(acc.ID, acc.Username, 0, 0, clientIP, req.Host, int(req.Port), "rejected", "max concurrency exceeded", 0, 0, start)
		return
	}

	dev, err := s.router.SelectDevice(acc, dir)
	if err != nil {
		_ = writeReply(conn, RepHostUnreachable)
		s.recordAccessLog(acc.ID, acc.Username, 0, 0, clientIP, req.Host, int(req.Port), "dial_failed", err.Error(), 0, 0, start)
		return
	}

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(acc.NetworkPolicy)
	remoteStream, err := s.hub.DialDeviceProxy(dialCtx, dev.DeviceUUID, netPolicy, req.Host, req.Port)
	cancel()
	if err != nil {
		_ = writeReply(conn, RepHostUnreachable)
		s.recordAccessLog(acc.ID, acc.Username, dev.ID, 0, clientIP, req.Host, int(req.Port), "dial_failed", err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	if err := writeReply(conn, RepSuccess); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})

	s.activeConns.Add(1)
	tx, rx := relayBidirectional(conn, remoteStream)
	s.activeConns.Add(-1)

	s.totalTx.Add(tx)
	s.totalRx.Add(rx)

	s.updateTrafficCounters(acc.ID, dev.ID, 0, tx, rx)
	s.recordAccessLog(acc.ID, acc.Username, dev.ID, 0, clientIP, req.Host, int(req.Port), "ok", "", tx, rx, start)
}

func (s *Server) authenticateAccount(username, password, clientIP string) (*model.ProxyAccount, error) {
	var acc model.ProxyAccount
	if err := s.db.Where("username = ?", username).First(&acc).Error; err != nil {
		return nil, errors.New("unknown proxy account")
	}
	if !acc.Enabled {
		return nil, errors.New("proxy account disabled")
	}
	if acc.ExpiresAt != nil && time.Now().UTC().After(*acc.ExpiresAt) {
		return nil, errors.New("proxy account expired")
	}
	if acc.Password != password {
		return nil, errors.New("invalid proxy password")
	}
	if !MatchIPWhitelist(clientIP, acc.IPWhitelist, true) {
		return nil, errors.New("client IP not in whitelist")
	}
	return &acc, nil
}

func (s *Server) authenticateByIPWhitelist(clientIP string) (*model.ProxyAccount, error) {
	var accounts []model.ProxyAccount
	s.db.Where("enabled = ? AND ip_whitelist <> ''", true).Find(&accounts)
	now := time.Now().UTC()
	for i := range accounts {
		acc := &accounts[i]
		if acc.ExpiresAt != nil && now.After(*acc.ExpiresAt) {
			continue
		}
		if MatchIPWhitelist(clientIP, acc.IPWhitelist, false) {
			return acc, nil
		}
	}
	return nil, errors.New("no whitelisted account for client IP")
}

// relayBidirectional copies traffic in both directions and returns (client->remote txBytes, remote->client rxBytes).
func relayBidirectional(client, remote net.Conn) (int64, int64) {
	var txBytes, rxBytes int64
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		n, _ := io.Copy(remote, client)
		txBytes = n
		_ = remote.SetReadDeadline(time.Now())
	}()

	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, remote)
		rxBytes = n
		_ = client.SetReadDeadline(time.Now())
	}()

	wg.Wait()
	return txBytes, rxBytes
}

func (s *Server) updateTrafficCounters(accountID, deviceID uint, portID uint, tx, rx int64) {
	if tx == 0 && rx == 0 {
		return
	}
	if accountID > 0 {
		_ = s.db.Model(&model.ProxyAccount{}).Where("id = ?", accountID).Updates(map[string]any{
			"total_tx_bytes": gorm.Expr("total_tx_bytes + ?", tx),
			"total_rx_bytes": gorm.Expr("total_rx_bytes + ?", rx),
		}).Error
	}
	if portID > 0 {
		_ = s.db.Model(&model.DeviceProxyPort{}).Where("id = ?", portID).Updates(map[string]any{
			"total_tx_bytes": gorm.Expr("total_tx_bytes + ?", tx),
			"total_rx_bytes": gorm.Expr("total_rx_bytes + ?", rx),
		}).Error
	}
	if deviceID > 0 {
		today := time.Now().Format("2006-01-02")
		row := model.DeviceTrafficDaily{
			DeviceID:     deviceID,
			Date:         today,
			ProxyTxBytes: tx,
			ProxyRxBytes: rx,
			UpdatedAt:    time.Now().UTC(),
		}
		err := s.db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "device_id"}, {Name: "date"}},
			DoUpdates: clause.Assignments(map[string]any{
				"proxy_tx_bytes": gorm.Expr("proxy_tx_bytes + ?", tx),
				"proxy_rx_bytes": gorm.Expr("proxy_rx_bytes + ?", rx),
				"updated_at":     time.Now().UTC(),
			}),
		}).Create(&row).Error
		if err != nil {
			log.Printf("[socks5] update daily traffic error: %v", err)
		}
	}
}

func (s *Server) recordAccessLog(accountID uint, username string, deviceID uint, port int, clientIP, targetHost string, targetPort int, status, errMsg string, tx, rx int64, start time.Time) {
	_ = s.db.Create(&model.ProxyAccessLog{
		AccountID:  accountID,
		Username:   username,
		DeviceID:   deviceID,
		Port:       port,
		ClientIP:   clientIP,
		TargetHost: targetHost,
		TargetPort: targetPort,
		Status:     status,
		ErrorMsg:   errMsg,
		TxBytes:    tx,
		RxBytes:    rx,
		DurationMs: time.Since(start).Milliseconds(),
		CreatedAt:  time.Now().UTC(),
	}).Error
}
