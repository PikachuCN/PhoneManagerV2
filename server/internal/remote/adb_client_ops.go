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
	"strings"
	"sync/atomic"
	"time"
)

// Standard ADB wire protocol command IDs (little-endian ASCII).
const (
	AdbCmdCNXN uint32 = 0x4e584e43 // "CNXN"
	AdbCmdAUTH uint32 = 0x48545541 // "AUTH"
	AdbCmdSTLS uint32 = 0x534c5453 // "STLS"
	AdbCmdOPEN uint32 = 0x4e45504f // "OPEN"
	AdbCmdOKAY uint32 = 0x59414b4f // "OKAY"
	AdbCmdCLSE uint32 = 0x45534c43 // "CLSE"
	AdbCmdWRTE uint32 = 0x45545257 // "WRTE"

	AdbAuthToken        uint32 = 1
	AdbAuthSignature    uint32 = 2
	AdbAuthRSAPublicKey uint32 = 3

	AdbProtocolVersion uint32 = 0x01000001
	AdbSTLSVersion     uint32 = 0x01000000
	AdbMaxPayload      uint32 = 256 * 1024
	AdbHeaderSize             = 24
	AdbMaxAllowedFrame uint32 = 4 * 1024 * 1024

	agentPackageName              = "com.mcms.phonemanager.agent"
	agentAccessibilityServiceName = "com.mcms.phonemanager.agent/.accessibility.AgentAccessibilityService"
	agentImeServiceName           = "com.mcms.phonemanager.agent/.ime.AgentInputMethodService"
)

// tcpipSwitchWaitDuration controls how long RunAutoSetup pauses after sending tcpip:5555
// so adbd has time to rebind. Tests can override this variable for instant execution.
var tcpipSwitchWaitDuration = 800 * time.Millisecond

// AdbPacket represents a single 24-byte-header ADB transport message.
type AdbPacket struct {
	Command uint32
	Arg0    uint32
	Arg1    uint32
	Payload []byte
}

func adbChecksum(data []byte) uint32 {
	var sum uint32
	for _, b := range data {
		sum += uint32(b)
	}
	return sum
}

func encodeAdbPacket(pkt AdbPacket) []byte {
	buf := make([]byte, AdbHeaderSize+len(pkt.Payload))
	binary.LittleEndian.PutUint32(buf[0:4], pkt.Command)
	binary.LittleEndian.PutUint32(buf[4:8], pkt.Arg0)
	binary.LittleEndian.PutUint32(buf[8:12], pkt.Arg1)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(pkt.Payload)))
	binary.LittleEndian.PutUint32(buf[16:20], adbChecksum(pkt.Payload))
	binary.LittleEndian.PutUint32(buf[20:24], pkt.Command^0xffffffff)
	copy(buf[AdbHeaderSize:], pkt.Payload)
	return buf
}

func writeAdbPacket(w io.Writer, pkt AdbPacket) error {
	raw := encodeAdbPacket(pkt)
	_, err := w.Write(raw)
	return err
}

func readAdbPacket(r io.Reader) (AdbPacket, []byte, error) {
	var hdr [AdbHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return AdbPacket{}, nil, err
	}
	cmd := binary.LittleEndian.Uint32(hdr[0:4])
	arg0 := binary.LittleEndian.Uint32(hdr[4:8])
	arg1 := binary.LittleEndian.Uint32(hdr[8:12])
	dataLen := binary.LittleEndian.Uint32(hdr[12:16])
	magic := binary.LittleEndian.Uint32(hdr[20:24])
	if magic != (cmd ^ 0xffffffff) {
		return AdbPacket{}, nil, fmt.Errorf("invalid adb packet magic: cmd=0x%08x magic=0x%08x", cmd, magic)
	}
	if dataLen > AdbMaxAllowedFrame {
		return AdbPacket{}, nil, fmt.Errorf("adb packet payload too large: %d", dataLen)
	}
	raw := make([]byte, AdbHeaderSize+int(dataLen))
	copy(raw[:AdbHeaderSize], hdr[:])
	var payload []byte
	if dataLen > 0 {
		payload = raw[AdbHeaderSize:]
		if _, err := io.ReadFull(r, payload); err != nil {
			return AdbPacket{}, nil, err
		}
	}
	return AdbPacket{
		Command: cmd,
		Arg0:    arg0,
		Arg1:    arg1,
		Payload: payload,
	}, raw, nil
}

// AdbClient is a lightweight pure-Go ADB transport client used by the server for post-pairing
// permission grants and tcpip:5555 switching. Supports both legacy plaintext CNXN/AUTH and
// Android 11+ STLS (TLS 1.3 mutual certificate auth).
type AdbClient struct {
	conn         net.Conn
	Mode         string // "tcpip" | "tls"
	DeviceBanner string
	nextLocalID  atomic.Uint32
}

// ConnectAdb performs the ADB CNXN handshake over rawConn, automatically negotiating STLS (TLS 1.3)
// or legacy RSA AUTH signing using keyMgr.
func ConnectAdb(ctx context.Context, rawConn net.Conn, keyMgr *AdbKeyManager) (*AdbClient, error) {
	if rawConn == nil {
		return nil, errors.New("nil adb connection")
	}
	if keyMgr == nil {
		return nil, errors.New("nil adb key manager")
	}

	applyConnDeadline(ctx, rawConn, 12*time.Second)
	defer clearConnDeadline(rawConn)

	// Minimal host banner without shell_v2 so shell:<cmd> returns plain UTF-8 stdout/stderr stream.
	if err := writeAdbPacket(rawConn, AdbPacket{
		Command: AdbCmdCNXN,
		Arg0:    AdbProtocolVersion,
		Arg1:    AdbMaxPayload,
		Payload: []byte("host::\x00"),
	}); err != nil {
		return nil, fmt.Errorf("send adb CNXN: %w", err)
	}

	conn := rawConn
	mode := "tcpip"
	sentPubKey := false
	sentSignature := false

	for attempts := 0; attempts < 8; attempts++ {
		pkt, _, err := readAdbPacket(conn)
		if err != nil {
			return nil, fmt.Errorf("read adb handshake reply: %w", err)
		}

		switch pkt.Command {
		case AdbCmdCNXN:
			c := &AdbClient{
				conn:         conn,
				Mode:         mode,
				DeviceBanner: strings.TrimRight(string(pkt.Payload), "\x00"),
			}
			c.nextLocalID.Store(1)
			return c, nil

		case AdbCmdSTLS:
			if mode == "tls" {
				return nil, errors.New("unexpected duplicate STLS packet")
			}
			stlsVer := pkt.Arg0
			if stlsVer == 0 {
				stlsVer = AdbSTLSVersion
			}
			if err := writeAdbPacket(conn, AdbPacket{
				Command: AdbCmdSTLS,
				Arg0:    stlsVer,
				Arg1:    0,
			}); err != nil {
				return nil, fmt.Errorf("reply adb STLS: %w", err)
			}
			cert, err := keyMgr.TLSCertificate()
			if err != nil {
				return nil, fmt.Errorf("load adb client tls cert: %w", err)
			}
			tlsConn := tls.Client(conn, &tls.Config{
				Certificates:       []tls.Certificate{cert},
				MinVersion:         tls.VersionTLS13,
				InsecureSkipVerify: true,
			})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				return nil, fmt.Errorf("adb STLS TLS 1.3 handshake failed (device may not trust server key yet): %w", err)
			}
			conn = tlsConn
			mode = "tls"

		case AdbCmdAUTH:
			if pkt.Arg0 != AdbAuthToken {
				return nil, fmt.Errorf("unexpected adb AUTH arg0=%d", pkt.Arg0)
			}
			if !sentSignature {
				sig, err := keyMgr.SignAdbToken(pkt.Payload)
				if err != nil {
					return nil, fmt.Errorf("sign adb auth token: %w", err)
				}
				if err := writeAdbPacket(conn, AdbPacket{
					Command: AdbCmdAUTH,
					Arg0:    AdbAuthSignature,
					Arg1:    0,
					Payload: sig,
				}); err != nil {
					return nil, fmt.Errorf("send adb AUTH signature: %w", err)
				}
				sentSignature = true
			} else if !sentPubKey {
				pub, err := keyMgr.AndroidPublicKeyBytes()
				if err != nil {
					return nil, fmt.Errorf("get adb pubkey: %w", err)
				}
				if err := writeAdbPacket(conn, AdbPacket{
					Command: AdbCmdAUTH,
					Arg0:    AdbAuthRSAPublicKey,
					Arg1:    0,
					Payload: pub,
				}); err != nil {
					return nil, fmt.Errorf("send adb AUTH pubkey: %w", err)
				}
				sentPubKey = true
			} else {
				return nil, errors.New("adb authentication rejected by device")
			}

		default:
			return nil, fmt.Errorf("unexpected adb handshake command 0x%08x", pkt.Command)
		}
	}

	return nil, errors.New("adb handshake exceeded max rounds")
}

// Close closes the underlying ADB transport connection.
func (c *AdbClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// OpenService opens an ADB service stream (e.g., "shell:pm grant ..." or "tcpip:5555"),
// reads all output until CLSE, and returns the collected text.
func (c *AdbClient) OpenService(ctx context.Context, service string) (string, error) {
	if c == nil || c.conn == nil {
		return "", errors.New("adb client closed")
	}
	applyConnDeadline(ctx, c.conn, 15*time.Second)
	defer clearConnDeadline(c.conn)

	localID := c.nextLocalID.Add(1)
	payload := append([]byte(service), 0x00)
	if err := writeAdbPacket(c.conn, AdbPacket{
		Command: AdbCmdOPEN,
		Arg0:    localID,
		Arg1:    0,
		Payload: payload,
	}); err != nil {
		return "", fmt.Errorf("adb OPEN %q: %w", service, err)
	}

	var remoteID uint32
	var out bytes.Buffer

	for {
		pkt, _, err := readAdbPacket(c.conn)
		if err != nil {
			// When sending tcpip:5555, adbd restarts immediately and may drop the socket after writing reply.
			if out.Len() > 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.HasPrefix(service, "tcpip:")) {
				return strings.TrimSpace(out.String()), nil
			}
			return strings.TrimSpace(out.String()), fmt.Errorf("adb read %q: %w", service, err)
		}

		// Ignore packets belonging to stale/other stream IDs.
		if pkt.Arg1 != localID && pkt.Command != AdbCmdCNXN {
			continue
		}

		switch pkt.Command {
		case AdbCmdOKAY:
			remoteID = pkt.Arg0
		case AdbCmdWRTE:
			if remoteID == 0 {
				remoteID = pkt.Arg0
			}
			if len(pkt.Payload) > 0 {
				out.Write(pkt.Payload)
			}
			if err := writeAdbPacket(c.conn, AdbPacket{
				Command: AdbCmdOKAY,
				Arg0:    localID,
				Arg1:    remoteID,
			}); err != nil {
				return strings.TrimSpace(out.String()), nil
			}
		case AdbCmdCLSE:
			if remoteID == 0 {
				remoteID = pkt.Arg0
			}
			_ = writeAdbPacket(c.conn, AdbPacket{
				Command: AdbCmdCLSE,
				Arg0:    localID,
				Arg1:    remoteID,
			})
			return strings.TrimSpace(out.String()), nil
		}
	}
}

// Shell executes a shell command on the device via "shell:<cmd>".
func (c *AdbClient) Shell(ctx context.Context, cmd string) (string, error) {
	return c.OpenService(ctx, "shell:"+cmd)
}

// SwitchTcpip asks adbd to restart listening on TCP port (typically 5555).
func (c *AdbClient) SwitchTcpip(ctx context.Context, port int) (string, error) {
	if port <= 0 {
		port = 5555
	}
	return c.OpenService(ctx, fmt.Sprintf("tcpip:%d", port))
}

// WirelessAdbPermissionStep describes the outcome of a single post-pairing auto-setup action.
type WirelessAdbPermissionStep struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Warning bool   `json:"warning,omitempty"`
	Detail  string `json:"detail"`
}

// WirelessAdbAutoSetupResult is returned by POST /api/v1/devices/:id/webadb/auto-setup and embedded
// in WirelessAdbPairSession progress once auto-setup completes.
type WirelessAdbAutoSetupResult struct {
	OK                      bool                        `json:"ok"`
	FinalAdbPort            int                         `json:"finalAdbPort"`
	AdbdMode                string                      `json:"adbdMode"`
	SecuritySettingsBlocked bool                        `json:"securitySettingsBlocked"`
	Message                 string                      `json:"message"`
	PermissionSteps         []WirelessAdbPermissionStep `json:"permissionSteps"`
}

// IsHyperOSSecuritySettingsBlocked detects Xiaomi HyperOS / MIUI rejection when
// "开发者选项 -> USB 调试（安全设置）" is not enabled.
func IsHyperOSSecuritySettingsBlocked(output string) bool {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "securityexception") ||
		strings.Contains(lower, "usb debugging (security settings)") ||
		strings.Contains(lower, "operation not allowed") ||
		strings.Contains(lower, "grant runtime permissions") && strings.Contains(lower, "not allowed") {
		return true
	}
	return false
}

// RunAutoSetup executes the post-pairing permission grant & tcpip:5555 switch sequence over an
// authenticated AdbClient. It never aborts remaining steps when HyperOS Security Settings blocks one step.
func RunAutoSetup(ctx context.Context, client *AdbClient, grantPermissions, switchTcpip5555 bool, currentPort int) *WirelessAdbAutoSetupResult {
	res := &WirelessAdbAutoSetupResult{
		OK:              true,
		FinalAdbPort:    currentPort,
		AdbdMode:        client.Mode,
		PermissionSteps: make([]WirelessAdbPermissionStep, 0, 7),
	}
	if res.AdbdMode == "" {
		res.AdbdMode = "tls"
	}

	if grantPermissions {
		// Step (a): Runtime & secure settings permissions via pm grant
		perms := []string{
			"android.permission.READ_PHONE_STATE",
			"android.permission.ACCESS_FINE_LOCATION",
			"android.permission.ACCESS_COARSE_LOCATION",
			"android.permission.ACCESS_BACKGROUND_LOCATION",
			"android.permission.POST_NOTIFICATIONS",
			"android.permission.WRITE_SECURE_SETTINGS",
		}
		var permBlocked []string
		var permErrors []string
		grantedCount := 0
		for _, p := range perms {
			out, err := client.Shell(ctx, fmt.Sprintf("pm grant %s %s 2>&1", agentPackageName, p))
			if err != nil {
				permErrors = append(permErrors, fmt.Sprintf("%s: %v", shortPermName(p), err))
				continue
			}
			if IsHyperOSSecuritySettingsBlocked(out) {
				res.SecuritySettingsBlocked = true
				permBlocked = append(permBlocked, shortPermName(p))
				continue
			}
			if strings.Contains(strings.ToLower(out), "unknown permission") {
				// Ignore OS-version-specific optional permissions (e.g. POST_NOTIFICATIONS on Android < 13)
				continue
			}
			if strings.Contains(strings.ToLower(out), "exception") || strings.Contains(strings.ToLower(out), "error") {
				permErrors = append(permErrors, fmt.Sprintf("%s: %s", shortPermName(p), truncateDetail(out, 120)))
				continue
			}
			grantedCount++
		}
		if len(permBlocked) > 0 {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "授予运行时与安全设置权限",
				OK:      false,
				Warning: true,
				Detail:  fmt.Sprintf("系统安全限制拦截了 %s（检测到未开启 HyperOS「开发者选项 → USB 调试（安全设置）」），请开启该开关后点击一键重新补授", strings.Join(permBlocked, "、")),
			})
		} else if len(permErrors) > 0 {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "授予运行时与安全设置权限",
				OK:      false,
				Warning: true,
				Detail:  fmt.Sprintf("已授予 %d 项，部分异常：%s", grantedCount, strings.Join(permErrors, "; ")),
			})
		} else {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:   "授予运行时与安全设置权限",
				OK:     true,
				Detail: fmt.Sprintf("已自动授予 %d 项核心权限（含位置、通知、WRITE_SECURE_SETTINGS）", grantedCount),
			})
		}

		// Step (b): Doze / battery optimization whitelist
		dozeOut, dozeErr := client.Shell(ctx, fmt.Sprintf("dumpsys deviceidle whitelist +%s 2>&1", agentPackageName))
		res.PermissionSteps = append(res.PermissionSteps, evalShellStep(
			"加入电池省电白名单 (Doze)",
			dozeOut, dozeErr,
			"已加入系统电池优化白名单，防止后台休眠断连",
			&res.SecuritySettingsBlocked,
		))

		// Step (c): AppOps background + MediaProjection免弹窗授权
		appOps := []struct {
			op    string
			label string
		}{
			{"RUN_IN_BACKGROUND", "后台运行"},
			{"RUN_ANY_IN_BACKGROUND", "全时段后台运行"},
			{"PROJECT_MEDIA", "免弹窗高清投屏"},
		}
		var appOpsBlocked []string
		var appOpsErrs []string
		for _, item := range appOps {
			out, err := client.Shell(ctx, fmt.Sprintf("appops set %s %s allow 2>&1", agentPackageName, item.op))
			if err != nil {
				appOpsErrs = append(appOpsErrs, fmt.Sprintf("%s: %v", item.label, err))
			} else if IsHyperOSSecuritySettingsBlocked(out) {
				res.SecuritySettingsBlocked = true
				appOpsBlocked = append(appOpsBlocked, item.label)
			} else if strings.Contains(strings.ToLower(out), "error:") || strings.Contains(strings.ToLower(out), "exception") {
				appOpsErrs = append(appOpsErrs, fmt.Sprintf("%s: %s", item.label, truncateDetail(out, 100)))
			}
		}
		if len(appOpsBlocked) > 0 {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "授权后台保活与免弹窗投屏 (AppOps)",
				OK:      false,
				Warning: true,
				Detail:  fmt.Sprintf("系统安全限制拦截了 %s，请开启 HyperOS「开发者选项 → USB 调试（安全设置）」后重试", strings.Join(appOpsBlocked, "、")),
			})
		} else if len(appOpsErrs) > 0 {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "授权后台保活与免弹窗投屏 (AppOps)",
				OK:      false,
				Warning: true,
				Detail:  strings.Join(appOpsErrs, "; "),
			})
		} else {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:   "授权后台保活与免弹窗投屏 (AppOps)",
				OK:     true,
				Detail: "已放行 RUN_IN_BACKGROUND / RUN_ANY_IN_BACKGROUND / PROJECT_MEDIA",
			})
		}

		// Step (d): Enable remote input method (IME)
		imeOut, imeErr := client.Shell(ctx, fmt.Sprintf("ime enable %s 2>&1", agentImeServiceName))
		res.PermissionSteps = append(res.PermissionSteps, evalShellStep(
			"启用远控安全输入法 (IME)",
			imeOut, imeErr,
			"已启用 AgentInputMethodService 远控输入法",
			&res.SecuritySettingsBlocked,
		))

		// Step (e): Append AgentAccessibilityService to enabled_accessibility_services & enable
		curAcc, curErr := client.Shell(ctx, "settings get secure enabled_accessibility_services 2>&1")
		if curErr != nil {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "开启无障碍远控服务",
				OK:      false,
				Warning: true,
				Detail:  fmt.Sprintf("读取当前无障碍列表失败: %v", curErr),
			})
		} else if IsHyperOSSecuritySettingsBlocked(curAcc) {
			res.SecuritySettingsBlocked = true
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "开启无障碍远控服务",
				OK:      false,
				Warning: true,
				Detail:  "读取/写入无障碍服务被系统安全限制拦截，请开启 HyperOS「开发者选项 → USB 调试（安全设置）」后重试",
			})
		} else {
			merged := mergeAccessibilityServices(curAcc, agentAccessibilityServiceName)
			putCmd := fmt.Sprintf("settings put secure enabled_accessibility_services '%s' 2>&1 && settings put secure accessibility_enabled 1 2>&1", merged)
			putOut, putErr := client.Shell(ctx, putCmd)
			res.PermissionSteps = append(res.PermissionSteps, evalShellStep(
				"开启无障碍远控服务",
				putOut, putErr,
				"已将 AgentAccessibilityService 追加至系统无障碍服务并激活",
				&res.SecuritySettingsBlocked,
			))
		}
	}

	if switchTcpip5555 {
		tcpOut, tcpErr := client.SwitchTcpip(ctx, 5555)
		if tcpErr != nil {
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:    "切换持久端口 tcpip:5555",
				OK:      false,
				Warning: true,
				Detail:  fmt.Sprintf("切换 tcpip:5555 失败: %v（仍可继续使用无线调试 TLS 端口 %d）", tcpErr, currentPort),
			})
		} else {
			if tcpipSwitchWaitDuration > 0 {
				select {
				case <-time.After(tcpipSwitchWaitDuration):
				case <-ctx.Done():
				}
			}
			res.FinalAdbPort = 5555
			res.AdbdMode = "tcpip"
			detail := "已成功切换至持久 5555 端口（断 Wi-Fi 走 4G/5G 亦可远程投屏）"
			if tcpOut != "" {
				detail = fmt.Sprintf("%s（设备回应：%s）", detail, truncateDetail(tcpOut, 80))
			}
			res.PermissionSteps = append(res.PermissionSteps, WirelessAdbPermissionStep{
				Name:   "切换持久端口 tcpip:5555",
				OK:     true,
				Detail: detail,
			})
		}
	}

	if res.SecuritySettingsBlocked {
		res.Message = "配对/连接已就绪，但检测到 HyperOS 未开启「开发者选项 → USB 调试（安全设置）」，部分自动赋权被拦截；开启该开关后点击「一键重新补授」即可补齐"
	} else if switchTcpip5555 && res.FinalAdbPort == 5555 {
		res.Message = "已完成自动补权并切换至持久 tcpip:5555 端口，可直接连接远程 WebADB"
	} else {
		res.Message = "无线调试自动配置已完成"
	}
	return res
}

func evalShellStep(name, out string, err error, okDetail string, secBlocked *bool) WirelessAdbPermissionStep {
	if err != nil {
		return WirelessAdbPermissionStep{
			Name:    name,
			OK:      false,
			Warning: true,
			Detail:  fmt.Sprintf("执行失败: %v", err),
		}
	}
	if IsHyperOSSecuritySettingsBlocked(out) {
		*secBlocked = true
		return WirelessAdbPermissionStep{
			Name:    name,
			OK:      false,
			Warning: true,
			Detail:  fmt.Sprintf("被 HyperOS「USB 调试（安全设置）」拦截（%s），请开启该开关后重试", truncateDetail(out, 120)),
		}
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "exception") || strings.Contains(lower, "error:") || strings.Contains(lower, "failed") {
		return WirelessAdbPermissionStep{
			Name:    name,
			OK:      false,
			Warning: true,
			Detail:  truncateDetail(out, 140),
		}
	}
	return WirelessAdbPermissionStep{
		Name:   name,
		OK:     true,
		Detail: okDetail,
	}
}

func mergeAccessibilityServices(currentRaw, target string) string {
	seen := make(map[string]struct{})
	var list []string
	for _, token := range strings.Split(strings.TrimSpace(currentRaw), ":") {
		t := strings.TrimSpace(token)
		if t == "" || strings.EqualFold(t, "null") {
			continue
		}
		if !isSafeServiceToken(t) {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		list = append(list, t)
	}
	if _, ok := seen[target]; !ok {
		list = append(list, target)
	}
	return strings.Join(list, ":")
}

func isSafeServiceToken(s string) bool {
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '/' || r == '$' || r == '-') {
			return false
		}
	}
	return len(s) > 0
}

func shortPermName(full string) string {
	return strings.TrimPrefix(full, "android.permission.")
}

func truncateDetail(s string, maxLen int) string {
	s = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func applyConnDeadline(ctx context.Context, conn net.Conn, fallback time.Duration) {
	dl := time.Now().Add(fallback)
	if ctxDl, ok := ctx.Deadline(); ok && ctxDl.Before(dl) {
		dl = ctxDl
	}
	_ = conn.SetDeadline(dl)
}

func clearConnDeadline(conn net.Conn) {
	_ = conn.SetDeadline(time.Time{})
}
