package remote

import (
	"context"
	"fmt"
	"io"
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
// through the Smux v2 LOCAL_ADB (0x02) reverse tunnel stream.
type WebAdbGateway struct {
	db  *gorm.DB
	hub *tunnel.Hub
}

func NewWebAdbGateway(db *gorm.DB, hub *tunnel.Hub) *WebAdbGateway {
	return &WebAdbGateway{db: db, hub: hub}
}

// ServeWS upgrades the HTTP connection and bridges binary frames to the phone's 127.0.0.1:<port> adbd.
func (g *WebAdbGateway) ServeWS(c *gin.Context, dev *model.Device, userID uint, username string) {
	port := dev.AdbdPort
	if port <= 0 {
		port = 5555
	}
	if pStr := c.Query("port"); pStr != "" {
		if parsed, err := strconv.Atoi(pStr); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	adbStream, err := g.hub.DialDeviceLocalADB(ctx, dev.DeviceUUID, uint16(port))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{
			"code":    502,
			"message": fmt.Sprintf("连接远程设备 ADB (127.0.0.1:%d) 失败: %v", port, err),
			"data":    nil,
		})
		return
	}
	defer adbStream.Close()

	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	start := time.Now()
	clientIP := c.ClientIP()

	done := make(chan struct{}, 2)

	// Smux LOCAL_ADB -> Browser WS binary frames
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := adbStream.Read(buf)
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

	// Browser WS binary frames -> Smux LOCAL_ADB
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			msgType, payload, rerr := ws.ReadMessage()
			if rerr != nil {
				return
			}
			if msgType == websocket.BinaryMessage || msgType == websocket.TextMessage {
				if len(payload) > 0 {
					if _, werr := adbStream.Write(payload); werr != nil {
						return
					}
				}
			}
		}
	}()

	<-done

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
		Detail:     fmt.Sprintf("device=%s uuid=%s adbPort=%d", dev.Name, dev.DeviceUUID, port),
		DurationMs: time.Since(start).Milliseconds(),
		CreatedAt:  time.Now().UTC(),
	}).Error
}
