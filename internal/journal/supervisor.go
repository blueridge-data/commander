package journal

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Supervisor runs one reader per enabled source and restarts failed readers.
type Supervisor struct {
	reader  Reader
	sources []Source
	publish func(Entry)
	logger  *slog.Logger
	backoff time.Duration
	wg      sync.WaitGroup
}

// NewSupervisor creates a journal reader supervisor.
func NewSupervisor(reader Reader, sources []Source, publish func(Entry), logger *slog.Logger) *Supervisor {
	if logger == nil {
		logger = slog.Default()
	}
	return &Supervisor{reader: reader, sources: sources, publish: publish, logger: logger, backoff: 2 * time.Second}
}

// SetBackoff changes the bounded retry delay, primarily for tests.
func (s *Supervisor) SetBackoff(d time.Duration) {
	s.backoff = d
}

// Start launches one loop per enabled source.
func (s *Supervisor) Start(ctx context.Context) {
	for _, source := range s.sources {
		if !source.Enabled {
			continue
		}
		src := source
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runSource(ctx, src)
		}()
	}
}

// Wait waits for all source loops to exit.
func (s *Supervisor) Wait() {
	s.wg.Wait()
}

func (s *Supervisor) runSource(ctx context.Context, source Source) {
	for {
		err := s.reader.Run(ctx, source, s.publish)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return
		}
		if err != nil {
			s.logger.Error("journal reader failed", "source", source.ID, "unit", source.SystemdUnit, "error", err)
		}
		timer := time.NewTimer(s.backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// FakeReader emits deterministic entries for development and tests.
type FakeReader struct {
	Interval time.Duration
}

// Run emits fake read-only journal entries until canceled.
func (f FakeReader) Run(ctx context.Context, source Source, publish func(Entry)) error {
	interval := f.Interval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for i := 0; ; i++ {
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
