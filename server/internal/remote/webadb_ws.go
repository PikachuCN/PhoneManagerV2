package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

// WebAdbGateway bridges browser WebSocket binary frames to an Android device's local adbd
// through the Smux v2 LOCAL_ADB (0x02) reverse tunnel stream, with adaptive transparent STLS
// (TLS 1.3 mutual cert auth) decryption for Android 11+ wireless debugging.
type WebAdbGateway struct {
	db          *gorm.DB
	hub         *tunnel.Hub
	keyMgr      *AdbKeyManager
	wirelessMgr *WirelessAdbManager
}

func NewWebAdbGateway(db *gorm.DB, hub *tunnel.Hub) *WebAdbGateway {
	return &WebAdbGateway{db: db, hub: hub}
}

// SetKeyManager configures the persistent ADB RSA-2048 X.509 client certificate used for STLS decryption.
func (g *WebAdbGateway) SetKeyManager(km *AdbKeyManager) {
	g.keyMgr = km
}

// SetWirelessManager attaches the WirelessAdbManager for live TLS port fallback and shared key lookup.
func (g *WebAdbGateway) SetWirelessManager(wm *WirelessAdbManager) {
	g.wirelessMgr = wm
	if wm != nil && g.keyMgr == nil {
		g.keyMgr = wm.KeyManager()
	}
}

// ServeWS upgrades the HTTP connection and bridges binary frames to the phone's 127.0.0.1:<port> adbd.
// If the phone responds with A_STLS (Android 11+ wireless debugging), the gateway transparently
// completes TLS 1.3 mutual certificate authentication using the persisted server ADB certificate
// and bridges decrypted plaintext ADB frames to the browser's @yume-chan/adb client.
func (g *WebAdbGateway) ServeWS(c *gin.Context, dev *model.Device, userID uint, username string) {
	requestedPort := dev.AdbdPort
	if requestedPort <= 0 {
		requestedPort = 5555
	}
	explicitQueryPort := false
	if pStr := c.Query("port"); pStr != "" {
		if parsed, err := strconv.Atoi(pStr); err == nil && parsed > 0 && parsed <= 65535 {
			requestedPort = parsed
			explicitQueryPort = true
		}
	}

	portsToTry := g.resolveDialPorts(dev, requestedPort, explicitQueryPort)
	tried := make(map[int]struct{}, len(portsToTry)+1)
	var (
		adbStream net.Conn
		usedPort  int
		dialErr   error
	)
	for _, p := range portsToTry {
		tried[p] = struct{}{}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		conn, err := g.hub.DialDeviceLocalADB(ctx, dev.DeviceUUID, uint16(p))
		cancel()
		if err == nil {
			adbStream = conn
			usedPort = p
			break
		}
		dialErr = err
	}
	// On-demand live NsdManager probe when Xiaomi/Android 11+ rotated its random wireless TLS port
	// before the next heartbeat arrived.
	if adbStream == nil && g.wirelessMgr != nil {
		if freshPort, discErr := g.wirelessMgr.DiscoverLiveConnectPort(c.Request.Context(), dev, 0); discErr == nil && freshPort > 0 {
			if _, already := tried[freshPort]; !already {
				portsToTry = append(portsToTry, freshPort)
				ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
				conn, err := g.hub.DialDeviceLocalADB(ctx, dev.DeviceUUID, uint16(freshPort))
				cancel()
				if err == nil {
					adbStream = conn
					usedPort = freshPort
				} else {
					dialErr = err
				}
			}
		}
	}
	if adbStream == nil {
		c.JSON(http.StatusBadGateway, gin.H{
			"code":    502,
			"message": fmt.Sprintf("连接远程设备 ADB (端口 %v) 失败: %v", portsToTry, dialErr),
			"data":    nil,
		})
		return
	}

	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		_ = adbStream.Close()
		return
	}
	defer ws.Close()

	start := time.Now()
	clientIP := c.ClientIP()

	// Adaptive STLS detection: intercept only the initial CNXN exchange to transparently upgrade to TLS 1.3
	// when adbd replies with A_STLS, while keeping legacy plaintext 5555 connections zero-overhead.
	adbConn, trailingFromWS, usedTLS, negErr := g.negotiateAdaptiveSTLS(c.Request.Context(), ws, adbStream)
	if negErr != nil {
		_ = adbStream.Close()
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, truncateDetail(negErr.Error(), 110)),
			time.Now().Add(2*time.Second))
		return
	}
	defer adbConn.Close()

	if len(trailingFromWS) > 0 {
		if _, werr := adbConn.Write(trailingFromWS); werr != nil {
			return
		}
	}

	done := make(chan struct{}, 2)

	// Smux LOCAL_ADB (raw or TLS 1.3 decrypted) -> Browser WS binary frames
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := adbConn.Read(buf)
			if n > 0 {
				if werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				if rerr != io.EOF {
					_ = ws.WriteControl(websocket.CloseMessage,
						websocket.FormatCloseMessage(websocket.CloseNormalClosure, "adb stream closed"),
						time.Now().Add(2*time.Second))
				}
				return
			}
		}
	}()

	// Browser WS binary frames -> Smux LOCAL_ADB (raw or TLS 1.3 encrypted)
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			msgType, payload, rerr := ws.ReadMessage()
			if rerr != nil {
				return
			}
			if msgType == websocket.BinaryMessage || msgType == websocket.TextMessage {
				if len(payload) > 0 {
					if _, werr := adbConn.Write(payload); werr != nil {
						return
					}
				}
			}
		}
	}()

	<-done

	if g.db != nil {
		// Record WebADB remote session audit trail
		_ = g.db.Create(&model.SysAuditLog{
			UserID:     userID,
			Username:   username,
			Action:     "webadb_remote_session",
			Resource:   "device",
			ResourceID: fmt.Sprintf("%d", dev.ID),
			Method:     "WS",
			Path:       c.Request.URL.Path,
			StatusCode: http.StatusSwitchingProtocols,
			ClientIP:   clientIP,
			Detail:     fmt.Sprintf("device=%s uuid=%s adbPort=%d tls=%v", dev.Name, dev.DeviceUUID, usedPort, usedTLS),
			DurationMs: time.Since(start).Milliseconds(),
			CreatedAt:  time.Now().UTC(),
		}).Error
	}
}

func (g *WebAdbGateway) resolveDialPorts(dev *model.Device, requestedPort int, explicitQueryPort bool) []int {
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

	add(requestedPort)
	if g.wirelessMgr != nil {
		if tlsPort, _ := g.wirelessMgr.GetLiveEndpoint(dev.ID); tlsPort > 0 {
			add(tlsPort)
		}
	}
	if dev.AdbdPort > 0 {
		add(dev.AdbdPort)
	}
	return out
}

// negotiateAdaptiveSTLS forwards the browser's first ADB packet (typically CNXN) to adbd, inspects
// adbd's first ADB packet, and transparently upgrades to TLS 1.3 if adbd requests A_STLS.
func (g *WebAdbGateway) negotiateAdaptiveSTLS(ctx context.Context, ws *websocket.Conn, adbStream net.Conn) (net.Conn, []byte, bool, error) {
	// Read the browser's initial ADB packet (handling header/payload split across multiple WS frames).
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	firstPktRaw, trailing, err := readFirstAdbPacketFromWS(ws)
	_ = ws.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, nil, false, fmt.Errorf("read initial browser ADB packet: %w", err)
	}

	applyConnDeadline(ctx, adbStream, 12*time.Second)
	if _, err := adbStream.Write(firstPktRaw); err != nil {
		clearConnDeadline(adbStream)
		return nil, nil, false, fmt.Errorf("forward initial ADB packet to device: %w", err)
	}

	respPkt, respRaw, err := readAdbPacket(adbStream)
	if err != nil {
		clearConnDeadline(adbStream)
		return nil, nil, false, fmt.Errorf("read initial ADB reply from device: %w", err)
	}

	if respPkt.Command != AdbCmdSTLS {
		clearConnDeadline(adbStream)
		// Plaintext ADB mode (A_AUTH or A_CNXN): forward phone's initial packet verbatim to browser WS.
		if err := ws.WriteMessage(websocket.BinaryMessage, respRaw); err != nil {
			return nil, nil, false, fmt.Errorf("forward initial plaintext ADB reply: %w", err)
		}
		return adbStream, trailing, false, nil
	}

	// Android 11+ Wireless Debugging STLS upgrade!
	keyMgr := g.keyMgr
	if keyMgr == nil && g.wirelessMgr != nil {
		keyMgr = g.wirelessMgr.KeyManager()
	}
	if keyMgr == nil {
		clearConnDeadline(adbStream)
		return nil, nil, false, errors.New("server ADB TLS key manager not configured")
	}

	stlsVer := respPkt.Arg0
	if stlsVer == 0 {
		stlsVer = AdbSTLSVersion
	}
	if err := writeAdbPacket(adbStream, AdbPacket{
		Command: AdbCmdSTLS,
		Arg0:    stlsVer,
		Arg1:    0,
	}); err != nil {
		clearConnDeadline(adbStream)
		return nil, nil, false, fmt.Errorf("write STLS reply to device: %w", err)
	}

	tlsCfg, err := keyMgr.ClientTLSConfig()
	if err != nil {
		clearConnDeadline(adbStream)
		return nil, nil, false, fmt.Errorf("load server ADB client TLS config: %w", err)
	}

	tlsConn := tls.Client(adbStream, tlsCfg)
	hsCtx, hsCancel := context.WithTimeout(ctx, 12*time.Second)
	hsErr := tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	clearConnDeadline(adbStream)
	if hsErr != nil {
		return nil, nil, false, fmt.Errorf("ADB TLS 1.3 握手被手机拒绝（请先使用「无线调试配对」完成配对授信）: %w", hsErr)
	}

	// From here on, phone adbd immediately emits A_CNXN over tlsConn, which the normal bridge
	// forwards straight to browser WS as plaintext binary frames.
	return tlsConn, trailing, true, nil
}

// readFirstAdbPacketFromWS accumulates bytes from WebSocket binary/text frames until a complete
// 24-byte ADB header + data_length payload has been received, returning the packet bytes plus any
// trailing bytes that arrived in the same WS frame.
func readFirstAdbPacketFromWS(ws *websocket.Conn) ([]byte, []byte, error) {
	var buf bytes.Buffer
	expectedTotal := -1

	for {
		if expectedTotal > 0 && buf.Len() >= expectedTotal {
			all := buf.Bytes()
			pkt := append([]byte(nil), all[:expectedTotal]...)
			var trailing []byte
			if len(all) > expectedTotal {
				trailing = append([]byte(nil), all[expectedTotal:]...)
			}
			return pkt, trailing, nil
		}

		msgType, payload, err := ws.ReadMessage()
		if err != nil {
			return nil, nil, err
		}
		if msgType != websocket.BinaryMessage && msgType != websocket.TextMessage {
			continue
		}
		if len(payload) == 0 {
			continue
		}
		buf.Write(payload)

		if expectedTotal < 0 && buf.Len() >= AdbHeaderSize {
			hdr := buf.Bytes()[:AdbHeaderSize]
			cmd := binary.LittleEndian.Uint32(hdr[0:4])
			dataLen := binary.LittleEndian.Uint32(hdr[12:16])
			magic := binary.LittleEndian.Uint32(hdr[20:24])
			if magic != (cmd ^ 0xffffffff) {
				return nil, nil, fmt.Errorf("invalid browser ADB header magic: cmd=0x%08x magic=0x%08x", cmd, magic)
			}
			if dataLen > AdbMaxAllowedFrame {
				return nil, nil, fmt.Errorf("browser ADB packet too large: %d", dataLen)
			}
			expectedTotal = AdbHeaderSize + int(dataLen)
		}
	}
}
