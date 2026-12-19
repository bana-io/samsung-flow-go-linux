//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/bana-io/samsung-flow-go-linux/internal/daemon"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
)

func TestCLIStatusAgainstRunningDaemon(t *testing.T) {
	paths := store.PathsInRoot(t.TempDir())
	svc, err := daemon.New(daemon.Options{
		Paths: paths,
		Local: &identity.LocalIdentity{DeviceID: "ABCD9999", DeviceName: "TEST-LINUX", BluetoothMAC: "00:00:00:00:00:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = svc.Run(ctx, false) }()

	// Capture stdout for --json status check
	origStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	runErr := runCLI(svc.SocketPath(), true, []string{"status"})
	_ = w.Close()
	os.Stdout = origStdout

	if runErr != nil {
		t.Fatalf("runCLI status failed: %v", runErr)
	}
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	if !bytes.Contains(buf.Bytes(), []byte(`"ABCD9999"`)) {
		t.Fatalf("expected status JSON to include local DeviceID ABCD9999, got: %s", buf.String())
	}
}
