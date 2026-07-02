package power

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeExecutor struct {
	mu      sync.Mutex
	actions []string
}

func (f *fakeExecutor) Execute(ctx context.Context, action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, action)
	return nil
}

func TestSystemctlExecutorAllowsOnlyFixedCommands(t *testing.T) {
	ex := SystemctlExecutor{Path: "/usr/bin/systemctl"}
	path, args, err := ex.Command(ActionReboot)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/usr/bin/systemctl" || !reflect.DeepEqual(args, []string{"reboot"}) {
		t.Fatalf("command=%s %v", path, args)
	}
	path, args, err = ex.Command(ActionPowerOff)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/usr/bin/systemctl" || !reflect.DeepEqual(args, []string{"poweroff"}) {
		t.Fatalf("command=%s %v", path, args)
	}
	if _, _, err := ex.Command("bad;reboot"); err == nil {
		t.Fatal("arbitrary action accepted")
	}
}

func TestHelperProtocolAcceptsOneActionAndRejectsSecond(t *testing.T) {
	dir := tempShortDir(t)
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "p.sock")
	ex := &fakeExecutor{}
	srv := &HelperServer{SocketPath: socket, Delay: time.Millisecond, Executor: ex}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ctx) }()
	waitForSocket(t, socket)

	c := UnixController{SocketPath: socket, Timeout: time.Second}
	if err := c.Reboot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.PowerOff(context.Background()); !errors.Is(err, ErrInProgress) {
		t.Fatalf("err=%v want in progress", err)
	}
	time.Sleep(20 * time.Millisecond)
	ex.mu.Lock()
	got := append([]string(nil), ex.actions...)
	ex.mu.Unlock()
	if !reflect.DeepEqual(got, []string{ActionReboot}) {
		t.Fatalf("actions=%v", got)
	}
	cancel()
	<-errCh
}

func TestHelperRejectsBadProtocol(t *testing.T) {
	dir := tempShortDir(t)
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "p.sock")
	ex := &fakeExecutor{}
	srv := &HelperServer{SocketPath: socket, Delay: time.Hour, Executor: ex}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ctx) }()
	waitForSocket(t, socket)
	for _, req := range []string{
		`{"version":2,"action":"reboot"}` + "\n",
		`{"version":1,"action":"halt"}` + "\n",
		strings.Repeat("x", MaxMessageSize+1),
	} {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = conn.Write([]byte(req))
		var resp Response
		if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		if resp.Accepted {
			t.Fatalf("request accepted: %s", req)
		}
		_ = conn.Close()
	}
	cancel()
	<-errCh
}

func TestUnixControllerUnavailableTimeoutAndNoRetry(t *testing.T) {
	dir := tempShortDir(t)
	defer os.RemoveAll(dir)
	c := UnixController{SocketPath: filepath.Join(dir, "missing.sock"), Timeout: 50 * time.Millisecond}
	if err := c.Reboot(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err=%v want unavailable", err)
	}

	socket := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 2)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- struct{}{}
			time.Sleep(200 * time.Millisecond)
			_ = conn.Close()
		}
	}()
	c = UnixController{SocketPath: socket, Timeout: 30 * time.Millisecond}
	if err := c.PowerOff(context.Background()); err == nil {
		t.Fatal("timeout request succeeded")
	}
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("server did not receive first request")
	}
	select {
	case <-accepted:
		t.Fatal("client retried ambiguous request")
	case <-time.After(80 * time.Millisecond):
	}
}

func tempShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hcp-*")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func waitForSocket(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("socket %s not created", path)
}
