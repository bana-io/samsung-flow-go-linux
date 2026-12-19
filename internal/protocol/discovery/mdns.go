package discovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"syscall"
	"time"
)

const (
	mdnsMulticastIPv4 = "224.0.0.251"
	mdnsPort          = 5353
	mdnsAuthService   = "_samsungflowauth._tcp.local"
	mdnsNotiService   = "_samsungflownoti._tcp.local"

	dnsTypeA   uint16 = 1
	dnsTypePTR uint16 = 12
	dnsTypeTXT uint16 = 16
	dnsTypeSRV uint16 = 33
)

// ParseMDNSPacket extracts Samsung Flow device advertisements (_samsungflowauth._tcp.local & _samsungflownoti._tcp.local)
// from a raw DNS/mDNS wire packet.
// Android Samsung Flow advertises instance names of the form:
//
//	<deviceTypeDigit><deviceName><8HexDeviceID>._samsungflowauth._tcp.local
func ParseMDNSPacket(pkt []byte, fallbackSrcIP net.IP) []DiscoveredDevice {
	if len(pkt) < 12 {
		return nil
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	anCount := int(binary.BigEndian.Uint16(pkt[6:8]))
	nsCount := int(binary.BigEndian.Uint16(pkt[8:10]))
	arCount := int(binary.BigEndian.Uint16(pkt[10:12]))

	off := 12
	for i := 0; i < qdCount; i++ {
		var ok bool
		_, off, ok = readDNSName(pkt, off)
		if !ok || off+4 > len(pkt) {
			return nil
		}
		off += 4 // QTYPE + QCLASS
	}

	type srvEntry struct {
		service  string
		instance string
		target   string
		port     int
	}
	var srvs []srvEntry
	hostIPs := make(map[string]string)

	totalRR := anCount + nsCount + arCount
	for i := 0; i < totalRR && off < len(pkt); i++ {
		name, nextOff, ok := readDNSName(pkt, off)
		if !ok || nextOff+10 > len(pkt) {
			break
		}
		rrType := binary.BigEndian.Uint16(pkt[nextOff : nextOff+2])
		rdLen := int(binary.BigEndian.Uint16(pkt[nextOff+8 : nextOff+10]))
		rdataOff := nextOff + 10
		if rdataOff+rdLen > len(pkt) {
			break
		}
		off = rdataOff + rdLen

		lowerName := strings.TrimSuffix(strings.ToLower(name), ".")
		switch rrType {
		case dnsTypeA:
			if rdLen == 4 {
				ip := net.IP(pkt[rdataOff : rdataOff+4]).String()
				hostIPs[lowerName] = ip
			}
		case dnsTypeSRV:
			if rdLen > 6 {
				port := int(binary.BigEndian.Uint16(pkt[rdataOff+4 : rdataOff+6]))
				target, _, tOK := readDNSName(pkt, rdataOff+6)
				if !tOK {
					continue
				}
				trimmedName := strings.TrimSuffix(name, ".")
				lowerTrimmed := strings.ToLower(trimmedName)
				for _, svc := range []string{mdnsAuthService, mdnsNotiService} {
					suffix := "." + svc
					if strings.HasSuffix(lowerTrimmed, suffix) {
						inst := trimmedName[:len(trimmedName)-len(suffix)]
						srvs = append(srvs, srvEntry{
							service:  svc,
							instance: inst,
							target:   strings.TrimSuffix(strings.ToLower(target), "."),
							port:     port,
						})
					}
				}
			}
		}
	}

	if len(srvs) == 0 {
		return nil
	}

	byID := make(map[string]*DiscoveredDevice)
	for _, s := range srvs {
		kind, devName, devID, ok := parseFlowInstanceLabel(s.instance)
		if !ok {
			continue
		}
		d, exists := byID[devID]
		if !exists {
			ip := hostIPs[s.target]
			if ip == "" && fallbackSrcIP != nil {
				if ip4 := fallbackSrcIP.To4(); ip4 != nil {
					ip = ip4.String()
				} else {
					ip = fallbackSrcIP.String()
				}
			}
			d = &DiscoveredDevice{
				DeviceID:   devID,
				DeviceName: devName,
				DeviceKind: kind,
				Address:    ip,
				AuthPort:   DefaultAuthPort,
				NotiPort:   DefaultNotiPort,
				Transport:  "wifi",
				LastSeen:   time.Now(),
			}
			byID[devID] = d
		}
		if d.Address == "" && hostIPs[s.target] != "" {
			d.Address = hostIPs[s.target]
		}
		if s.service == mdnsAuthService && s.port > 0 {
			d.AuthPort = s.port
		} else if s.service == mdnsNotiService && s.port > 0 {
			d.NotiPort = s.port
		}
	}

	out := make([]DiscoveredDevice, 0, len(byID))
	for _, d := range byID {
		if d.Address != "" {
			out = append(out, *d)
		}
	}
	return out
}

// parseFlowInstanceLabel parses "<1-digit-type><DeviceName><8-hex-deviceID>" (e.g. "1Galaxy S24A1B2C3D4").
func parseFlowInstanceLabel(instance string) (DeviceKind, string, string, bool) {
	if len(instance) < 10 {
		return DeviceUnknown, "", "", false
	}
	var kind DeviceKind
	switch instance[0] {
	case '1':
		kind = DevicePhone
	case '2':
		kind = DeviceTablet
	case '3':
		kind = DevicePC
	default:
		return DeviceUnknown, "", "", false
	}
	devID := strings.ToUpper(instance[len(instance)-8:])
	for i := 0; i < 8; i++ {
		c := devID[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F')) {
			return DeviceUnknown, "", "", false
		}
	}
	devName := strings.TrimSpace(instance[1 : len(instance)-8])
	if devName == "" {
		devName = "Samsung Device"
	}
	return kind, devName, devID, true
}

func readDNSName(pkt []byte, start int) (string, int, bool) {
	var labels []string
	off := start
	nextOff := -1
	jumps := 0
	for {
		if off >= len(pkt) || jumps > 32 {
			return "", 0, false
		}
		b := pkt[off]
		if b == 0 {
			if nextOff == -1 {
				nextOff = off + 1
			}
			break
		}
		if b&0xC0 == 0xC0 {
			if off+1 >= len(pkt) {
				return "", 0, false
			}
			ptr := int(b&0x3F)<<8 | int(pkt[off+1])
			if nextOff == -1 {
				nextOff = off + 2
			}
			off = ptr
			jumps++
			continue
		}
		if b&0xC0 != 0 {
			return "", 0, false
		}
		l := int(b)
		off++
		if off+l > len(pkt) {
			return "", 0, false
		}
		labels = append(labels, string(pkt[off:off+l]))
		off += l
	}
	return strings.Join(labels, "."), nextOff, true
}

// BuildMDNSQuery constructs a DNS-SD PTR query packet for _samsungflowauth._tcp.local and _samsungflownoti._tcp.local.
func BuildMDNSQuery() []byte {
	var buf bytes.Buffer
	// Header: ID=0, Flags=0, QDCOUNT=2, AN=0, NS=0, AR=0
	_ = binary.Write(&buf, binary.BigEndian, [6]uint16{0, 0, 2, 0, 0, 0})
	for _, qname := range []string{mdnsAuthService, mdnsNotiService} {
		for _, part := range strings.Split(qname, ".") {
			buf.WriteByte(byte(len(part)))
			buf.WriteString(part)
		}
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.BigEndian, dnsTypePTR)
		_ = binary.Write(&buf, binary.BigEndian, uint16(0x0001)) // IN class
	}
	return buf.Bytes()
}

// ListenMDNS listens on UDP multicast 224.0.0.251:5353 and invokes onDevice for discovered Samsung Flow phones.
func ListenMDNS(ctx context.Context, onDevice func(DiscoveredDevice)) error {
	mcastAddr := &net.UDPAddr{IP: net.ParseIP(mdnsMulticastIPv4), Port: mdnsPort}
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			_ = c.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
			return nil
		},
	}
	pconn, err := lc.ListenPacket(ctx, "udp4", ":5353")
	if err != nil {
		// Fallback to ephemeral port so active PTR query replies still work if port 5353 is busy without SO_REUSEPORT.
		pconn, err = net.ListenPacket("udp4", ":0")
		if err != nil {
			return err
		}
	}
	defer pconn.Close()

	query := BuildMDNSQuery()
	_, _ = pconn.WriteTo(query, mcastAddr)

	buf := make([]byte, 8192)
	for {
		_ = pconn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, src, rErr := pconn.ReadFrom(buf)
		if rErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(rErr, &ne) && ne.Timeout() {
				continue
			}
			return rErr
		}
		var srcIP net.IP
		if ua, ok := src.(*net.UDPAddr); ok {
			srcIP = ua.IP
		}
		for _, dev := range ParseMDNSPacket(buf[:n], srcIP) {
			if onDevice != nil {
				onDevice(dev)
			}
		}
	}
}
