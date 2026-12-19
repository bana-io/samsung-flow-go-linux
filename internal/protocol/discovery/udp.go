package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

const (
	AdvertisingPort = 45919
	ReceivingPort   = 45920
	DefaultAuthPort = 45921
	DefaultNotiPort = 45922
	ProtocolName    = "_samsungflowauth._tcp"
)

// RequestType identifies the UDP discovery message direction/action.
type RequestType int

const (
	RequestStart   RequestType = 0
	RequestStop    RequestType = 1
	RequestReceive RequestType = 2
)

// DeviceKind matches Samsung.SamsungFlow.Connection.DeviceKind.
type DeviceKind int

const (
	DeviceUnknown DeviceKind = 0
	DevicePhone   DeviceKind = 1
	DeviceTablet  DeviceKind = 2
	DevicePC      DeviceKind = 3
)

func (k DeviceKind) String() string {
	switch k {
	case DevicePhone:
		return "Phone"
	case DeviceTablet:
		return "Tablet"
	case DevicePC:
		return "PC"
	default:
		return "Unknown"
	}
}

// UDPStartPacket is the encrypted UDP broadcast sent by PC to <subnet_broadcast>:45919.
// Note: DeviceType is serialized as a JSON string ("3") and DeviceIDToFind is always present ("" during pairing).
type UDPStartPacket struct {
	RequestType    RequestType `json:"requestType"`
	ProtocolName   string      `json:"protocolName"`
	DeviceID       string      `json:"deviceID"`
	DeviceIDToFind string      `json:"deviceIDToFind"`
	DeviceName     string      `json:"deviceName"`
	PortNumber     int         `json:"portNumber"`
	NotiPortNumber int         `json:"notiPortNumber"`
	DeviceType     string      `json:"deviceType"`
}

// UDPReceivePacket represents an incoming UDP discovery datagram decrypted from port 45920 (or 45919).
type UDPReceivePacket struct {
	RequestType    RequestType     `json:"requestType"`
	ProtocolName   string          `json:"protocolName"`
	DeviceID       string          `json:"deviceID"`
	DeviceIDToFind string          `json:"deviceIDToFind"`
	DeviceIP       string          `json:"deviceIP"`
	DeviceName     string          `json:"deviceName"`
	PortNumber     int             `json:"portNumber"`
	NotiPortNumber int             `json:"notiPortNumber"`
	DeviceTypeRaw  json.RawMessage `json:"deviceType"`
}

// DeviceKind parses DeviceTypeRaw whether encoded as a JSON string ("1") or JSON integer (1).
func (p *UDPReceivePacket) DeviceKind() DeviceKind {
	raw := strings.TrimSpace(string(p.DeviceTypeRaw))
	raw = strings.Trim(raw, `"`)
	if raw == "" {
		return DeviceUnknown
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return DeviceUnknown
	}
	switch DeviceKind(v) {
	case DevicePhone, DeviceTablet, DevicePC:
		return DeviceKind(v)
	default:
		return DeviceUnknown
	}
}

// DiscoveredDevice represents a phone or tablet discovered via UDP or mDNS on the LAN (or Bluetooth).
type DiscoveredDevice struct {
	DeviceID   string     `json:"deviceId"`
	DeviceName string     `json:"deviceName"`
	DeviceKind DeviceKind `json:"deviceKind"`
	Address    string     `json:"address"`
	AuthPort   int        `json:"authPort"`
	NotiPort   int        `json:"notiPort"`
	Transport  string     `json:"transport"` // "wifi" or "bluetooth"
	LastSeen   time.Time  `json:"lastSeen"`
}

// EncodeStartDatagram builds and encrypts a PC UDP discovery broadcast datagram.
func EncodeStartDatagram(local identity.LocalIdentity, targetDeviceID string, authPort, notiPort int) ([]byte, error) {
	if authPort <= 0 {
		authPort = DefaultAuthPort
	}
	if notiPort <= 0 {
		notiPort = DefaultNotiPort
	}
	pkt := UDPStartPacket{
		RequestType:    RequestStart,
		ProtocolName:   ProtocolName,
		DeviceID:       local.DeviceID,
		DeviceIDToFind: targetDeviceID,
		DeviceName:     local.DeviceName,
		PortNumber:     authPort,
		NotiPortNumber: notiPort,
		DeviceType:     strconv.Itoa(int(DevicePC)),
	}
	plain, err := json.Marshal(pkt)
	if err != nil {
		return nil, err
	}
	return crypto.EncryptUDP(plain)
}

// DecodeReceiveDatagram decrypts and validates an incoming phone UDP discovery reply datagram,
// matching UdpWatcher.GetConnectionInformation in Samsung Flow 4.9.1902.0.
func DecodeReceiveDatagram(ciphertext []byte, srcIP net.IP, expectedDeviceID string) (*DiscoveredDevice, error) {
	plain, err := crypto.DecryptUDP(ciphertext)
	if err != nil {
		return nil, err
	}
	var pkt UDPReceivePacket
	if err := json.Unmarshal(plain, &pkt); err != nil {
		return nil, fmt.Errorf("discovery: invalid UDP JSON: %w", err)
	}
	if pkt.ProtocolName != ProtocolName {
		return nil, fmt.Errorf("discovery: unexpected protocolName %q", pkt.ProtocolName)
	}
	if pkt.RequestType != RequestReceive {
		return nil, fmt.Errorf("discovery: ignoring requestType %d", pkt.RequestType)
	}
	if pkt.DeviceID == "" {
		return nil, errors.New("discovery: empty deviceID")
	}
	if expectedDeviceID != "" && !strings.EqualFold(pkt.DeviceID, expectedDeviceID) {
		return nil, fmt.Errorf("discovery: deviceID %q does not match target %q", pkt.DeviceID, expectedDeviceID)
	}

	addr := strings.TrimSpace(pkt.DeviceIP)
	if srcIP != nil {
		if ip4 := srcIP.To4(); ip4 != nil {
			addr = ip4.String()
		} else {
			addr = srcIP.String()
		}
	}
	authPort := pkt.PortNumber
	if authPort <= 0 {
		authPort = DefaultAuthPort
	}
	notiPort := pkt.NotiPortNumber
	if notiPort <= 0 {
		notiPort = DefaultNotiPort
	}
	kind := pkt.DeviceKind()
	if kind == DeviceUnknown {
		kind = DevicePhone
	}
	return &DiscoveredDevice{
		DeviceID:   strings.ToUpper(pkt.DeviceID),
		DeviceName: pkt.DeviceName,
		DeviceKind: kind,
		Address:    addr,
		AuthPort:   authPort,
		NotiPort:   notiPort,
		Transport:  "wifi",
		LastSeen:   time.Now(),
	}, nil
}

// ScanOptions configures UDP + optional mDNS LAN discovery.
type ScanOptions struct {
	Local          identity.LocalIdentity
	TargetDeviceID string        // "" during pairing scan; 8-hex ID during reconnect
	Interval       time.Duration // default 2s
	MaxBroadcasts  int           // default 10 (0 = until ctx canceled)
	ListenAddr     string        // default ":45920"
	TargetAddrs    []*net.UDPAddr
	EnableMDNS     bool
	OnDevice       func(DiscoveredDevice)
}

// Scan broadcasts encrypted UDP discovery packets on port 45919 and listens on UDP port 45920
// (plus optional mDNS on 224.0.0.251:5353) until ctx is canceled or MaxBroadcasts elapses.
func Scan(ctx context.Context, opts ScanOptions) ([]DiscoveredDevice, error) {
	if opts.Interval <= 0 {
		opts.Interval = 2 * time.Second
	}
	if opts.ListenAddr == "" {
		opts.ListenAddr = fmt.Sprintf(":%d", ReceivingPort)
	}
	datagram, err := EncodeStartDatagram(opts.Local, opts.TargetDeviceID, DefaultAuthPort, DefaultNotiPort)
	if err != nil {
		return nil, err
	}

	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var sockErr error
			_ = c.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
			})
			return sockErr
		},
	}

	recvConn, err := lc.ListenPacket(ctx, "udp4", opts.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("discovery: bind UDP %s: %w", opts.ListenAddr, err)
	}
	defer recvConn.Close()

	sendConn, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return nil, fmt.Errorf("discovery: open broadcast socket: %w", err)
	}
	defer sendConn.Close()

	var (
		mu      sync.Mutex
		seen    = make(map[string]DiscoveredDevice)
		foundCh = make(chan struct{}, 1)
	)
	recordDevice := func(dev DiscoveredDevice) {
		if dev.DeviceID == "" || strings.EqualFold(dev.DeviceID, opts.Local.DeviceID) {
			return
		}
		if opts.TargetDeviceID != "" && !strings.EqualFold(dev.DeviceID, opts.TargetDeviceID) {
			return
		}
		mu.Lock()
		seen[dev.DeviceID] = dev
		mu.Unlock()
		if opts.OnDevice != nil {
			opts.OnDevice(dev)
		}
		if opts.TargetDeviceID != "" {
			select {
			case foundCh <- struct{}{}:
			default:
			}
		}
	}

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Reader goroutine on UDP 45920
	go func() {
		buf := make([]byte, 4096)
		for {
			_ = recvConn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
			n, addr, rErr := recvConn.ReadFrom(buf)
			if rErr != nil {
				if scanCtx.Err() != nil {
					return
				}
				var ne net.Error
				if errors.As(rErr, &ne) && ne.Timeout() {
					continue
				}
				return
			}
			var srcIP net.IP
			if ua, ok := addr.(*net.UDPAddr); ok {
				srcIP = ua.IP
			}
			dev, dErr := DecodeReceiveDatagram(buf[:n], srcIP, opts.TargetDeviceID)
			if dErr == nil && dev != nil {
				recordDevice(*dev)
			}
		}
	}()

	if opts.EnableMDNS {
		go func() {
			_ = ListenMDNS(scanCtx, recordDevice)
		}()
	}

	resolveTargets := func() []*net.UDPAddr {
		if len(opts.TargetAddrs) > 0 {
			return opts.TargetAddrs
		}
		subnets, sErr := identity.TargetSubnets()
		var targets []*net.UDPAddr
		if sErr == nil {
			for _, s := range subnets {
				targets = append(targets, &net.UDPAddr{IP: s.BroadcastIP, Port: AdvertisingPort})
			}
		}
		if len(targets) == 0 {
			targets = append(targets, &net.UDPAddr{IP: net.IPv4bcast, Port: AdvertisingPort})
		}
		return targets
	}

	broadcastOnce := func() {
		for _, dst := range resolveTargets() {
			_, _ = sendConn.WriteTo(datagram, dst)
		}
	}

	broadcastOnce()
	sent := 1
	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()

	for {
		if opts.MaxBroadcasts > 0 && sent >= opts.MaxBroadcasts {
			// Wait one final interval for any in-flight reply.
			select {
			case <-scanCtx.Done():
			case <-foundCh:
			case <-time.After(opts.Interval):
			}
			break
		}
		select {
		case <-scanCtx.Done():
			goto done
		case <-foundCh:
			goto done
		case <-ticker.C:
			broadcastOnce()
			sent++
		}
	}

done:
	cancel()
	mu.Lock()
	defer mu.Unlock()
	out := make([]DiscoveredDevice, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	return out, nil
}
