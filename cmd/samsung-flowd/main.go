package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/bana-io/samsung-flow-go-linux/internal/daemon"
	"github.com/bana-io/samsung-flow-go-linux/internal/ipc"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
)

const Version = "0.1.0"

func main() {
	var (
		stateDir    = flag.String("state-dir", "", "Override state/config/runtime root directory")
		socketPath  = flag.String("socket", "", "Override Unix domain socket path")
		autoConnect = flag.Bool("auto-connect", true, "Automatically connect to last paired device on startup")
		showVersion = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("samsung-flowd %s\n", Version)
		return
	}

	paths := store.DefaultPaths()
	if *stateDir != "" {
		paths = store.PathsInRoot(*stateDir)
	}
	if *socketPath != "" {
		paths.SocketPath = *socketPath
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	svc, err := daemon.New(daemon.Options{
		Paths:  paths,
		Logger: logger,
	})
	if err != nil {
		if errors.Is(err, ipc.ErrDaemonAlreadyRunning) {
			logger.Info("samsung-flowd is already running", "socket", paths.SocketPath)
			return
		}
		logger.Error("failed to initialize samsung-flowd", "err", err)
		os.Exit(1)
	}
	defer svc.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("samsung-flowd listening", "socket", svc.SocketPath(), "version", Version)
	if err := svc.Run(ctx, *autoConnect); err != nil {
		logger.Error("samsung-flowd exited with error", "err", err)
		os.Exit(1)
	}
}
