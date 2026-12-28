package socks5

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
)

// peekConn wraps a net.Conn with a buffered reader so the first byte can be inspected
// without consuming it, enabling zero-overhead SOCKS5 + HTTP/HTTPS Mixed-Port dispatch.
type peekConn struct {
	net.Conn
	br *bufio.Reader
}

func newPeekConn(c net.Conn) *peekConn {
	if pc, ok := c.(*peekConn); ok {
		return pc
	}
	return &peekConn{
		Conn: c,
		br:   bufio.NewReaderSize(c, 8192),
	}
}

func (p *peekConn) Read(b []byte) (int, error) {
	return p.br.Read(b)
}

func (p *peekConn) PeekFirstByte() (byte, error) {
	b, err := p.br.Peek(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parseProxyBasicAuth decodes RFC 7235 "Proxy-Authorization: Basic <base64>" credentials.
func parseProxyBasicAuth(h http.Header) (username, password string, present bool, validFormat bool) {
	raw := strings.TrimSpace(h.Get("Proxy-Authorization"))
	if raw == "" {
		return "", "", false, false
	}
	if len(raw) < 6 || !strings.EqualFold(raw[:6], "basic ") {
		return "", "", true, false
	}
	encoded := strings.TrimSpace(raw[6:])
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			return "", "", true, false
		}
	}
	u, p, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return "", "", true, false
	}
	return u, p, true, true
}

// parseProxyTargetHostPort extracts host and port from an HTTP CONNECT or proxy URL host without DNS lookup.
func parseProxyTargetHostPort(rawHost string, defaultPort uint16) (string, uint16, error) {
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		return "", 0, fmt.Errorf("missing target host")
	}

	if h, pStr, err := net.SplitHostPort(rawHost); err == nil {
		h = strings.TrimSpace(strings.Trim(h, "[]"))
		if h == "" || len(h) > 255 {
			return "", 0, fmt.Errorf("invalid target host %q", h)
		}
		pNum, pErr := strconv.Atoi(pStr)
		if pErr != nil || pNum <= 0 || pNum > 65535 {
			return "", 0, fmt.Errorf("invalid target port %q", pStr)
		}
		return h, uint16(pNum), nil
	}

	host := strings.TrimSpace(strings.Trim(rawHost, "[]"))
	if host == "" || len(host) > 255 || defaultPort == 0 {
		return "", 0, fmt.Errorf("invalid target host %q", rawHost)
	}
	return host, defaultPort, nil
}

// stripProxyAndHopHeaders removes Proxy-Authorization and hop-by-hop headers before forwarding plain HTTP requests.
func stripProxyAndHopHeaders(h http.Header) {
	if connHdr := h.Get("Connection"); connHdr != "" {
		for _, token := range strings.Split(connHdr, ",") {
			if f := strings.TrimSpace(token); f != "" {
				h.Del(f)
			}
		}
	}
	h.Del("Proxy-Authorization")
	h.Del("Proxy-Authenticate")
	h.Del("Proxy-Connection")
	h.Del("Connection")
	h.Del("Keep-Alive")
	h.Del("TE")
	h.Del("Trailer")
	h.Del("Upgrade")
}

func writeHTTP407(w io.Writer) {
	_, _ = io.WriteString(w,
		"HTTP/1.1 407 Proxy Authentication Required\r\n"+
			"Proxy-Authenticate: Basic realm=\"PhoneManager 4G Proxy\"\r\n"+
			"X-PM-Proxy-Error: auth_failed\r\n"+
			"Connection: close\r\n"+
			"Content-Length: 0\r\n\r\n")
}

func writeHTTPProxyError(w io.Writer, statusCode int, statusText, errCode, msg string) {
	body := msg
	if body == "" {
		body = statusText
	}
	if errCode == "" {
		errCode = "proxy_error"
	}
	_, _ = fmt.Fprintf(w,
		"HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nX-PM-Proxy-Error: %s\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s",
		statusCode, statusText, errCode, len(body), body)
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	cw.n += int64(n)
	return n, err
}

func relayPlainHTTPRequest(client *peekConn, remote net.Conn, req *http.Request) (txBytes, rxBytes int64) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	stripProxyAndHopHeaders(req.Header)
	req.Close = true
	req.Header.Set("Connection", "close")
	req.RequestURI = ""
	if req.URL != nil && req.URL.Path == "" {
		req.URL.Path = "/"
	}

	cw := &countingWriter{w: remote}
	if err := req.Write(cw); err != nil {
		return cw.n, 0
	}
	_ = client.SetDeadline(time.Time{})
	rx, _ := io.Copy(client, remote)
	return cw.n, rx
}

// handleDedicatedHTTPConn processes HTTP CONNECT and plain HTTP proxy requests on a per-device dedicated port.
func (m *PortManager) handleDedicatedHTTPConn(pl *portListener, pc *peekConn, clientIP string, start time.Time) {
	req, err := http.ReadRequest(pc.br)
	if err != nil {
		return
	}
	if req.Body != nil {
		defer req.Body.Close()
	}

	isConnect := strings.EqualFold(req.Method, http.MethodConnect)
	proto := "http"
	defaultPort := uint16(80)
	rawTarget := req.URL.Host
	if isConnect {
		proto = "https_connect"
		defaultPort = 443
		if rawTarget == "" {
			rawTarget = req.Host
		}
	} else {
		if strings.EqualFold(req.URL.Scheme, "https") {
			defaultPort = 443
		}
		if rawTarget == "" {
			rawTarget = req.Host
		}
	}

	targetHost, targetPort, hostErr := parseProxyTargetHostPort(rawTarget, defaultPort)
	portCfg := pl.getConfig()
	resolved := m.ResolvePortAuth(portCfg)

	// 1. Evaluate IP access & smart authentication policy
	allowNoAuth, ipAllowed, _ := resolved.EvaluateClient(clientIP)
	if !ipAllowed {
		writeHTTPProxyError(pc, http.StatusForbidden, "Forbidden", "ip_not_whitelisted", "client IP not in port whitelist")
		m.unified.recordAccessLogWithProto(0, "", portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), "auth_failed", "IP not in port whitelist", 0, 0, start)
		return
	}

	u, p, hasCreds, okFmt := parseProxyBasicAuth(req.Header)
	loggedUser := u
	if resolved.EffectiveAuthMode != AuthModeNoAuth {
		if hasCreds {
			if !okFmt || u != resolved.EffectiveUsername || p != resolved.EffectivePassword {
				writeHTTP407(pc)
				m.unified.recordAccessLogWithProto(0, u, portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), "auth_failed", "invalid dedicated port credentials", 0, 0, start)
				return
			}
		} else if !allowNoAuth {
			writeHTTP407(pc)
			m.unified.recordAccessLogWithProto(0, "", portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), "auth_failed", "proxy authentication required", 0, 0, start)
			return
		}
	}

	if hostErr != nil {
		writeHTTPProxyError(pc, http.StatusBadRequest, "Bad Request", "invalid_target", hostErr.Error())
		return
	}

	// 1.5 Check daily/monthly traffic quota circuit breaker before dialing phone
	if m.quota != nil {
		if blocked, reason := m.quota.IsBlocked(portCfg.DeviceID); blocked {
			qErr := &tunnel.StreamReplyError{Code: tunnel.ReplyErrQuotaExceeded, Msg: "quota_exceeded: " + reason}
			pl.setLastDialError(qErr)
			_, zhMsg := tunnel.FriendlyReplyError(qErr)
			writeHTTPProxyError(pc, http.StatusTooManyRequests, "Too Many Requests", "quota_exceeded", zhMsg)
			m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), "quota_exceeded", reason, 0, 0, start)
			return
		}
	}

	// 2. Dial target through the phone's 4G/5G Smux v2 tunnel (raw domain preserved for cellular DNS!)
	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(portCfg.NetworkPolicy)
	remoteStream, err := m.hub.DialDeviceIDProxy(dialCtx, portCfg.DeviceID, pl.getDeviceUUID(), netPolicy, targetHost, targetPort)
	cancel()
	if err != nil {
		pl.setLastDialError(err)
		errCode, zhMsg := tunnel.FriendlyReplyError(err)
		httpStatus, httpStatusText, logStatus := http.StatusBadGateway, "Bad Gateway", "dial_failed"
		if errCode == "quota_exceeded" {
			httpStatus, httpStatusText, logStatus = http.StatusTooManyRequests, "Too Many Requests", "quota_exceeded"
		}
		writeHTTPProxyError(pc, httpStatus, httpStatusText, errCode, zhMsg)
		m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), logStatus, err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	// 3. Relay CONNECT tunnel or plain HTTP request
	pl.activeConns.Add(1)
	var tx, rx int64
	if isConnect {
		if _, err := io.WriteString(pc, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			pl.activeConns.Add(-1)
			return
		}
		_ = pc.SetDeadline(time.Time{})
		tx, rx = relayBidirectional(pc, remoteStream)
	} else {
		tx, rx = relayPlainHTTPRequest(pc, remoteStream, req)
	}
	pl.activeConns.Add(-1)

	m.unified.totalTx.Add(tx)
	m.unified.totalRx.Add(rx)
	m.unified.updateTrafficCounters(0, portCfg.DeviceID, portCfg.ID, tx, rx)
	m.unified.recordAccessLogWithProto(0, loggedUser, portCfg.DeviceID, portCfg.Port, proto, clientIP, targetHost, int(targetPort), "ok", "", tx, rx, start)
}

// handleUnifiedHTTPConn processes HTTP CONNECT and plain HTTP proxy requests on the :1080 unified smart-routing port.
func (s *Server) handleUnifiedHTTPConn(pc *peekConn, clientIP string, start time.Time) {
	req, err := http.ReadRequest(pc.br)
	if err != nil {
		return
	}
	if req.Body != nil {
		defer req.Body.Close()
	}

	isConnect := strings.EqualFold(req.Method, http.MethodConnect)
	proto := "http"
	defaultPort := uint16(80)
	rawTarget := req.URL.Host
	if isConnect {
		proto = "https_connect"
		defaultPort = 443
		if rawTarget == "" {
			rawTarget = req.Host
		}
	} else {
		if strings.EqualFold(req.URL.Scheme, "https") {
			defaultPort = 443
		}
		if rawTarget == "" {
			rawTarget = req.Host
		}
	}

	targetHost, targetPort, hostErr := parseProxyTargetHostPort(rawTarget, defaultPort)
	boundPort := s.boundPort()

	var acc *model.ProxyAccount
	var dir RouteDirective
	u, p, hasCreds, okFmt := parseProxyBasicAuth(req.Header)
	if hasCreds {
		if !okFmt {
			writeHTTP407(pc)
			s.recordAccessLogWithProto(0, "", 0, boundPort, proto, clientIP, targetHost, int(targetPort), "auth_failed", "malformed Proxy-Authorization header", 0, 0, start)
			return
		}
		dir = ParseUsernameRoute(u)
		acc, err = s.authenticateAccount(dir.BaseUser, p, clientIP)
		if err != nil {
			writeHTTP407(pc)
			s.recordAccessLogWithProto(0, dir.BaseUser, 0, boundPort, proto, clientIP, targetHost, int(targetPort), "auth_failed", err.Error(), 0, 0, start)
			return
		}
	} else {
		acc, err = s.authenticateByIPWhitelist(clientIP)
		if err != nil {
			writeHTTP407(pc)
			s.recordAccessLogWithProto(0, "", 0, boundPort, proto, clientIP, targetHost, int(targetPort), "auth_failed", "proxy authentication required", 0, 0, start)
			return
		}
		dir = RouteDirective{BaseUser: acc.Username}
	}

	if hostErr != nil {
		writeHTTPProxyError(pc, http.StatusBadRequest, "Bad Request", "invalid_target", hostErr.Error())
		return
	}

	curConns := s.incAccountConn(acc.ID, 1)
	defer s.incAccountConn(acc.ID, -1)
	if acc.MaxConcurrency > 0 && int(curConns) > acc.MaxConcurrency {
		writeHTTPProxyError(pc, http.StatusTooManyRequests, "Too Many Requests", "max_concurrency", "max concurrency exceeded")
		s.recordAccessLogWithProto(acc.ID, acc.Username, 0, boundPort, proto, clientIP, targetHost, int(targetPort), "rejected", "max concurrency exceeded", 0, 0, start)
		return
	}

	dev, err := s.router.SelectDevice(acc, dir)
	if err != nil {
		var qErr *QuotaExceededError
		if errors.As(err, &qErr) {
			writeHTTPProxyError(pc, http.StatusTooManyRequests, "Too Many Requests", "quota_exceeded", err.Error())
			s.recordAccessLogWithProto(acc.ID, acc.Username, qErr.DeviceID, boundPort, proto, clientIP, targetHost, int(targetPort), "quota_exceeded", err.Error(), 0, 0, start)
			return
		}
		writeHTTPProxyError(pc, http.StatusBadGateway, "Bad Gateway", "route_failed", err.Error())
		s.recordAccessLogWithProto(acc.ID, acc.Username, 0, boundPort, proto, clientIP, targetHost, int(targetPort), "dial_failed", err.Error(), 0, 0, start)
		return
	}

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	netPolicy := tunnel.ParseNetPolicy(acc.NetworkPolicy)
	remoteStream, err := s.hub.DialDeviceIDProxy(dialCtx, dev.ID, dev.DeviceUUID, netPolicy, targetHost, targetPort)
	cancel()
	if err != nil {
		errCode, zhMsg := tunnel.FriendlyReplyError(err)
		httpStatus, httpStatusText, logStatus := http.StatusBadGateway, "Bad Gateway", "dial_failed"
		if errCode == "quota_exceeded" {
			httpStatus, httpStatusText, logStatus = http.StatusTooManyRequests, "Too Many Requests", "quota_exceeded"
		}
		writeHTTPProxyError(pc, httpStatus, httpStatusText, errCode, zhMsg)
		s.recordAccessLogWithProto(acc.ID, acc.Username, dev.ID, boundPort, proto, clientIP, targetHost, int(targetPort), logStatus, err.Error(), 0, 0, start)
		return
	}
	defer remoteStream.Close()

	s.activeConns.Add(1)
	var tx, rx int64
	if isConnect {
		if _, err := io.WriteString(pc, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			s.activeConns.Add(-1)
			return
		}
		_ = pc.SetDeadline(time.Time{})
		tx, rx = relayBidirectional(pc, remoteStream)
	} else {
		tx, rx = relayPlainHTTPRequest(pc, remoteStream, req)
	}
	s.activeConns.Add(-1)

	s.totalTx.Add(tx)
	s.totalRx.Add(rx)
	s.updateTrafficCounters(acc.ID, dev.ID, 0, tx, rx)
	s.recordAccessLogWithProto(acc.ID, acc.Username, dev.ID, boundPort, proto, clientIP, targetHost, int(targetPort), "ok", "", tx, rx, start)
}
