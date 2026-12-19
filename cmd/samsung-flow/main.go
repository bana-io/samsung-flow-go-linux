//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/ipc"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/ui"
)

const Version = "0.1.0"

func main() {
	var (
		stateDir    = flag.String("state-dir", "", "Override state/config/runtime root directory")
		socketPath  = flag.String("socket", "", "Override samsung-flowd Unix socket path")
		noAutostart = flag.Bool("no-autostart", false, "Do not automatically start samsung-flowd if not running")
		jsonOut     = flag.Bool("json", false, "Format CLI output as JSON")
		showVersion = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("samsung-flow %s\n", Version)
		return
	}

	paths := store.DefaultPaths()
	if *stateDir != "" {
		paths = store.PathsInRoot(*stateDir)
	}
	if *socketPath != "" {
		paths.SocketPath = *socketPath
	}

	if !*noAutostart {
		if err := ensureDaemonRunning(paths.SocketPath, *stateDir); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not auto-start samsung-flowd: %v\n", err)
		}
	}

	args := flag.Args()
	if len(args) > 0 {
		if err := runCLI(paths.SocketPath, *jsonOut, args); err != nil {
			fmt.Fprintf(os.Stderr, "samsung-flow: %v\n", err)
			os.Exit(1)
		}
		return
	}

	os.Exit(ui.Run(paths.SocketPath))
}

func runCLI(socketPath string, asJSON bool, args []string) error {
	cli, err := ipc.Dial(socketPath)
	if err != nil {
		return fmt.Errorf("cannot connect to samsung-flowd (%s): %w", socketPath, err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch args[0] {
	case "status":
		var st ipc.DaemonState
		if err := cli.Call(ctx, ipc.MethodStatus, nil, &st); err != nil {
			return err
		}
		if asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		fmt.Printf("State:      %s\n", st.State)
		if st.ActiveDevice != nil {
			fmt.Printf("Device:     %s (%s) via %s\n", st.ActiveDevice.DisplayName(), st.ActiveDevice.DeviceID, st.Transport)
		}
		fmt.Printf("Clipboard:  %v\n", st.IsClipboardOn)
		fmt.Printf("Local PC:   %s (ID %s)\n", st.Local.DeviceName, st.Local.DeviceID)
		fmt.Printf("Paired:     %d device(s)\n", len(st.Settings.PairedDevices))
		return nil

	case "connect":
		devID := ""
		if len(args) > 1 {
			devID = args[1]
		}
		var st ipc.DaemonState
		if err := cli.Call(ctx, ipc.MethodConnect, ipc.ConnectParams{DeviceID: devID}, &st); err != nil {
			return err
		}
		fmt.Printf("Connected to %s\n", st.ActiveDevice.DisplayName())
		return nil

	case "disconnect":
		return cli.Call(ctx, ipc.MethodDisconnect, nil, nil)

	case "share":
		if len(args) < 2 {
			return errors.New("usage: samsung-flow share <file|folder|url|text> [...]")
		}
		var existingPaths []string
		allPathsExist := true
		for _, item := range args[1:] {
			if _, sErr := os.Stat(item); sErr == nil {
				abs, _ := filepath.Abs(item)
				existingPaths = append(existingPaths, abs)
			} else {
				allPathsExist = false
			}
		}
		if allPathsExist && len(existingPaths) > 0 {
			var rec store.NotificationRecord
			if err := cli.Call(ctx, ipc.MethodSendFiles, ipc.SendFilesParams{Paths: existingPaths}, &rec); err != nil {
				return err
			}
			fmt.Printf("Queued %d item(s) for transfer (%s)\n", rec.Count, rec.Title)
			return nil
		}
		text := strings.Join(args[1:], " ")
		var rec store.NotificationRecord
		if err := cli.Call(ctx, ipc.MethodSendText, ipc.SendTextParams{Text: text}, &rec); err != nil {
			return err
		}
		fmt.Printf("Shared %s\n", rec.UniqueID)
		return nil

	default:
		return fmt.Errorf("unknown subcommand %q (expected: status, connect, disconnect, share)", args[0])
	}
}

func ensureDaemonRunning(socketPath, stateDir string) error {
	if c, err := net.DialTimeout("unix", socketPath, 300*time.Millisecond); err == nil {
		_ = c.Close()
		return nil
	}

	daemonBin := findDaemonBinary()
	if daemonBin == "" {
		return errors.New("samsung-flowd binary not found alongside samsung-flow or in PATH")
	}

	var cmdArgs []string
	if stateDir != "" {
		cmdArgs = append(cmdArgs, "--state-dir", stateDir)
	}
	cmdArgs = append(cmdArgs, "--socket", socketPath)

	cmd := exec.Command(daemonBin, cmdArgs...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", socketPath, 200*time.Millisecond); err == nil {
			_ = c.Close()
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return errors.New("timed out waiting for samsung-flowd socket")
}

func findDaemonBinary() string {
	if self, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(self), "samsung-flowd")
		if st, sErr := os.Stat(sibling); sErr == nil && !st.IsDir() {
			return sibling
		}
	}
	if p, err := exec.LookPath("samsung-flowd"); err == nil {
		return p
	}
	return ""
}
