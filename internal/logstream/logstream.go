package logstream

import (
	"errors"
	"sync"
	"time"
)

// Entry is one normalized log event retained and streamed by host-control.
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

// Source is a configured log source exposed to browsers.
type Source struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	SystemdUnit string `json:"systemd_unit"`
	Enabled     bool   `json:"enabled"`
}

// Broker stores recent logs and publishes new entries to subscribers.
type Broker struct {
	mu          sync.RWMutex
	nextID      uint64
	buf         []Entry
	start       int
	count       int
	subscribers map[uint64]subscriber
	nextSubID   uint64
	queueSize   int
	sources     map[string]Source
	closed      bool
	done        chan struct{}
}

type subscriber struct {
	ch       chan Entry
	sourceID string
}

// Subscription is one broker subscriber.
type Subscription struct {
	C      <-chan Entry
	Done   <-chan struct{}
	broker *Broker
	id     uint64
	once   sync.Once
}

// Close removes this subscription. It does not close C; broker shutdown uses
// Done so publishers never race with per-request cleanup.
func (s *Subscription) Close() {
	if s == nil || s.broker == nil {
		return
	}
	s.once.Do(func() {
		s.broker.unsubscribe(s.id)
	})
}

// NewBroker creates a bounded log broker. Slow subscribers drop their oldest
// queued entries so journal readers and other subscribers never block.
func NewBroker(maxLines, queueSize int, sources []Source) *Broker {
	if maxLines <= 0 {
		maxLines = 1
	}
	if queueSize <= 0 {
		queueSize = 1
	}
	sourceMap := make(map[string]Source, len(sources))
	for _, s := range sources {
		sourceMap[s.ID] = s
	}
	return &Broker{
		buf:         make([]Entry, maxLines),
		subscribers: make(map[uint64]subscriber),
		queueSize:   queueSize,
		sources:     sourceMap,
		done:        make(chan struct{}),
	}
}

// Sources returns configured log sources.
func (b *Broker) Sources() []Source {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Source, 0, len(b.sources))
	for _, s := range b.sources {
		out = append(out, s)
	}
	return out
}

// ValidateSourceFilter rejects unknown configured source IDs.
func (b *Broker) ValidateSourceFilter(sourceID string) error {
	if sourceID == "" {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if _, ok := b.sources[sourceID]; !ok {
		return errors.New("unknown source")
	}
	return nil
}

// Publish records and fan-outs an entry.
func (b *Broker) Publish(entry Entry) Entry {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return entry
	}
	b.nextID++
	entry.ID = b.nextID
	if entry.PriorityLabel == "" {
		entry.PriorityLabel = PriorityLabel(entry.Priority)
	}
	if b.count < len(b.buf) {
		b.buf[(b.start+b.count)%len(b.buf)] = entry
		b.count++
	} else {
		b.buf[b.start] = entry
		b.start = (b.start + 1) % len(b.buf)
	}
	subs := make([]subscriber, 0, len(b.subscribers))
	for _, sub := range b.subscribers {
		if sub.sourceID == "" || sub.sourceID == entry.SourceID {
			subs = append(subs, sub)
		}
	}
	b.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.ch <- entry:
		default:
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- entry:
			default:
			}
		}
	}
	return entry
}

// Recent returns a snapshot of retained entries, optionally filtered by source.
func (b *Broker) Recent(sourceID string) ([]Entry, error) {
	if err := b.ValidateSourceFilter(sourceID); err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Entry, 0, b.count)
	for i := 0; i < b.count; i++ {
		entry := b.buf[(b.start+i)%len(b.buf)]
		if sourceID == "" || entry.SourceID == sourceID {
			out = append(out, entry)
		}
	}
	return out, nil
}

// Subscribe registers a subscriber until ctx is canceled.
func (b *Broker) Subscribe(sourceID string) (*Subscription, error) {
	if err := b.ValidateSourceFilter(sourceID); err != nil {
		return nil, err
	}
	ch := make(chan Entry, b.queueSize)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return &Subscription{C: ch, Done: b.done}, nil
	}
	b.nextSubID++
	id := b.nextSubID
	b.subscribers[id] = subscriber{ch: ch, sourceID: sourceID}
	b.mu.Unlock()
	return &Subscription{C: ch, Done: b.done, broker: b, id: id}, nil
}

func (b *Broker) unsubscribe(id uint64) {
	b.mu.Lock()
	delete(b.subscribers, id)
	b.mu.Unlock()
}

// Close wakes all subscribers and prevents future publications or subscriptions.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.subscribers = make(map[uint64]subscriber)
	close(b.done)
	b.mu.Unlock()
}

// PriorityLabel returns a syslog priority label.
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
