package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// Stream type first-byte discriminators over Smux v2 streams.
const (
	StreamProxyTCP        byte = 0x01 // Server -> Agent: [0x01][netPolicy:1B][hostLen:1B][hostUTF8][port:uint16 BE]
	StreamLocalADB        byte = 0x02 // Server -> Agent: [0x02][port:uint16 BE]
	StreamControlRPC      byte = 0x03 // Agent -> Server: persistent JSON control stream ([uint32 BE len][UTF-8 JSON])
	StreamMediaProjection byte = 0x04 // Agent -> Server: MediaProjection H.264 stream ([flags:1B][ptsUs:int64 BE][len:uint32 BE][payload])
)

// MediaProjection 0x04 stream frame flags & safety cap.
const (
	MaxProjectionFrameSize = 4 * 1024 * 1024 // 4 MiB safety cap per frame

	ProjFlagDelta  byte = 0x00 // H.264 Delta P-frame
	ProjFlagConfig byte = 0x01 // H.264 Codec Config (SPS+PPS)
	ProjFlagIDR    byte = 0x02 // H.264 IDR Keyframe
	ProjFlagMeta   byte = 0x03 // UTF-8 JSON metadata {width,height,screenWidth,screenHeight,fps,bitrate}
)

// Network routing policies sent on PROXY_TCP stream open.
const (
	NetPolicyCellularStrict    byte = 0
	NetPolicyCellularPreferred byte = 1
	NetPolicySystemDefault     byte = 2
)

// 1-byte stream open replies sent by the Android Agent.
const (
	ReplyOK               byte = 0x00
	ReplyErrGeneral       byte = 0x01
	ReplyErrNoCell        byte = 0x02
	ReplyErrDNS           byte = 0x03
	ReplyErrConnect       byte = 0x04
	ReplyErrInvalid       byte = 0x05
	ReplyErrQuotaExceeded byte = 0x06
)

const MaxControlFrameSize = 16 * 1024 * 1024 // 16 MiB safety cap

// Control RPC message type constants.
const (
	MsgHeartbeat             = "heartbeat"
	MsgHeartbeatAck          = "heartbeat_ack"
	MsgSyncBundle            = "sync_bundle"
	MsgCommand               = "command"
	MsgCommandAck       = "command_ack"
	MsgLogs             = "logs"
	MsgAccSessionStart  = "acc_session_start"
	MsgAccSessionStop   = "acc_session_stop"
	MsgAccFrame         = "acc_frame"
	MsgAccTree          = "acc_tree"
	MsgAccCmd           = "acc_cmd"
	MsgAccState         = "acc_state"
	MsgAccClipboard     = "acc_clipboard"
	MsgAccInputResult   = "acc_input_result"
	MsgClipboardPush    = "clipboard_push"
	MsgSnapshotResult   = "snapshot_result"
	MsgProjSessionStart = "proj_session_start"
	MsgProjSessionStop  = "proj_session_stop"
	MsgProjRequestIDR        = "proj_request_idr"
	MsgProjState             = "proj_state"
	MsgRecordStatus          = "record_status"
	MsgAdbWirelessDiscovered = "adb_wireless_discovered"
)

// ControlMessage is the JSON envelope transported over the 0x03 CONTROL_RPC stream.
type ControlMessage struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Ts      int64           `json:"ts,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ParseNetPolicy maps a string policy name into the 1-byte wire value.
func ParseNetPolicy(policy string) byte {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "cellular_preferred":
		return NetPolicyCellularPreferred
	case "system_default":
		return NetPolicySystemDefault
	default:
		return NetPolicyCellularStrict
	}
}

// StreamReplyError preserves the raw 1-byte Agent reply code alongside its descriptive error text.
type StreamReplyError struct {
	Code byte
	Msg  string
}

func (e *StreamReplyError) Error() string {
	return e.Msg
}

// ReplyError converts a non-zero Agent reply byte into a descriptive error.
func ReplyError(code byte) error {
	switch code {
	case ReplyOK:
		return nil
	case ReplyErrNoCell:
		return &StreamReplyError{Code: code, Msg: "agent cellular network unavailable (cellular_strict)"}
	case ReplyErrDNS:
		return &StreamReplyError{Code: code, Msg: "agent cellular DNS resolution failed"}
	case ReplyErrConnect:
		return &StreamReplyError{Code: code, Msg: "agent target TCP connect failed"}
	case ReplyErrInvalid:
		return &StreamReplyError{Code: code, Msg: "agent rejected invalid stream header"}
	case ReplyErrQuotaExceeded:
		return &StreamReplyError{Code: code, Msg: "agent traffic quota exceeded (circuit breaker open)"}
	default:
		return &StreamReplyError{Code: code, Msg: fmt.Sprintf("agent stream open failed (code=0x%02x)", code)}
	}
}

// FriendlyReplyError translates a low-level tunnel or Agent reply error into a stable error code
// and a clear Chinese diagnostic message for UI troubleshooting.
func FriendlyReplyError(err error) (code string, zhMsg string) {
	if err == nil {
		return "", ""
	}

	var sre *StreamReplyError
	if errors.As(err, &sre) {
		switch sre.Code {
		case ReplyErrNoCell:
			return "no_cellular", "手机移动数据未就绪或无 4G/5G 蜂窝网络（0x02），请检查 SIM 卡状态、移动数据开关及话费情况"
		case ReplyErrDNS:
			return "cellular_dns_failed", "手机 4G/5G 蜂窝网络 DNS 解析失败（0x03），请检查目标域名拼写或运营商网络状态"
		case ReplyErrConnect:
			return "target_connect_failed", "手机 4G/5G 连接目标站点失败或超时（0x04），目标端口不可达或被远端拒绝"
		case ReplyErrInvalid:
			return "invalid_stream_header", "手机客户端拒绝了无效的代理流请求头（0x05）"
		case ReplyErrQuotaExceeded:
			if strings.Contains(sre.Msg, "已达上限") {
				detail := strings.TrimSpace(strings.TrimPrefix(sre.Msg, "quota_exceeded:"))
				return "quota_exceeded", fmt.Sprintf("手机%s，已自动暂停 4G 代理保护（0x06），可在后台提额或临时解除限流", detail)
			}
			return "quota_exceeded", "手机流量已达日/月限额，已自动暂停 4G 代理保护（0x06），可在后台提额或临时解除限流"
		default:
			return "agent_stream_error", fmt.Sprintf("手机端打开代理流失败（0x%02x）", sre.Code)
		}
	}

	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "quota_exceeded") || strings.Contains(lower, "quota exceeded") || strings.Contains(lower, "流量已达") || strings.Contains(lower, "code=0x06") || strings.Contains(lower, "(0x06)") || strings.Contains(lower, "（0x06）"):
		return "quota_exceeded", "手机流量已达日/月限额，已自动暂停 4G 代理保护（0x06），可在后台提额或临时解除限流"
	case strings.Contains(lower, "cellular network unavailable") || strings.Contains(lower, "no_cellular") || strings.Contains(lower, "0x02"):
		return "no_cellular", "手机移动数据未就绪或无 4G/5G 蜂窝网络（0x02），请检查 SIM 卡状态、移动数据开关及话费情况"
	case strings.Contains(lower, "cellular dns resolution failed") || strings.Contains(lower, "cellular_dns_failed") || strings.Contains(lower, "0x03"):
		return "cellular_dns_failed", "手机 4G/5G 蜂窝网络 DNS 解析失败（0x03），请检查目标域名拼写或运营商网络状态"
	case strings.Contains(lower, "target tcp connect failed") || strings.Contains(lower, "target_connect_failed") || strings.Contains(lower, "0x04"):
		return "target_connect_failed", "手机 4G/5G 连接目标站点失败或超时（0x04），目标端口不可达或被远端拒绝"
	case strings.Contains(lower, "tunnel offline") || strings.Contains(lower, "session closed") || strings.Contains(lower, "open smux proxy stream"):
		return "tunnel_offline", "设备反向隧道未在线或连接已断开，请确认手机客户端处于在线状态"
	}

	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) ||
		strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") {
		return "timeout", "经手机 4G/5G 请求超时，请检查手机蜂窝信号强度或目标站点可达性"
	}

	return "proxy_error", msg
}

// WriteControlFrame writes a [uint32 BE length][UTF-8 JSON] frame to w.
func WriteControlFrame(w io.Writer, msg *ControlMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(raw) > MaxControlFrameSize {
		return fmt.Errorf("control frame too large: %d bytes", len(raw))
	}
	frame := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(raw)))
	copy(frame[4:], raw)
	_, err = w.Write(frame)
	return err
}

// ReadControlFrame reads a [uint32 BE length][UTF-8 JSON] frame from r.
func ReadControlFrame(r io.Reader) (*ControlMessage, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > MaxControlFrameSize {
		return nil, fmt.Errorf("invalid control frame length: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var msg ControlMessage
	if err := json.Unmarshal(buf, &msg); err != nil {
		return nil, fmt.Errorf("decode control message: %w", err)
	}
	return &msg, nil
}
