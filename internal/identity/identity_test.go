package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceIDFromSeed(t *testing.T) {
	id := DeviceIDFromSeed([]byte("0123456789abcdef0123456789abcdef"))
	if len(id) != 8 {
		t.Fatalf("expected 8-char hex DeviceID, got %q", id)
	}
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'A' && r <= 'F')) {
			t.Fatalf("expected uppercase hex char, got %q in %q", r, id)
		}
	}
	if got := DeviceIDFromSeed(nil); got != FallbackDeviceID {
		t.Fatalf("expected fallback %q, got %q", FallbackDeviceID, got)
	}
}

func TestDetectDeviceIDAndBluetoothMAC(t *testing.T) {
	tmp := t.TempDir()
	mid := filepath.Join(tmp, "machine-id")
	if err := os.WriteFile(mid, []byte("test-machine-id-12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotID := DetectDeviceID(filepath.Join(tmp, "missing"), mid)
	wantID := DeviceIDFromSeed([]byte("test-machine-id-12345"))
	if gotID != wantID {
		t.Fatalf("DetectDeviceID = %q, want %q", gotID, wantID)
	}

	hci0 := filepath.Join(tmp, "hci0")
	hci1 := filepath.Join(tmp, "hci1")
	_ = os.MkdirAll(hci0, 0o755)
	_ = os.MkdirAll(hci1, 0o755)
	_ = os.WriteFile(filepath.Join(hci0, "address"), []byte("00:00:00:00:00:00\n"), 0o644)
	_ = os.WriteFile(filepath.Join(hci1, "address"), []byte("aa:bb:cc:11:22:33\n"), 0o644)

	if gotMAC := DetectBluetoothMAC(tmp); gotMAC != "AA:BB:CC:11:22:33" {
		t.Fatalf("DetectBluetoothMAC = %q, want AA:BB:CC:11:22:33", gotMAC)
	}
}

func TestNormalizeDeviceName(t *testing.T) {
	cases := map[string]string{
		"my-laptop.local": "MY-LAPTOP",
		"workstation":     "WORKSTATION",
		"  .local ":       FallbackDeviceName,
		"":                FallbackDeviceName,
	}
	for in, want := range cases {
		if got := NormalizeDeviceName(in); got != want {
			t.Errorf("NormalizeDeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}
