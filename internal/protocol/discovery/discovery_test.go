package discovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

func TestUDPStartAndReceiveRoundTrip(t *testing.T) {
	local := identity.LocalIdentity{
		DeviceID:     "AABBCCDD",
		DeviceName:   "FEDORA-PC",
		BluetoothMAC: "11:22:33:44:55:66",
	}
	startPkt, err := EncodeStartDatagram(local, "", 45921, 45922)
	if err != nil {
		t.Fatal(err)
	}
	plainStart, err := crypto.DecryptUDP(startPkt)
	if err != nil {
		t.Fatal(err)
	}
	var decodedStart map[string]any
	if err := json.Unmarshal(plainStart, &decodedStart); err != nil {
		t.Fatal(err)
	}
	if decodedStart["deviceType"] != "3" {
		t.Fatalf("expected string deviceType \"3\", got %#v", decodedStart["deviceType"])
	}
	if _, hasFind := decodedStart["deviceIDToFind"]; !hasFind {
		t.Fatal("expected deviceIDToFind field to be serialized even when empty")
	}

	// Simulate Android reply (189B-style JSON with string deviceType "1")
	phoneReplyJSON := []byte(`{"deviceID":"11223344","deviceIP":"10.0.0.99","deviceName":"Galaxy S24","deviceType":"1","notiPortNumber":42269,"portNumber":44121,"protocolName":"_samsungflowauth._tcp","requestType":2}`)
	replyCipher, err := crypto.EncryptUDP(phoneReplyJSON)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := DecodeReceiveDatagram(replyCipher, net.ParseIP("192.168.1.150"), "")
	if err != nil {
		t.Fatal(err)
	}
	// Source IP from UDP header must override deviceIP in JSON!
	if dev.Address != "192.168.1.150" || dev.AuthPort != 44121 || dev.NotiPort != 42269 || dev.DeviceKind != DevicePhone {
		t.Fatalf("unexpected DiscoveredDevice: %+v", dev)
	}
}

func TestLoopbackScan(t *testing.T) {
	// Bind ephemeral mock phone advertising listener and PC receive listener
	phoneAdvConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer phoneAdvConn.Close()
	phoneAdvAddr := phoneAdvConn.LocalAddr().(*net.UDPAddr)

	// Pick an ephemeral receive port by probing then closing
	probe, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pcRecvAddr := probe.LocalAddr().String()
	pcRecvUDP := probe.LocalAddr().(*net.UDPAddr)
	_ = probe.Close()

	// Mock phone waits for PC broadcast and replies to pcRecvUDP
	go func() {
		buf := make([]byte, 2048)
		n, _, rErr := phoneAdvConn.ReadFrom(buf)
		if rErr != nil {
			return
		}
		if _, dErr := crypto.DecryptUDP(buf[:n]); dErr != nil {
			return
		}
		reply := []byte(`{"deviceID":"DEADBEEF","deviceIP":"127.0.0.1","deviceName":"Mock Galaxy","deviceType":"1","notiPortNumber":43002,"portNumber":43001,"protocolName":"_samsungflowauth._tcp","requestType":2}`)
		enc, _ := crypto.EncryptUDP(reply)
		_, _ = phoneAdvConn.WriteTo(enc, pcRecvUDP)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	devs, err := Scan(ctx, ScanOptions{
		Local:          identity.LocalIdentity{DeviceID: "CAFEBABE", DeviceName: "LINUX"},
		TargetDeviceID: "DEADBEEF",
		Interval:       100 * time.Millisecond,
		MaxBroadcasts:  5,
		ListenAddr:     pcRecvAddr,
		TargetAddrs:    []*net.UDPAddr{phoneAdvAddr},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 1 || devs[0].DeviceID != "DEADBEEF" || devs[0].AuthPort != 43001 || devs[0].NotiPort != 43002 {
		t.Fatalf("unexpected Scan result: %+v", devs)
	}
}

func TestParseMDNSPacket(t *testing.T) {
	var pkt bytes.Buffer
	// Header: ID=0, Flags=0x8400, QD=0, AN=3 (2 SRV + 1 A), NS=0, AR=0
	_ = binary.Write(&pkt, binary.BigEndian, [6]uint16{0, 0x8400, 0, 3, 0, 0})

	writeName := func(b *bytes.Buffer, name string) {
		for _, lbl := range bytes.Split([]byte(name), []byte(".")) {
			b.WriteByte(byte(len(lbl)))
			b.Write(lbl)
		}
		b.WriteByte(0)
	}

	// RR 1: SRV 1Galaxy S2489ABCDEF._samsungflowauth._tcp.local -> galaxy.local:44121
	writeName(&pkt, "1Galaxy S2489ABCDEF._samsungflowauth._tcp.local")
	_ = binary.Write(&pkt, binary.BigEndian, dnsTypeSRV)
	_ = binary.Write(&pkt, binary.BigEndian, uint16(0x8001))
	_ = binary.Write(&pkt, binary.BigEndian, uint32(120))
	var srv1 bytes.Buffer
	_ = binary.Write(&srv1, binary.BigEndian, [3]uint16{0, 0, 44121})
	writeName(&srv1, "galaxy.local")
	_ = binary.Write(&pkt, binary.BigEndian, uint16(srv1.Len()))
	pkt.Write(srv1.Bytes())

	// RR 2: SRV 1Galaxy S2489ABCDEF._samsungflownoti._tcp.local -> galaxy.local:42269
	writeName(&pkt, "1Galaxy S2489ABCDEF._samsungflownoti._tcp.local")
	_ = binary.Write(&pkt, binary.BigEndian, dnsTypeSRV)
	_ = binary.Write(&pkt, binary.BigEndian, uint16(0x8001))
	_ = binary.Write(&pkt, binary.BigEndian, uint32(120))
	var srv2 bytes.Buffer
	_ = binary.Write(&srv2, binary.BigEndian, [3]uint16{0, 0, 42269})
	writeName(&srv2, "galaxy.local")
	_ = binary.Write(&pkt, binary.BigEndian, uint16(srv2.Len()))
	pkt.Write(srv2.Bytes())

	// RR 3: A galaxy.local -> 192.168.1.150
	writeName(&pkt, "galaxy.local")
	_ = binary.Write(&pkt, binary.BigEndian, dnsTypeA)
	_ = binary.Write(&pkt, binary.BigEndian, uint16(0x8001))
	_ = binary.Write(&pkt, binary.BigEndian, uint32(120))
	_ = binary.Write(&pkt, binary.BigEndian, uint16(4))
	pkt.Write([]byte{192, 168, 1, 150})

	devs := ParseMDNSPacket(pkt.Bytes(), nil)
	if len(devs) != 1 {
		t.Fatalf("expected 1 device from mDNS packet, got %d", len(devs))
	}
	d := devs[0]
	if d.DeviceID != "89ABCDEF" || d.DeviceName != "Galaxy S24" || d.DeviceKind != DevicePhone ||
		d.Address != "192.168.1.150" || d.AuthPort != 44121 || d.NotiPort != 42269 {
		t.Fatalf("unexpected mDNS device: %+v", d)
	}
}
