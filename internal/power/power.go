package power

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ActionReboot   = "reboot"
	ActionPowerOff = "poweroff"
	Version        = 1
	MaxMessageSize = 1024
)

var (
	ErrDisabled      = errors.New("power controls disabled")
	ErrInProgress    = errors.New("power action in progress")
	ErrUnavailable   = errors.New("power helper unavailable")
	ErrRequestFailed = errors.New("power request failed")
)

// Controller requests host-level power operations.
type Controller interface {
	Reboot(ctx context.Context) error
	PowerOff(ctx context.Context) error
}

// UnixController talks to host-control-power over a Unix-domain socket.
type UnixController struct {
	SocketPath string
	Timeout    time.Duration
}

// Reboot requests host reboot.
func (c UnixController) Reboot(ctx context.Context) error {
	return c.request(ctx, ActionReboot)
}

// PowerOff requests host poweroff.
func (c UnixController) PowerOff(ctx context.Context) error {
	return c.request(ctx, ActionPowerOff)
}

func (c UnixController) request(ctx context.Context, action string) error {
	if action != ActionReboot && action != ActionPowerOff {
		return fmt.Errorf("%w: invalid action", ErrRequestFailed)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	deadline := time.Now().Add(timeout)
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(Request{Version: Version, Action: action}); err != nil {
		return fmt.Errorf("%w: write request: %v", ErrRequestFailed, err)
	}
	var resp Response
	dec := json.NewDecoder(io.LimitReader(conn, MaxMessageSize))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		return fmt.Errorf("%w: decode response: %v", ErrRequestFailed, err)
	}
	if resp.Version != Version {
		return fmt.Errorf("%w: unsupported response version", ErrRequestFailed)
	}
	if !resp.Accepted {
		if resp.Code == "power_action_in_progress" {
			return ErrInProgress
		}
		return fmt.Errorf("%w: %s", ErrRequestFailed, resp.Message)
	}
	return nil
}

// Request is the helper wire request.
type Request struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
}

// Response is the helper wire response.
type Response struct {
	Version  int    `json:"version"`
	Accepted bool   `json:"accepted"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
}

// Executor runs the fixed systemctl operation.
type Executor interface {
	Execute(ctx context.Context, action string) error
}

// SystemctlExecutor executes fixed absolute systemctl commands.
type SystemctlExecutor struct {
	Path string
}

// Execute invokes /usr/bin/systemctl reboot or poweroff.
func (e SystemctlExecutor) Execute(ctx context.Context, action string) error {
	path, args, err := e.Command(action)
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, path, args...).Run()
}

// Command returns the fixed command form for an action.
func (e SystemctlExecutor) Command(action string) (string, []string, error) {
	if e.Path == "" || !filepath.IsAbs(e.Path) {
		return "", nil, errors.New("systemctl path must be absolute")
	}
	var arg string
	switch action {
	case ActionReboot:
		arg = "reboot"
	case ActionPowerOff:
		arg = "poweroff"
	default:
		return "", nil, fmt.Errorf("unsupported action %q", action)
	}
	return e.Path, []string{arg}, nil
}

// HelperServer serves the privileged Unix-socket protocol.
type HelperServer struct {
	SocketPath  string
	SocketGroup string
	Delay       time.Duration
	Executor    Executor
	Logger      *slog.Logger
	listener    net.Listener
	pending     atomic.Bool
}

// Serve listens on the configured Unix socket until ctx is canceled.
func (s *HelperServer) Serve(ctx context.Context) error {
	if s.Logger == nil {
		s.Logger = slog.Default()
	}
	if s.Delay <= 0 {
		s.Delay = 750 * time.Millisecond
	}
	if s.Executor == nil {
		return errors.New("executor is required")
	}
	if !filepath.IsAbs(s.SocketPath) {
		return errors.New("socket path must be absolute")
	}
	socketDir := filepath.Dir(s.SocketPath)
	if err := os.MkdirAll(socketDir, 0750); err != nil {
		return err
	}
	_ = os.Remove(s.SocketPath)
	ln, err := net.Listen("unix", s.SocketPath)
	if err != nil {
		return err
	}
	s.listener = ln
	defer ln.Close()
	defer os.Remove(s.SocketPath)
	if err := os.Chmod(s.SocketPath, 0660); err != nil {
		return err
	}
	if s.SocketGroup != "" {
		g, err := user.LookupGroup(s.SocketGroup)
		if err != nil {
			return err
		}
		gid, err := strconv.Atoi(g.Gid)
		if err != nil {
			return err
		}
		if err := os.Chown(s.SocketPath, 0, gid); err != nil {
			return err
		}
		_ = os.Chown(socketDir, 0, gid)
		_ = os.Chmod(socketDir, 0750)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *HelperServer) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var req Request
	dec := json.NewDecoder(io.LimitReader(conn, MaxMessageSize))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeHelperResponse(conn, Response{Version: Version, Accepted: false, Code: "bad_request", Message: "malformed request"})
		return
	}
	if extra, _ := io.ReadAll(dec.Buffered()); strings.TrimSpace(string(extra)) != "" {
		writeHelperResponse(conn, Response{Version: Version, Accepted: false, Code: "bad_request", Message: "exactly one request is allowed"})
		return
	}
	if req.Version != Version {
		writeHelperResponse(conn, Response{Version: Version, Accepted: false, Code: "bad_version", Message: "unsupported version"})
		return
	}
	if req.Action != ActionReboot && req.Action != ActionPowerOff {
		writeHelperResponse(conn, Response{Version: Version, Accepted: false, Code: "bad_action", Message: "unsupported action"})
		return
	}
	if !s.pending.CompareAndSwap(false, true) {
		writeHelperResponse(conn, Response{Version: Version, Accepted: false, Code: "power_action_in_progress", Message: "power action already pending"})
		return
	}
	s.Logger.Info("host power action accepted", "action", req.Action)
	writeHelperResponse(conn, Response{Version: Version, Accepted: true})
	go func(action string) {
		time.Sleep(s.Delay)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Executor.Execute(ctx, action); err != nil {
			s.Logger.Error("host power action failed", "action", action, "error", err)
		}
	}(req.Action)
}

func writeHelperResponse(w io.Writer, resp Response) {
	_ = json.NewEncoder(w).Encode(resp)
}

// FakeController records requests for tests.
type FakeController struct {
	mu      sync.Mutex
	Actions []string
	Err     error
}

func (f *FakeController) Reboot(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Actions = append(f.Actions, ActionReboot)
	return f.Err
}

func (f *FakeController) PowerOff(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Actions = append(f.Actions, ActionPowerOff)
	return f.Err
}
