package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"host-control/internal/power"
)

func main() {
	var socketPath, socketGroup, systemctlPath string
	var delay time.Duration
	flag.StringVar(&socketPath, "socket", "/run/host-control/power.sock", "Unix socket path")
	flag.StringVar(&socketGroup, "socket-group", "host-control", "group owner for the Unix socket")
	flag.StringVar(&systemctlPath, "systemctl", "/usr/bin/systemctl", "absolute systemctl path")
	flag.DurationVar(&delay, "delay", 750*time.Millisecond, "delay before invoking systemctl after accepting request")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &power.HelperServer{
		SocketPath:  socketPath,
		SocketGroup: socketGroup,
		Delay:       delay,
		Executor:    power.SystemctlExecutor{Path: systemctlPath},
		Logger:      logger,
	}
	if err := srv.Serve(ctx); err != nil {
		logger.Error("power helper failed", "error", err)
		os.Exit(1)
	}
}
