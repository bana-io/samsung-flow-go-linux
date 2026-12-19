package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

const (
	DefaultKeepAliveInterval = 15 * time.Second
	DefaultWatchdogTimeout   = 45 * time.Second
	DefaultHandshakeTimeout  = 5 * time.Second
)

var (
	ErrHandshakeTimeout    = errors.New("session: phone did not complete RecvHandshakeCommand within timeout")
	ErrNotificationVersion = errors.New("session: phone notification protocol version is below minimum (9)")
	ErrSessionClosed       = errors.New("session: closed")
)

// CloseReason classifies why an active Session ended so the daemon knows whether to auto-reconnect.
type CloseReason int

const (
	CloseNormal CloseReason = iota
	CloseTransportError
	CloseWatchdogExpired
	CloseDecryptionError
	CloseSessionExpired
	CloseEnrollmentDeleted
)

// Config configures an encrypted Notification/Session channel instance.
type Config struct {
	Local             identity.LocalIdentity
	SessionKey        [32]byte
	TargetAuthVersion int
	KeepAliveEnabled  bool // true for Wi-Fi/LAN; false for Bluetooth RFCOMM
	KeepAliveInterval time.Duration
	WatchdogTimeout   time.Duration
	HandshakeTimeout  time.Duration
	OnReady           func(s *Session)
	OnMessage         func(msg FlowMessage)
	OnHdmiChanged     func(connected bool)
	OnClosed          func(reason CloseReason, err error)
}

// Session manages the post-authentication encrypted Samsung Flow channel over TCP or Bluetooth RFCOMM.
type Session struct {
	cfg             Config
	conn            net.Conn
	ciph            crypto.SessionCipher
	reasm           *FrameReassembler
	initialMsgs     []FlowMessage
	writeMu         sync.Mutex
	closeOnce       sync.Once
	closed          chan struct{}
	lastReadUnixNs  atomic.Int64
	peerNotiVersion atomic.Int32
	hdmiConnected   atomic.Bool
}

// Start wraps conn, performs the mandatory 5-second RecvHandshakeCommand exchange,
// and launches background reader, keepalive, and watchdog goroutines.
func Start(ctx context.Context, conn net.Conn, cfg Config) (*Session, error) {
	if cfg.KeepAliveInterval <= 0 {
		cfg.KeepAliveInterval = DefaultKeepAliveInterval
	}
	if cfg.WatchdogTimeout <= 0 {
		cfg.WatchdogTimeout = DefaultWatchdogTimeout
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = DefaultHandshakeTimeout
	}

	ciph, err := NewFlowMessageCipher(cfg.SessionKey, cfg.TargetAuthVersion)
	if err != nil {
		return nil, err
	}

	s := &Session{
		cfg:    cfg,
		conn:   conn,
		ciph:   ciph,
		reasm:  NewFrameReassembler(ciph),
		closed: make(chan struct{}),
	}
	s.lastReadUnixNs.Store(time.Now().UnixNano())
	s.peerNotiVersion.Store(NotificationProtocolVersion)

	if err := s.performHandshake(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}

	if cfg.OnReady != nil {
		cfg.OnReady(s)
	}

	go s.readLoop()
	if cfg.KeepAliveEnabled {
		go s.keepAliveLoop()
		go s.watchdogLoop()
	}
	return s, nil
}

func (s *Session) performHandshake(ctx context.Context) error {
	mac := s.cfg.Local.BluetoothMAC
	if mac == "" {
		mac = identity.FallbackBluetoothMAC
	}
	hsReq := NewMessage(CmdHandshake, &FlowMessageBody{
		AuthConfigInfo: &AuthConfigInfoData{
			MACAddress:             mac,
			IsGearAvailable:        false,
			GearMACAddress:         "",
			IsBioAuthAvailable:     false,
			IsDynamicLockAvailable: false,
			IsGearPopupNeed:        false,
		},
		RemoteDevice: &RemoteDeviceData{
			DeviceID:   s.cfg.Local.DeviceID,
			MACAddress: mac,
		},
	})

	deadline := time.Now().Add(s.cfg.HandshakeTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = s.conn.SetDeadline(deadline)
	defer func() { _ = s.conn.SetDeadline(time.Time{}) }()

	if err := s.Send(hsReq); err != nil {
		return fmt.Errorf("session: send handshake: %w", err)
	}

	buf := make([]byte, 8192)
	var pending []FlowMessage

	for {
		n, err := s.conn.Read(buf)
		if n > 0 {
			s.lastReadUnixNs.Store(time.Now().UnixNano())
			msgs, pErr := s.reasm.Push(buf[:n])
			if pErr != nil {
				return pErr
			}
			for i, m := range msgs {
				if m.Cmd == CmdHandshake {
					if m.Version > 0 && m.Version < MinNotificationProtocolVersion {
						return fmt.Errorf("%w: got %d", ErrNotificationVersion, m.Version)
					}
					if m.Version > 0 {
						s.peerNotiVersion.Store(int32(m.Version))
					}
					if m.Body != nil && m.Body.HdmiInfo != nil {
						s.hdmiConnected.Store(m.Body.HdmiInfo.IsConnected)
						if s.cfg.OnHdmiChanged != nil {
							s.cfg.OnHdmiChanged(m.Body.HdmiInfo.IsConnected)
						}
					}
					// Preserve all messages before and after CmdHandshake in this read chunk for readLoop!
					s.initialMsgs = append(pending, msgs[i+1:]...)
					return nil
				}
				pending = append(pending, m)
			}
		}
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return ErrHandshakeTimeout
			}
			return fmt.Errorf("session: handshake read: %w", err)
		}
	}
}

// Send encrypts and transmits a FlowMessage over the active session connection.
func (s *Session) Send(msg FlowMessage) error {
	select {
	case <-s.closed:
		return ErrSessionClosed
	default:
	}
	raw, err := EncodeFlowMessage(s.ciph, msg)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.conn.Write(raw)
	return err
}

// PeerVersion returns the negotiated notification protocol version reported by the phone during Handshake.
func (s *Session) PeerVersion() int {
	return int(s.peerNotiVersion.Load())
}

// IsDynamicIVAllowed returns true when the connected phone supports v14+ per-file random AES-CTR IVs.
func (s *Session) IsDynamicIVAllowed() bool {
	return s.PeerVersion() >= DynamicIVMinVersion
}

// IsHdmiConnected returns whether the phone reported an active HDMI/DeX connection.
func (s *Session) IsHdmiConnected() bool {
	return s.hdmiConnected.Load()
}

// Done returns a channel closed when the session terminates.
func (s *Session) Done() <-chan struct{} {
	return s.closed
}

// Close gracefully closes the session connection.
func (s *Session) Close() error {
	s.shutdown(CloseNormal, nil)
	return nil
}

func (s *Session) shutdown(reason CloseReason, err error) {
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.conn.Close()
		if s.cfg.OnClosed != nil {
			go s.cfg.OnClosed(reason, err)
		}
	})
}

func (s *Session) readLoop() {
	for _, initMsg := range s.initialMsgs {
		if !s.dispatchMessage(initMsg) {
			return
		}
	}
	s.initialMsgs = nil

	buf := make([]byte, 16384)
	for {
		n, err := s.conn.Read(buf)
		if n > 0 {
			s.lastReadUnixNs.Store(time.Now().UnixNano())
			msgs, pErr := s.reasm.Push(buf[:n])
			for _, m := range msgs {
				if !s.dispatchMessage(m) {
					return
				}
			}
			if pErr != nil {
				if errors.Is(pErr, ErrDecryptionFailed) {
					s.shutdown(CloseDecryptionError, pErr)
				} else {
					s.shutdown(CloseTransportError, pErr)
				}
				return
			}
		}
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				s.shutdown(CloseTransportError, err)
				return
			}
		}
	}
}

func (s *Session) dispatchMessage(msg FlowMessage) bool {
	switch msg.Cmd {
	case CmdSessionExpired:
		s.shutdown(CloseSessionExpired, errors.New("phone reported session expired"))
		return false
	case CmdDeleteEnrollment:
		s.shutdown(CloseEnrollmentDeleted, errors.New("phone deleted PC enrollment"))
		return false
	case CmdHdmiInfo:
		if msg.Body != nil && msg.Body.HdmiInfo != nil {
			s.hdmiConnected.Store(msg.Body.HdmiInfo.IsConnected)
			if s.cfg.OnHdmiChanged != nil {
				s.cfg.OnHdmiChanged(msg.Body.HdmiInfo.IsConnected)
			}
		}
		return true
	case CmdSMPInfo, CmdHotspotControl, CmdHotspotInfo:
		// Explicit no-ops matching Samsung Flow 4.9.1902.0
		return true
	default:
		if s.cfg.OnMessage != nil {
			s.cfg.OnMessage(msg)
		}
		return true
	}
}

func (s *Session) keepAliveLoop() {
	ticker := time.NewTicker(s.cfg.KeepAliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-ticker.C:
			s.writeMu.Lock()
			_, err := s.conn.Write(KeepAliveSendBytes[:])
			s.writeMu.Unlock()
			if err != nil {
				s.shutdown(CloseTransportError, err)
				return
			}
		}
	}
}

func (s *Session) watchdogLoop() {
	checkEvery := s.cfg.WatchdogTimeout / 3
	if checkEvery < 100*time.Millisecond {
		checkEvery = 100 * time.Millisecond
	}
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-ticker.C:
			last := time.Unix(0, s.lastReadUnixNs.Load())
			if time.Since(last) > s.cfg.WatchdogTimeout {
				s.shutdown(CloseWatchdogExpired, errors.New("session: keepalive watchdog expired"))
				return
			}
		}
	}
}
