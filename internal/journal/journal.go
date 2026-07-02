package journal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"time"

	"host-control/internal/logstream"
)

// Source identifies one configured journald source.
type Source = logstream.Source

// Entry is a normalized journald entry.
type Entry = logstream.Entry

// Reader follows a source and publishes normalized entries.
type Reader interface {
	Run(ctx context.Context, source Source, publish func(Entry)) error
}

// JournalctlReader reads journald using journalctl in read-only follow mode.
type JournalctlReader struct {
	RecentLines   int
	MaxEntryBytes int
	Logger        *slog.Logger
}

// Run starts journalctl for one configured source.
func (r *JournalctlReader) Run(ctx context.Context, source Source, publish func(Entry)) error {
	lines := r.RecentLines
	if lines <= 0 {
		lines = 500
	}
	maxEntry := r.MaxEntryBytes
	if maxEntry <= 0 {
		maxEntry = 1024 * 1024
	}
	cmd := exec.CommandContext(ctx, "journalctl",
		"--unit="+source.SystemdUnit,
		"--lines="+strconv.Itoa(lines),
		"--follow",
		"--output=json",
		"--no-pager",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("journalctl stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("journalctl stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start journalctl: %w", err)
	}
	stdoutErr := make(chan error, 1)
	stderrErr := make(chan error, 1)
	go func() {
		stdoutErr <- readEntries(ctx, stdout, source, maxEntry, publish)
	}()
	go func() {
		stderrErr <- drainStderr(stderr, r.Logger, source)
	}()
	readErr := <-stdoutErr
	if readErr != nil && ctx.Err() == nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	stderrReadErr := <-stderrErr
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ctx.Err()
	}
	if readErr != nil {
		return readErr
	}
	if stderrReadErr != nil {
		return fmt.Errorf("read journalctl stderr: %w", stderrReadErr)
	}
	if waitErr != nil {
		return fmt.Errorf("journalctl exited: %w", waitErr)
	}
	return nil
}

func readEntries(ctx context.Context, rd io.Reader, source Source, maxEntry int, publish func(Entry)) error {
	br := bufio.NewReaderSize(rd, 64*1024)
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(part) > 0 {
			if len(line)+len(part) > maxEntry {
				return fmt.Errorf("journal entry exceeds maximum size")
			}
			line = append(line, part...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read journalctl stdout: %w", err)
		}
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				publish(ParseEntry(trimmed, source))
			}
			line = line[:0]
		}
		if errors.Is(err, io.EOF) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func drainStderr(rd io.Reader, logger *slog.Logger, source Source) error {
	if logger == nil {
		logger = slog.Default()
	}
	scanner := bufio.NewScanner(rd)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	for scanner.Scan() {
		logger.Warn("journalctl stderr", "source", source.ID, "line", scanner.Text())
	}
	return scanner.Err()
}

// ParseEntry defensively parses one journald JSON object.
func ParseEntry(line []byte, source Source) Entry {
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return Entry{SourceID: source.ID, SourceName: source.Name, Unit: source.SystemdUnit, Timestamp: time.Now().UTC(), Priority: -1, Message: "malformed journald JSON entry"}
	}
	priority, ok := parseInt(raw["PRIORITY"])
	if !ok {
		priority = -1
	}
	ts := time.Now().UTC()
	if micros, ok := parseInt64(raw["__REALTIME_TIMESTAMP"]); ok {
		ts = time.Unix(0, micros*1000).UTC()
	}
	return Entry{
		SourceID:   source.ID,
		SourceName: source.Name,
		Unit:       firstString(raw["_SYSTEMD_UNIT"], source.SystemdUnit),
		Timestamp:  ts,
		Priority:   priority,
		ProcessID:  firstString(raw["_PID"], ""),
		Identifier: firstString(raw["SYSLOG_IDENTIFIER"], firstString(raw["_COMM"], "")),
		Message:    messageString(raw["MESSAGE"]),
	}
}

func messageString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[unsupported journal message]"
	}
	return string(b)
}

func firstString(v any, fallback string) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case json.Number:
		return x.String()
	default:
		return fallback
	}
}

func parseInt(v any) (int, bool) {
	n, ok := parseInt64(v)
	return int(n), ok
}

func parseInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}
