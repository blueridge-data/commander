package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	"host-control/internal/logstream"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRunLifecycleSignalShutdownReturnsNil(t *testing.T) {
	appCtx, cancelApp := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	serverErr := make(chan error, 1)
	doneWait := make(chan struct{})
	broker := logstream.NewBroker(1, 1, nil)

	go func() {
		<-appCtx.Done()
		serverErr <- nil
	}()
	sigCh <- os.Interrupt

	errCh := make(chan error, 1)
	go func() {
		errCh <- runLifecycle(sigCh, serverErr, &http.Server{}, broker, cancelApp, func() {
			close(doneWait)
		}, testLogger())
	}()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("normal signal shutdown returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("signal shutdown did not complete")
	}
	select {
	case <-doneWait:
	default:
		t.Fatal("background wait was not called")
	}
}

func TestRunLifecycleUnexpectedServerFailureReturned(t *testing.T) {
	boom := errors.New("listen failed")
	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()
	sigCh := make(chan os.Signal)
	serverErr := make(chan error, 1)
	serverErr <- boom
	broker := logstream.NewBroker(1, 1, nil)
	waited := false

	err := runLifecycle(sigCh, serverErr, &http.Server{}, broker, cancelApp, func() {
		waited = true
	}, testLogger())
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v want %v", err, boom)
	}
	if !waited {
		t.Fatal("background wait was not called on unexpected failure")
	}
	if appCtx.Err() == nil {
		t.Fatal("application context was not canceled")
	}
}
