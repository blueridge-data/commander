// Package logs follows journald and keeps a bounded history for the HTTP API
// and live Server-Sent Events.
//
// One follower runs per enabled source and publishes into a Buffer. The buffer
// remembers a fixed number of recent lines and gives each browser a short
// queue. A slow browser drops its oldest queued lines. Followers and other
// browsers do not wait on it.
//
// Close wakes every browser by closing Done. Per-browser queues are ordinary
// slices, not channels that get closed, so publish cannot race with cleanup.
package logs

import (
	"errors"
	"sync"
	"time"
)

// Entry is one normalized log line.
type Entry struct {
	ID            uint64    `json:"id"`
	SourceID      string    `json:"source_id"`
	SourceName    string    `json:"source_name"`
	Unit          string    `json:"unit"`
	Timestamp     time.Time `json:"timestamp"`
	Priority      int       `json:"priority"`
	PriorityLabel string    `json:"priority_label"`
	ProcessID     string    `json:"process_id,omitempty"`
	Identifier    string    `json:"identifier,omitempty"`
	Message       string    `json:"message"`
}

// Source is one configured journald unit.
type Source struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	SystemdUnit string `json:"systemd_unit"`
	Enabled     bool   `json:"enabled"`
}

// Buffer is the in-memory log history and the live browser queues.
type Buffer struct {
	mu        sync.Mutex
	history   []Entry
	oldest    int
	count     int
	nextID    uint64
	queueSize int
	subs      map[uint64]*Subscription
	nextSub   uint64
	sources   []Source
	byID      map[string]Source
	closed    bool
	done      chan struct{}
}

// Subscription is one browser's live queue.
type Subscription struct {
	// Ready is signaled when Take will return at least one new line.
	// Signals are coalesced: one wake can cover many lines.
	Ready <-chan struct{}
	// Done is closed when the buffer shuts down.
	Done <-chan struct{}

	buf      *Buffer
	id       uint64
	sourceID string
	ready    chan struct{}
	pending  []Entry
	once     sync.Once
}

// NewBuffer creates an empty buffer. maxLines is the history kept for
// /logs/recent. queueSize is how many unseen lines each browser may hold.
func NewBuffer(maxLines, queueSize int, sources []Source) *Buffer {
	if maxLines < 1 {
		maxLines = 1
	}
	if queueSize < 1 {
		queueSize = 1
	}
	copied := make([]Source, len(sources))
	byID := make(map[string]Source, len(sources))
	for i, src := range sources {
		copied[i] = src
		byID[src.ID] = src
	}
	return &Buffer{
		history:   make([]Entry, maxLines),
		queueSize: queueSize,
		subs:      make(map[uint64]*Subscription),
		sources:   copied,
		byID:      byID,
		done:      make(chan struct{}),
	}
}

// Sources returns the configured sources in config order.
func (b *Buffer) Sources() []Source {
	out := make([]Source, len(b.sources))
	copy(out, b.sources)
	return out
}

// Recent returns the retained history, optionally filtered by source id.
func (b *Buffer) Recent(sourceID string) ([]Entry, error) {
	if err := b.checkSource(sourceID); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Entry, 0, b.count)
	for i := 0; i < b.count; i++ {
		entry := b.history[(b.oldest+i)%len(b.history)]
		if sourceID == "" || entry.SourceID == sourceID {
			out = append(out, entry)
		}
	}
	return out, nil
}

// Publish stores one line and queues it for matching browsers.
func (b *Buffer) Publish(entry Entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.nextID++
	entry.ID = b.nextID
	if entry.PriorityLabel == "" {
		entry.PriorityLabel = PriorityLabel(entry.Priority)
	}
	b.remember(entry)
	for _, sub := range b.subs {
		if sub.sourceID != "" && sub.sourceID != entry.SourceID {
			continue
		}
		sub.pending = append(sub.pending, entry)
		if extra := len(sub.pending) - b.queueSize; extra > 0 {
			// Copy into a new slice. Reslicing the tail would keep the dropped
			// lines alive and let the backing array grow without bound.
			kept := make([]Entry, b.queueSize)
			copy(kept, sub.pending[extra:])
			sub.pending = kept
		}
		select {
		case sub.ready <- struct{}{}:
		default:
		}
	}
}

// Subscribe registers a browser. An empty sourceID receives every source.
// The subscription does not replay history; history is served by Recent.
func (b *Buffer) Subscribe(sourceID string) (*Subscription, error) {
	if err := b.checkSource(sourceID); err != nil {
		return nil, err
	}
	ready := make(chan struct{}, 1)
	sub := &Subscription{
		Ready:    ready,
		Done:     b.done,
		buf:      b,
		sourceID: sourceID,
		ready:    ready,
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return sub, nil
	}
	b.nextSub++
	sub.id = b.nextSub
	b.subs[sub.id] = sub
	return sub, nil
}

// Take returns the lines queued since the last take.
func (s *Subscription) Take() []Entry {
	if s == nil || s.buf == nil {
		return nil
	}
	s.buf.mu.Lock()
	defer s.buf.mu.Unlock()
	out := s.pending
	s.pending = nil
	return out
}

// Close drops this browser's queue. It is safe to call more than once.
func (s *Subscription) Close() {
	if s == nil || s.buf == nil {
		return
	}
	s.once.Do(func() {
		s.buf.mu.Lock()
		delete(s.buf.subs, s.id)
		s.buf.mu.Unlock()
	})
}

// Close wakes every subscriber and ignores later publishes. It is safe to call
// more than once.
func (b *Buffer) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	b.subs = map[uint64]*Subscription{}
	close(b.done)
}

func (b *Buffer) checkSource(sourceID string) error {
	if sourceID == "" {
		return nil
	}
	if _, ok := b.byID[sourceID]; !ok {
		return errors.New("unknown source")
	}
	return nil
}

func (b *Buffer) remember(entry Entry) {
	if b.count < len(b.history) {
		b.history[(b.oldest+b.count)%len(b.history)] = entry
		b.count++
		return
	}
	b.history[b.oldest] = entry
	b.oldest = (b.oldest + 1) % len(b.history)
}

// PriorityLabel returns the syslog name for a priority.
func PriorityLabel(priority int) string {
	switch priority {
	case 0:
		return "emergency"
	case 1:
		return "alert"
	case 2:
		return "critical"
	case 3:
		return "error"
	case 4:
		return "warning"
	case 5:
		return "notice"
	case 6:
		return "informational"
	case 7:
		return "debug"
	default:
		return "unknown"
	}
}
