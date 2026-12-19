package identity

import (
	"crypto/sha512"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	FallbackDeviceID     = "FFFFFFFF"
	FallbackDeviceName   = "LINUX-PC"
	FallbackBluetoothMAC = "00:00:00:00:00:00"
)

// LocalIdentity holds stable local PC identifiers advertised in Samsung Flow discovery and auth packets.
type LocalIdentity struct {
	DeviceID     string
	DeviceName   string
	BluetoothMAC string
}

// SubnetInfo describes an active local IPv4 network interface and its directed broadcast address.
type SubnetInfo struct {
	InterfaceName string
	LocalIP       net.IP
	BroadcastIP   net.IP
	Network       *net.IPNet
}

// Load detects the local PC's Samsung Flow identity using /etc/machine-id, hostname, and sysfs Bluetooth adapters.
func Load() LocalIdentity {
	return LocalIdentity{
		DeviceID:     DetectDeviceID("/etc/machine-id", "/var/lib/dbus/machine-id"),
		DeviceName:   DetectDeviceName(),
		BluetoothMAC: DetectBluetoothMAC("/sys/class/bluetooth"),
	}
}

// DetectDeviceID hashes the first readable machine-id file with SHA-512 and formats the first 4 bytes as 8 uppercase hex chars,
// matching Samsung Flow Windows LocalDeviceInformation.GetLocalSystemId().
func DetectDeviceID(paths ...string) string {
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			continue
		}
		return DeviceIDFromSeed([]byte(trimmed))
	}
	return FallbackDeviceID
}

// DeviceIDFromSeed computes the 8-character uppercase hex DeviceID from arbitrary seed bytes.
func DeviceIDFromSeed(seed []byte) string {
	if len(seed) == 0 {
		return FallbackDeviceID
	}
	sum := sha512.Sum512(seed)
	return strings.ToUpper(hex.EncodeToString(sum[:4]))
}

// DetectDeviceName returns the uppercase local hostname without any ".local" suffix.
func DetectDeviceName() string {
	host, err := os.Hostname()
	if err != nil {
		return FallbackDeviceName
	}
	return NormalizeDeviceName(host)
}

// NormalizeDeviceName normalizes a hostname according to Samsung Flow PC naming rules.
func NormalizeDeviceName(host string) string {
	cleaned := strings.TrimSpace(host)
	if strings.HasSuffix(strings.ToLower(cleaned), ".local") {
		cleaned = cleaned[:len(cleaned)-len(".local")]
	}
	cleaned = strings.ToUpper(strings.TrimSpace(cleaned))
	if cleaned == "" {
		return FallbackDeviceName
	}
	return cleaned
}

// DetectBluetoothMAC inspects /sys/class/bluetooth/hci*/address and returns the first valid adapter address.
func DetectBluetoothMAC(sysfsDir string) string {
	matches, err := filepath.Glob(filepath.Join(sysfsDir, "hci*", "address"))
	if err != nil || len(matches) == 0 {
		return FallbackBluetoothMAC
	}
	sort.Strings(matches)
	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		addr := strings.ToUpper(strings.TrimSpace(string(raw)))
		if hw, err := net.ParseMAC(addr); err == nil && len(hw) == 6 && addr != FallbackBluetoothMAC {
			return addr
		}
	}
	return FallbackBluetoothMAC
}

// TargetSubnets enumerates active non-loopback IPv4 subnets and computes each subnet's directed broadcast IP.
func TargetSubnets() ([]SubnetInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []SubnetInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			mask := net.IP(ipNet.Mask).To4()
			if len(mask) != 4 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^mask[i]
			}
			out = append(out, SubnetInfo{
				InterfaceName: iface.Name,
				LocalIP:       append(net.IP(nil), ip4...),
				BroadcastIP:   bcast,
				Network: &net.IPNet{
					IP:   ip4.Mask(ipNet.Mask),
					Mask: append(net.IPMask(nil), mask...),
				},
			})
		}
	}
	return out, nil
}

// LocalIPForPeer determines which local IPv4 address routes to peerAddr without transmitting any packets.
func LocalIPForPeer(peerIP string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(peerIP))
	if ip != nil && ip.IsLoopback() {
		return "127.0.0.1", nil
	}
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: 45919})
	if err != nil {
		subnets, sErr := TargetSubnets()
		if sErr == nil && len(subnets) > 0 {
			return subnets[0].LocalIP.String(), nil
		}
		return "", err
	}
	defer conn.Close()
	udpAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || udpAddr.IP == nil {
		return "", err
	}
	return udpAddr.IP.String(), nil
}
