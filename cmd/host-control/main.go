package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"host-control/internal/config"
	"host-control/internal/journal"
	"host-control/internal/logstream"
	"host-control/internal/memory"
	"host-control/internal/power"
	"host-control/internal/registers"
	webserver "host-control/internal/web"
)

const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	var configPath, listenOverride, backendOverride, journalReader string
	flag.StringVar(&configPath, "config", "", "path to JSON configuration file")
	flag.StringVar(&listenOverride, "listen", "", "HTTP listen address override, for example 0.0.0.0:8080")
	flag.StringVar(&backendOverride, "memory-backend", "", "memory backend override: fake or devmem")
	flag.StringVar(&journalReader, "journal-reader", "journalctl", "journal reader: journalctl or fake")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if listenOverride != "" {
		cfg.HTTP.ListenAddress = listenOverride
	}
	if backendOverride != "" {
		cfg.Memory.Backend = backendOverride
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	regions, err := buildRegions(cfg)
	if err != nil {
		return err
	}
	mem, err := buildMemory(cfg, regions)
	if err != nil {
		return err
	}
	regSvc, err := registers.NewService(cfg.RegisterCatalog, mem)
	if err != nil {
		return err
	}
	sources := buildSources(cfg)
	broker := logstream.NewBroker(cfg.Logging.RecentLines, cfg.Logging.SubscriberBuffer, sources)
	var powerController power.Controller
	if cfg.SystemPower.Enabled {
		timeout, err := cfg.SystemPower.Timeout()
		if err != nil {
			return err
		}
		powerController = power.UnixController{SocketPath: cfg.SystemPower.HelperSocket, Timeout: timeout}
	}

	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()

	app, err := webserver.New(webserver.Options{
		AppContext:    appCtx,
		Logger:        logger,
		Logs:          broker,
		Memory:        mem,
		Registers:     regSvc,
		Power:         powerController,
		PowerEnabled:  cfg.SystemPower.Enabled,
		Regions:       regions,
		MaxDump:       cfg.Memory.MaxDump,
		MemoryBackend: cfg.Memory.Backend,
	})
	if err != nil {
		return err
	}

	reader, err := buildJournalReader(journalReader, cfg, logger)
	if err != nil {
		return err
	}
	supervisor := journal.NewSupervisor(reader, sources, func(entry journal.Entry) {
		broker.Publish(entry)
	}, logger)
	supervisor.Start(appCtx)

	srv := &http.Server{
		Addr:    cfg.HTTP.ListenAddress,
		Handler: app.Handler(),
		BaseContext: func(net.Listener) context.Context {
			return appCtx
		},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.HTTP.ListenAddress)
		err := srv.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	return runLifecycle(sigCh, errCh, srv, broker, cancelApp, supervisor.Wait, logger)
}

func runLifecycle(sigCh <-chan os.Signal, serverErr <-chan error, srv *http.Server, broker *logstream.Broker, cancelApp context.CancelFunc, waitBackground func(), logger *slog.Logger) error {
	select {
	case sig := <-sigCh:
		logger.Info("shutdown signal received", "signal", sig.String())
		return shutdownApplication(sigCh, serverErr, srv, broker, cancelApp, waitBackground, logger)
	case err := <-serverErr:
		if err != nil {
			cancelApp()
			broker.Close()
			waitBackground()
			return err
		}
		return nil
	}
}

func shutdownApplication(sigCh <-chan os.Signal, serverErr <-chan error, srv *http.Server, broker *logstream.Broker, cancelApp context.CancelFunc, waitBackground func(), logger *slog.Logger) error {
	forceCloseDone := make(chan struct{})
	go func() {
		select {
		case sig := <-sigCh:
			logger.Warn("forced shutdown signal received", "signal", sig.String())
			_ = srv.Close()
		case <-forceCloseDone:
		}
	}()

	logger.Info("stopping journal readers")
	cancelApp()
	broker.Close()
	logger.Info("stopping HTTP server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful HTTP shutdown timed out; closing server", "error", err)
		_ = srv.Close()
	}

	close(forceCloseDone)

	if err := <-serverErr; err != nil {
		return err
	}
	waitBackground()
	logger.Info("shutdown complete")
	return nil
}

func buildJournalReader(kind string, cfg config.Config, logger *slog.Logger) (journal.Reader, error) {
	switch kind {
	case "journalctl":
		return &journal.JournalctlReader{RecentLines: cfg.Logging.RecentLines, MaxEntryBytes: cfg.Logging.MaxEntryBytes, Logger: logger}, nil
	case "fake":
		return journal.FakeReader{Interval: 250 * time.Millisecond}, nil
	default:
		return nil, fmt.Errorf("unknown journal reader %q", kind)
	}
}

func buildSources(cfg config.Config) []logstream.Source {
	out := make([]logstream.Source, 0, len(cfg.Logging.Sources))
	for _, s := range cfg.Logging.Sources {
		out = append(out, logstream.Source{ID: s.ID, Name: s.Name, SystemdUnit: s.SystemdUnit, Enabled: s.Enabled})
	}
	return out
}

func buildRegions(cfg config.Config) ([]memory.Region, error) {
	regions := make([]memory.Region, 0, len(cfg.Memory.AllowedRegion))
	for _, r := range cfg.Memory.AllowedRegion {
		start, err := memory.ParseUint(r.Start)
		if err != nil {
			return nil, fmt.Errorf("region %s start: %w", r.ID, err)
		}
		length, err := memory.ParseUint(r.Length)
		if err != nil {
			return nil, fmt.Errorf("region %s length: %w", r.ID, err)
		}
		regions = append(regions, memory.Region{ID: r.ID, Name: r.Name, Start: start, Length: length, Readable: r.Readable, Writable: r.Writable})
	}
	return regions, nil
}

func buildMemory(cfg config.Config, regions []memory.Region) (memory.Accessor, error) {
	if cfg.Memory.Backend == "devmem" {
		return memory.NewDevMemAccessor(cfg.Memory.DevMemPath, regions)
	}
	return memory.NewFakeAccessor(regions), nil
}
