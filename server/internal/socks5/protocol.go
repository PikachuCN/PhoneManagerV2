package socks5

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"

	"github.com/phonemanager/phonemanager-server/internal/tunnel"
)

const (
	Version5 byte = 0x05

	AuthNone     byte = 0x00
	AuthUserPass byte = 0x02
	AuthNoAccept byte = 0xFF

	CmdConnect byte = 0x01

	AtypIPv4   byte = 0x01
	AtypDomain byte = 0x03
	AtypIPv6   byte = 0x04

	RepSuccess             byte = 0x00
	RepGeneralFailure      byte = 0x01
	RepConnectionNotAllow  byte = 0x02
	RepNetworkUnreachable  byte = 0x03
	RepHostUnreachable     byte = 0x04
	RepConnectionRefused   byte = 0x05
	RepTTLExpired          byte = 0x06
	RepCommandNotSupported byte = 0x07
	RepAddressNotSupported byte = 0x08
)

type connectReq struct {
	Host string
	Port uint16
}

// readMethods reads the RFC 1928 greeting [VER][NMETHODS][METHODS...].
func readMethods(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != Version5 {
		return nil, fmt.Errorf("unsupported socks version: %d", hdr[0])
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(r, methods); err != nil {
		return nil, err
	}
	return methods, nil
}

func hasMethod(methods []byte, target byte) bool {
	for _, m := range methods {
		if m == target {
			return true
		}
	}
	return false
}

// readUserPassAuth reads RFC 1929 [VER=1][ULEN][UNAME][PLEN][PASSWD].
func readUserPassAuth(r io.Reader) (string, string, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return "", "", err
	}
	if hdr[0] != 0x01 {
		return "", "", fmt.Errorf("unsupported userpass auth version: %d", hdr[0])
	}
	uLen := int(hdr[1])
	uBuf := make([]byte, uLen)
	if _, err := io.ReadFull(r, uBuf); err != nil {
		return "", "", err
	}
	var pLenBuf [1]byte
	if _, err := io.ReadFull(r, pLenBuf[:]); err != nil {
		return "", "", err
	}
	pBuf := make([]byte, int(pLenBuf[0]))
	if _, err := io.ReadFull(r, pBuf); err != nil {
		return "", "", err
	}
	return string(uBuf), string(pBuf), nil
}

func writeUserPassReply(w io.Writer, status byte) error {
	_, err := w.Write([]byte{0x01, status})
	return err
}

// readConnectRequest reads RFC 1928 CONNECT request (IPv4, Domain, IPv6).
func readConnectRequest(r io.Reader) (*connectReq, byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, RepGeneralFailure, err
	}
	if hdr[0] != Version5 {
		return nil, RepGeneralFailure, errors.New("invalid socks5 request version")
	}
	if hdr[1] != CmdConnect {
		return nil, RepCommandNotSupported, fmt.Errorf("unsupported socks5 cmd: 0x%02x", hdr[1])
	}

	var host string
	switch hdr[3] {
	case AtypIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return nil, RepGeneralFailure, err
		}
		host = net.IP(ip[:]).String()
	case AtypDomain:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return nil, RepGeneralFailure, err
		}
		domain := make([]byte, int(l[0]))
		if _, err := io.ReadFull(r, domain); err != nil {
			return nil, RepGeneralFailure, err
		}
		host = string(domain)
	case AtypIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return nil, RepGeneralFailure, err
		}
		host = net.IP(ip[:]).String()
	default:
		return nil, RepAddressNotSupported, fmt.Errorf("unsupported atyp: 0x%02x", hdr[3])
	}

	var portBuf [2]byte
	if _, err := io.ReadFull(r, portBuf[:]); err != nil {
		return nil, RepGeneralFailure, err
	}
	port := binary.BigEndian.Uint16(portBuf[:])

	return &connectReq{Host: host, Port: port}, RepSuccess, nil
}

func writeReply(w io.Writer, rep byte) error {
	// VER=5, REP, RSV=0, ATYP=IPv4, BND.ADDR=0.0.0.0, BND.PORT=0
	_, err := w.Write([]byte{Version5, rep, 0x00, AtypIPv4, 0, 0, 0, 0, 0, 0})
	return err
}

// QuotaChecker evaluates whether a device has tripped its daily/monthly traffic quota circuit breaker.
type QuotaChecker interface {
	IsBlocked(deviceID uint) (blocked bool, reason string)
	RecordProxyTraffic(deviceID uint, txBytes, rxBytes int64)
}

// QuotaExceededError indicates that a proxy request was rejected by a device's traffic quota circuit breaker.
type QuotaExceededError struct {
	DeviceID uint
	Reason   string
}

func (e *QuotaExceededError) Error() string {
	if strings.TrimSpace(e.Reason) != "" {
		return "quota_exceeded: " + e.Reason
	}
	return "quota_exceeded: device traffic quota exceeded"
}

// socks5ReplyForTunnelErr maps an Agent StreamReplyError into the most accurate RFC 1928 reply byte.
func socks5ReplyForTunnelErr(err error) byte {
	var sre *tunnel.StreamReplyError
	if errors.As(err, &sre) {
		switch sre.Code {
		case tunnel.ReplyErrNoCell:
			return RepNetworkUnreachable
		case tunnel.ReplyErrDNS:
			return RepHostUnreachable
		case tunnel.ReplyErrConnect:
			return RepConnectionRefused
		case tunnel.ReplyErrQuotaExceeded:
			return RepConnectionNotAllow
		}
	}
	return RepHostUnreachable
}

// MatchIPWhitelist checks whether clientIP matches any comma/newline/semicolon-separated IP or CIDR entry.
// Dual-stack IPv4-mapped IPv6 addresses (e.g. ::ffff:192.168.x.x) are normalized to IPv4 so they
// match standard IPv4 CIDR and IP whitelist entries accurately.
// If whitelist is empty, returns true when emptyMeansAllow is true.
func MatchIPWhitelist(clientIP, whitelist string, emptyMeansAllow bool) bool {
	trimmed := strings.TrimSpace(whitelist)
	if trimmed == "" {
		return emptyMeansAllow
	}

	cleaned := cleanClientAddrString(clientIP)
	if cleaned == "" {
		return false
	}

	var addr netip.Addr
	if parsed, err := netip.ParseAddr(cleaned); err == nil {
		addr = parsed.Unmap()
	}
	ip := net.ParseIP(cleaned)
	if ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
		}
	} else if addr.IsValid() {
		ip = net.IP(addr.AsSlice())
	} else {
		return false
	}

	replacer := strings.NewReplacer("\n", ",", "\r", ",", ";", ",", " ", ",")
	parts := strings.Split(replacer.Replace(trimmed), ",")
	for _, entry := range parts {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" || entry == "0.0.0.0/0" || entry == "::/0" {
			return true
		}
		if strings.Contains(entry, "/") {
			if pfx, err := netip.ParsePrefix(entry); err == nil && addr.IsValid() {
				if pfx.Addr().Is4In6() && pfx.Bits() >= 96 {
					pfx = netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()-96)
				}
				if pfx.Contains(addr) {
					return true
				}
			}
			if _, ipNet, err := net.ParseCIDR(entry); err == nil {
				if ip4 := ipNet.IP.To4(); ip4 != nil && len(ipNet.Mask) == net.IPv6len {
					ipNet.IP = ip4
					ipNet.Mask = ipNet.Mask[12:]
				}
				if ipNet.Contains(ip) {
					return true
				}
			}
		} else {
			cleanEntry := cleanClientAddrString(entry)
			if tAddr, err := netip.ParseAddr(cleanEntry); err == nil && addr.IsValid() {
				if tAddr.Unmap() == addr {
					return true
				}
			}
			if target := net.ParseIP(cleanEntry); target != nil {
				if t4 := target.To4(); t4 != nil {
					target = t4
				}
				if target.Equal(ip) {
					return true
				}
			}
		}
	}
	return false
}

func extractRemoteIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return strings.Trim(addr.String(), "[]")
	}
	return strings.Trim(host, "[]")
}
