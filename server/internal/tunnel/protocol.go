package tunnel

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Stream type first-byte discriminators over Smux v2 streams.
const (
	StreamProxyTCP   byte = 0x01 // Server -> Agent: [0x01][netPolicy:1B][hostLen:1B][hostUTF8][port:uint16 BE]
	StreamLocalADB   byte = 0x02 // Server -> Agent: [0x02][port:uint16 BE]
	StreamControlRPC byte = 0x03 // Agent -> Server: persistent JSON control stream ([uint32 BE len][UTF-8 JSON])
)

// Network routing policies sent on PROXY_TCP stream open.
const (
	NetPolicyCellularStrict    byte = 0
	NetPolicyCellularPreferred byte = 1
	NetPolicySystemDefault     byte = 2
)

// 1-byte stream open replies sent by the Android Agent.
const (
	ReplyOK          byte = 0x00
	ReplyErrGeneral  byte = 0x01
	ReplyErrNoCell   byte = 0x02
	ReplyErrDNS      byte = 0x03
	ReplyErrConnect  byte = 0x04
	ReplyErrInvalid  byte = 0x05
)

const MaxControlFrameSize = 16 * 1024 * 1024 // 16 MiB safety cap

// Control RPC message type constants.
const (
	MsgHeartbeat       = "heartbeat"
	MsgHeartbeatAck    = "heartbeat_ack"
	MsgCommand         = "command"
	MsgCommandAck      = "command_ack"
	MsgLogs            = "logs"
	MsgAccSessionStart = "acc_session_start"
	MsgAccSessionStop  = "acc_session_stop"
	MsgAccFrame        = "acc_frame"
	MsgAccTree         = "acc_tree"
	MsgAccCmd          = "acc_cmd"
	MsgAccState        = "acc_state"
	MsgSnapshotResult  = "snapshot_result"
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

// ReplyError converts a non-zero Agent reply byte into a descriptive error.
func ReplyError(code byte) error {
	switch code {
	case ReplyOK:
		return nil
	case ReplyErrNoCell:
		return errors.New("agent cellular network unavailable (cellular_strict)")
	case ReplyErrDNS:
		return errors.New("agent cellular DNS resolution failed")
	case ReplyErrConnect:
		return errors.New("agent target TCP connect failed")
	case ReplyErrInvalid:
		return errors.New("agent rejected invalid stream header")
	default:
		return fmt.Errorf("agent stream open failed (code=0x%02x)", code)
	}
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
