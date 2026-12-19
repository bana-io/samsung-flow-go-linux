//go:build linux

package bluetooth

import (
	"bytes"
	"testing"
)

func TestParseBDAddrLittleEndian(t *testing.T) {
	got, err := ParseBDAddrLittleEndian("AA:BB:CC:11:22:33")
	if err != nil {
		t.Fatal(err)
	}
	want := [6]byte{0x33, 0x22, 0x11, 0xCC, 0xBB, 0xAA}
	if !bytes.Equal(got[:], want[:]) {
		t.Fatalf("ParseBDAddrLittleEndian = %x, want %x", got, want)
	}
	if _, err := ParseBDAddrLittleEndian("invalid-mac"); err == nil {
		t.Fatal("expected error for invalid MAC")
	}
}

func TestParseBlueZRowsAndPhoneFilter(t *testing.T) {
	sample := "AA:BB:CC:DD:EE:01\tGalaxy S24\t5898764\t1\t0\t00001105-0000-1000-8000-00805f9b34fb,bd3c76f3-8572-4687-b392-0fe5bdefe643\n" +
		"11:22:33:44:55:66\tWireless Headphones\t2360324\t1\t1\t0000110b-0000-1000-8000-00805f9b34fb\n"
	devs := parseBlueZRows(sample)
	if len(devs) != 2 {
		t.Fatalf("expected 2 parsed BlueZ devices, got %d", len(devs))
	}
	if !devs[0].IsPhoneOrTablet() {
		t.Fatal("expected Galaxy S24 (CoD Phone + Flow UUID) to match IsPhoneOrTablet")
	}
	if devs[1].IsPhoneOrTablet() {
		t.Fatal("expected Audio/Video headphones (CoD Major=4) not to match IsPhoneOrTablet")
	}
}
