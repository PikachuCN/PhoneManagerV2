package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xtaci/smux"
)

// SmuxConfig returns the standardized Smux v2 parameters shared between Go Server and Android Agent.
func SmuxConfig() *smux.Config {
	cfg := smux.DefaultConfig()
	cfg.Version = 2
	cfg.KeepAliveInterval = 25 * time.Second
	cfg.KeepAliveTimeout = 75 * time.Second
	cfg.MaxFrameSize = 16384
	cfg.MaxReceiveBuffer = 1048576
	cfg.MaxStreamBuffer = 262144
	return cfg
}

// AgentSession represents a single active Smux v2 reverse tunnel from an Android Agent.
type AgentSession struct {
	SessionID   uint64
	DeviceID    uint
	DeviceUUID  string
	RemoteAddr  string
	ConnectedAt time.Time

	smuxSess *smux.Session
	hub      *Hub

	ctrlMu     sync.Mutex
	ctrlStream *smux.Stream

	ackMu      sync.Mutex
	pendingAck map[string]chan json.RawMessage

	activeStreams      atomic.Int64
	supportsSyncBundle atomic.Bool
	closed             atomic.Bool
	closeOnce          sync.Once
}

func newAgentSession(sessionID uint64, deviceID uint, deviceUUID, remoteAddr string, sess *smux.Session, hub *Hub) *AgentSession {
	return &AgentSession{
		SessionID:   sessionID,
		DeviceID:    deviceID,
		DeviceUUID:  deviceUUID,
		RemoteAddr:  remoteAddr,
		ConnectedAt: time.Now().UTC(),
		smuxSess:    sess,
		hub:         hub,
		pendingAck:  make(map[string]chan json.RawMessage),
	}
}

// SetSupportsSyncBundle records whether this Agent session declared support for zero-RTT "sync_bundle" hot pushes.
func (s *AgentSession) SetSupportsSyncBundle(v bool) {
	if s == nil {
		return
	}
	s.supportsSyncBundle.Store(v)
}

// SupportsSyncBundle reports whether this Agent session declared "sync_bundle" hot-push capability.
func (s *AgentSession) SupportsSyncBundle() bool {
	if s == nil {
		return false
	}
	return s.supportsSyncBundle.Load()
}

// ActiveStreams returns the current number of active Smux streams.
func (s *AgentSession) ActiveStreams() int {
	if s.smuxSess == nil || s.smuxSess.IsClosed() {
		return 0
	}
	return s.smuxSess.NumStreams()
}

// IsClosed reports whether the underlying Smux session is closed.
func (s *AgentSession) IsClosed() bool {
	return s.closed.Load() || s.smuxSess == nil || s.smuxSess.IsClosed()
}

// Close terminates the Smux session and wakes any waiting RPC callers.
func (s *AgentSession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.ackMu.Lock()
		for k, ch := range s.pendingAck {
			close(ch)
			delete(s.pendingAck, k)
		}
		s.ackMu.Unlock()
		if s.smuxSess != nil {
			err = s.smuxSess.Close()
		}
	})
	return err
}

// RunAcceptLoop accepts Agent-initiated streams (specifically 0x03 CONTROL_RPC) until closed.
func (s *AgentSession) RunAcceptLoop() {
	defer func() {
		_ = s.Close()
		s.hub.unregister(s)
	}()

	for {
		stream, err := s.smuxSess.AcceptStream()
		if err != nil {
			return
		}
		go s.handleIncomingStream(stream)
	}
}

func (s *AgentSession) handleIncomingStream(stream *smux.Stream) {
	defer stream.Close()

	var kind [1]byte
	if _, err := io.ReadFull(stream, kind[:]); err != nil {
		return
	}

	switch kind[0] {
	case StreamControlRPC:
		s.ctrlMu.Lock()
		if s.ctrlStream != nil && s.ctrlStream != stream {
			_ = s.ctrlStream.Close()
		}
		s.ctrlStream = stream
		s.ctrlMu.Unlock()

		defer func() {
			s.ctrlMu.Lock()
			if s.ctrlStream == stream {
				s.ctrlStream = nil
			}
			s.ctrlMu.Unlock()
		}()

		for {
			msg, err := ReadControlFrame(stream)
			if err != nil {
				return
			}
			s.dispatchControlMessage(msg)
		}
	case StreamMediaProjection:
		if s.hub.OnProjectionStream != nil {
			s.hub.OnProjectionStream(s, stream)
		}
		return
	default:
		// Unknown client-opened stream type; close immediately.
		return
	}
}

func (s *AgentSession) dispatchControlMessage(msg *ControlMessage) {
	switch msg.Type {
	case MsgHeartbeat:
		if s.hub.OnHeartbeat != nil {
			ackPayload, err := s.hub.OnHeartbeat(s, msg.Payload)
			if err == nil && ackPayload != nil {
				raw, _ := json.Marshal(ackPayload)
				_ = s.SendControl(&ControlMessage{
					Type:    MsgHeartbeatAck,
					ID:      msg.ID,
					Ts:      time.Now().UnixMilli(),
					Payload: raw,
				})
			}
		}
	case MsgCommandAck:
		var ackMeta struct {
			CommandID string `json:"commandId"`
		}
		_ = json.Unmarshal(msg.Payload, &ackMeta)
		key := ackMeta.CommandID
		if key == "" {
			key = msg.ID
		}
		if key != "" {
			s.ackMu.Lock()
			ch, ok := s.pendingAck[key]
			if ok {
				delete(s.pendingAck, key)
			}
			s.ackMu.Unlock()
			if ok {
				select {
				case ch <- msg.Payload:
				default:
				}
			}
		}
		if s.hub.OnCommandAck != nil {
			s.hub.OnCommandAck(s, msg.Payload)
		}
	case MsgLogs:
		if s.hub.OnLogs != nil {
			s.hub.OnLogs(s, msg.Payload)
		}
	case MsgAccFrame, MsgAccTree, MsgAccState, MsgAccClipboard, MsgAccInputResult, MsgProjState:
		if s.hub.OnAccMessage != nil {
			s.hub.OnAccMessage(s, msg)
		}
	case MsgRecordStatus:
		if s.hub.OnRecordStatus != nil {
			s.hub.OnRecordStatus(s, msg.Payload)
		}
		if s.hub.OnAccMessage != nil {
			s.hub.OnAccMessage(s, msg)
		}
	case MsgSnapshotResult:
		if s.hub.OnSnapshot != nil {
			s.hub.OnSnapshot(s, msg.Payload)
		}
	case MsgAdbWirelessDiscovered:
		if s.hub.OnWirelessAdbDiscovered != nil {
			s.hub.OnWirelessAdbDiscovered(s, msg.Payload)
		}
	}
}

// SendControl writes a JSON ControlMessage to the Agent's persistent 0x03 control stream.
func (s *AgentSession) SendControl(msg *ControlMessage) error {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.ctrlStream == nil {
		return errors.New("agent control stream not ready")
	}
	if msg.Ts == 0 {
		msg.Ts = time.Now().UnixMilli()
	}
	_ = s.ctrlStream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = s.ctrlStream.SetWriteDeadline(time.Time{}) }()
	return WriteControlFrame(s.ctrlStream, msg)
}

// SendRPC sends a typed control message with arbitrary payload struct.
func (s *AgentSession) SendRPC(msgType, id string, payload any) error {
	var raw json.RawMessage
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	return s.SendControl(&ControlMessage{
		Type:    msgType,
		ID:      id,
		Ts:      time.Now().UnixMilli(),
		Payload: raw,
	})
}

// SendCommandAndWait dispatches a command and optionally waits for command_ack within ctx.
func (s *AgentSession) SendCommandAndWait(ctx context.Context, commandID, commandType string, payload any) (json.RawMessage, error) {
	ch := make(chan json.RawMessage, 1)
	s.ackMu.Lock()
	s.pendingAck[commandID] = ch
	s.ackMu.Unlock()

	defer func() {
		s.ackMu.Lock()
		delete(s.pendingAck, commandID)
		s.ackMu.Unlock()
	}()

	cmdBody := map[string]any{
		"commandId":   commandID,
		"commandType": commandType,
		"payload":     payload,
	}
	if err := s.SendRPC(MsgCommand, commandID, cmdBody); err != nil {
		return nil, err
	}

	select {
	case ack, ok := <-ch:
		if !ok {
			return nil, errors.New("agent tunnel disconnected while awaiting ack")
		}
		return ack, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// DialProxyTCP opens an even server->agent Smux stream for 4G/5G cellular TCP proxying:
// Header: [0x01][netPolicy:1B][hostLen:1B][hostUTF8][port:uint16 BE]
// Reply:  [status:1B] (0x00 = OK)
func (s *AgentSession) DialProxyTCP(ctx context.Context, netPolicy byte, host string, port uint16) (net.Conn, error) {
	if s.IsClosed() {
		return nil, errors.New("agent tunnel session closed")
	}
	if len(host) == 0 || len(host) > 255 {
		return nil, fmt.Errorf("invalid target host length: %d", len(host))
	}

	stream, err := s.smuxSess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("open smux proxy stream: %w", err)
	}

	// Apply connect deadline from ctx (default 15s)
	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = stream.SetDeadline(deadline)

	hdr := make([]byte, 1+1+1+len(host)+2)
	hdr[0] = StreamProxyTCP
	hdr[1] = netPolicy
	hdr[2] = byte(len(host))
	copy(hdr[3:3+len(host)], host)
	binary.BigEndian.PutUint16(hdr[3+len(host):], port)

	if _, err := stream.Write(hdr); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("write proxy stream header: %w", err)
	}

	var reply [1]byte
	if _, err := io.ReadFull(stream, reply[:]); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("read proxy stream reply: %w", err)
	}
	if reply[0] != ReplyOK {
		_ = stream.Close()
		return nil, ReplyError(reply[0])
	}

	// Clear handshake deadline for long-lived proxying
	_ = stream.SetDeadline(time.Time{})
	return stream, nil
}

// DialLocalADB opens an even server->agent Smux stream bridging directly to 127.0.0.1:<port> on the phone:
// Header: [0x02][port:uint16 BE]
// Reply:  [status:1B] (0x00 = OK)
func (s *AgentSession) DialLocalADB(ctx context.Context, port uint16) (net.Conn, error) {
	if s.IsClosed() {
		return nil, errors.New("agent tunnel session closed")
	}
	if port == 0 {
		port = 5555
	}

	stream, err := s.smuxSess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("open smux adb stream: %w", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = stream.SetDeadline(deadline)

	var hdr [3]byte
	hdr[0] = StreamLocalADB
	binary.BigEndian.PutUint16(hdr[1:3], port)

	if _, err := stream.Write(hdr[:]); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("write adb stream header: %w", err)
	}

	var reply [1]byte
	if _, err := io.ReadFull(stream, reply[:]); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("read adb stream reply: %w", err)
	}
	if reply[0] != ReplyOK {
		_ = stream.Close()
		return nil, ReplyError(reply[0])
	}

	_ = stream.SetDeadline(time.Time{})
	return stream, nil
}
