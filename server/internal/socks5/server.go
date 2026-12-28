package socks5

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strconv"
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
	quota  QuotaChecker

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

// SetQuotaChecker attaches a TrafficQuotaGuard to both the unified server and its smart router.
func (s *Server) SetQuotaChecker(q QuotaChecker) {
	s.quota = q
	if s.router != nil {
		s.router.SetQuotaChecker(q)
	}
}

// SetDefaultStickyTTL hot-updates the default sticky session TTL on the unified smart router.
func (s *Server) SetDefaultStickyTTL(d time.Duration) {
	if s.router != nil {
		s.router.SetDefaultStickyTTL(d)
	}
}

// DefaultStickyTTL returns the current default sticky session TTL on the unified smart router.
func (s *Server) DefaultStickyTTL() time.Duration {
	if s.router != nil {
		return s.router.DefaultStickyTTL()
	}
	return time.Duration(s.cfg.StickyTTLSeconds) * time.Second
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

func (s *Server) boundPort() int {
	addr := s.Addr()
	if addr == "" {
		return 0
	}
	if _, pStr, err := net.SplitHostPort(addr); err == nil {
		if p, pErr := strconv.Atoi(pStr); pErr == nil {
			return p
		}
	}
	return 0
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

func (s *Server) handleUnifiedConn(rawConn net.Conn) {
	defer rawConn.Close()
	start := time.Now()
	clientIP := extractRemoteIP(rawConn.RemoteAddr())
	pc := newPeekConn(rawConn)

	_ = pc.SetDeadline(time.Now().Add(15 * time.Second))
	firstByte, err := pc.PeekFirstByte()
	if err != nil {
		return
	}
	if isASCIIAlpha(firstByte) {
		s.handleUnifiedHTTPConn(pc, clientIP, start)
		return
	}
	if firstByte != Version5 {
		return
	}

	boundPort := s.boundPort()
	methods, err := readMethods(pc)
	if err != nil {
		return
	}

	var acc *model.ProxyAccount
	var dir RouteDirective

	if hasMethod(methods, AuthUserPass) {
		if _, err := pc.Write([]byte{Version5, AuthUserPass}); err != nil {
			return
		}
		rawUser, password, err := readUserPassAuth(pc)
		if err != nil {
			return
		}
		dir = ParseUsernameRoute(rawUser)
		acc, err = s.authenticateAccount(dir.BaseUser, password, clientIP)
		if err != nil {
			_ = writeUserPassReply(pc, 0x01)
			s.recordAccessLogWithProto(0, dir.BaseUser, 0, boundPort, "socks5", clientIP, "", 0, "auth_failed", err.Error(), 0, 0, start)
			return
		}
		if err := writeUserPassReply(pc, 0x00); err != nil {
			return
		}
	} else if hasMethod(methods, AuthNone) {
		// Support IP-whitelist passwordless authentication when an enabled account explicitly whitelists clientIP
		acc, err = s.authenticateByIPWhitelist(clientIP)
		if err != nil {
			_, _ = pc.Write([]byte{Version5, AuthNoAccept})
			s.recordAccessLogWithProto(0, "", 0, boundPort, "socks5", clientIP, "", 0, "auth_failed", err.Error(), 0, 0, start)
			return
		}
		if _, err := pc.Write([]byte{Version5, AuthNone}); err != nil {
			return
		}
		dir = RouteDirective{BaseUser: acc.Username}
	} else {
		_, _ = pc.Write([]byte{Version5, AuthNoAccept})
		s.recordAccessLogWithProto(0, "", 0, boundPort, "socks5", clientIP, "", 0, "auth_failed", "no acceptable auth method", 0, 0, start)
		return
	}

	req, repCode, err := readConnectRequest(pc)
	if err != nil {
		_ = writeReply(pc, repCode)
		return
	}

	// Concurrency guard
	curConns := s.incAccountConn(acc.ID, 1)
	defer s.incAccountConn(acc.ID, -1)
	if acc.MaxConcurrency > 0 && int(curConns) > acc.MaxConcurrency {
		_ = writeReply(pc, RepConnectionNotAllow)
		s.recordAccessLogWithProto(acc.ID, acc.Username, 0, boundPort, "socks5", clientIP, req.Host, int(req.Port), "rejected", "max concurrency exceeded", 0, 0, start)
		return
	}

	dev, err := s.router.SelectDevice(acc, dir)
	if err != nil {
		var qErr *QuotaExceededError
		if errors.As(err, &qErr) {
			_ = writeReply(pc, RepConnectionNotAllow)
			s.recordAccessLogWithProto(acc.ID, acc.Username, qErr.DeviceID, boundPort, "socks5", clientIP, req.Host, int(req.Port), "quota_exceeded", err.Error(), 0, 0, start)
			return
		}
		_ = writeReply(pc, RepHostUnreachable)
		s.recordAccessLogWithProto(acc.ID, acc.Username, 0, boundPort, "socks5", clientIP, req.Host, int(req.Port), "dial_failed", err.Error(), 0, 0, start)
		return
	}

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(acc.NetworkPolicy)
	remoteStream, err := s.hub.DialDeviceIDProxy(dialCtx, dev.ID, dev.DeviceUUID, netPolicy, req.Host, req.Port)
	cancel()
	if err != nil {
		_ = writeReply(pc, socks5ReplyForTunnelErr(err))
		logStatus := "dial_failed"
		if errCode, _ := tunnel.FriendlyReplyError(err); errCode == "quota_exceeded" {
			logStatus = "quota_exceeded"
		}
		s.recordAccessLogWithProto(acc.ID, acc.Username, dev.ID, boundPort, "socks5", clientIP, req.Host, int(req.Port), logStatus, err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	if err := writeReply(pc, RepSuccess); err != nil {
		return
	}
	_ = pc.SetDeadline(time.Time{})

	s.activeConns.Add(1)
	tx, rx := relayBidirectional(pc, remoteStream)
	s.activeConns.Add(-1)

	s.totalTx.Add(tx)
	s.totalRx.Add(rx)

	s.updateTrafficCounters(acc.ID, dev.ID, 0, tx, rx)
	s.recordAccessLogWithProto(acc.ID, acc.Username, dev.ID, boundPort, "socks5", clientIP, req.Host, int(req.Port), "ok", "", tx, rx, start)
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
		} else if s.quota != nil {
			s.quota.RecordProxyTraffic(deviceID, tx, rx)
		}
	}
}

func (s *Server) recordAccessLog(accountID uint, username string, deviceID uint, port int, clientIP, targetHost string, targetPort int, status, errMsg string, tx, rx int64, start time.Time) {
	s.recordAccessLogWithProto(accountID, username, deviceID, port, "socks5", clientIP, targetHost, targetPort, status, errMsg, tx, rx, start)
}

func (s *Server) recordAccessLogWithProto(accountID uint, username string, deviceID uint, port int, protocol, clientIP, targetHost string, targetPort int, status, errMsg string, tx, rx int64, start time.Time) {
	if protocol == "" {
		protocol = "socks5"
	}
	if len(errMsg) > 250 {
		errMsg = errMsg[:250]
	}
	_ = s.db.Create(&model.ProxyAccessLog{
		AccountID:  accountID,
		Username:   username,
		DeviceID:   deviceID,
		Port:       port,
		Protocol:   protocol,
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
