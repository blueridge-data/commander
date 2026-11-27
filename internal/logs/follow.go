package logs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// RestartDelay is how long Run waits before starting a failed follower again.
const RestartDelay = 2 * time.Second

// Follower reads one source until ctx is canceled or the read fails.
type Follower interface {
	Follow(ctx context.Context, source Source, publish func(Entry)) error
}

// Run follows each enabled source until ctx is canceled.
// A follower that stops for any other reason is started again after backoff.
func Run(ctx context.Context, follower Follower, sources []Source, publish func(Entry), backoff time.Duration, logger *slog.Logger) {
	if backoff <= 0 {
		backoff = RestartDelay
	}
	if logger == nil {
		logger = slog.Default()
	}
	var wg sync.WaitGroup
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		wg.Add(1)
		go func(source Source) {
			defer wg.Done()
			runSource(ctx, follower, source, publish, backoff, logger)
		}(source)
	}
	wg.Wait()
}

func runSource(ctx context.Context, follower Follower, source Source, publish func(Entry), backoff time.Duration, logger *slog.Logger) {
	for {
		err := follower.Follow(ctx, source, publish)
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		if err != nil {
			logger.Error("journal follower stopped", "source", source.ID, "unit", source.SystemdUnit, "error", err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Journalctl follows one unit with a read-only journalctl process.
type Journalctl struct {
	RecentLines   int
	MaxEntryBytes int
	Logger        *slog.Logger
}

// Follow runs journalctl --follow for one unit.
func (j Journalctl) Follow(ctx context.Context, source Source, publish func(Entry)) error {
	lines := j.RecentLines
	if lines <= 0 {
		lines = 500
	}
	maxEntry := j.MaxEntryBytes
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
		return fmt.Errorf("journalctl stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("journalctl stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start journalctl: %w", err)
	}

	// stderr is drained so a chatty journalctl cannot fill the pipe and stall.
	scanErr := make(chan error, 1)
	go func() { scanErr <- readJournal(stdout, source, maxEntry, publish) }()
	go logStderr(stderr, j.Logger, source)

	err = <-scanErr
	if err != nil && ctx.Err() == nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if waitErr != nil {
		return fmt.Errorf("journalctl exited: %w", waitErr)
	}
	return nil
}

func readJournal(rd io.Reader, source Source, maxEntry int, publish func(Entry)) error {
	scanner := lineScanner(rd, maxEntry)
	for scanner.Scan() {
		line := bytes.TrimRight(scanner.Bytes(), "\r")
		if len(line) == 0 {
			continue
		}
		publish(ParseEntry(line, source))
	}
	if errors.Is(scanner.Err(), bufio.ErrTooLong) {
		return fmt.Errorf("journal entry exceeds maximum size")
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read journalctl stdout: %w", err)
	}
	return nil
}

func logStderr(rd io.Reader, logger *slog.Logger, source Source) {
	if logger == nil {
		logger = slog.Default()
	}
	scanner := lineScanner(rd, 1024*1024)
	for scanner.Scan() {
		logger.Warn("journalctl stderr", "source", source.ID, "line", scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		// Keep reading so a bad stderr line cannot fill the pipe and stall journalctl.
		logger.Warn("journalctl stderr read stopped", "source", source.ID, "error", err)
		_, _ = io.Copy(io.Discard, rd)
	}
}

func lineScanner(rd io.Reader, maxEntry int) *bufio.Scanner {
	if maxEntry <= 0 {
		maxEntry = 1024 * 1024
	}
	initial := 64 * 1024
	if initial > maxEntry {
		initial = maxEntry
	}
	scanner := bufio.NewScanner(rd)
	scanner.Buffer(make([]byte, 0, initial), maxEntry)
	return scanner
}

// Fake emits deterministic lines for local development and tests.
type Fake struct {
	Interval time.Duration
}

// Follow emits one line immediately, then one line per interval, until ctx is canceled.
func (f Fake) Follow(ctx context.Context, source Source, publish func(Entry)) error {
	interval := f.Interval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		publish(Entry{
			SourceID:   source.ID,
			SourceName: source.Name,
			Unit:       source.SystemdUnit,
			Timestamp:  time.Now().UTC(),
			Priority:   6,
			Identifier: "fake-journal",
			Message:    "my fake journal entry (updated)",
		})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
