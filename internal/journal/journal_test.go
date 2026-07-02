package journal

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"host-control/internal/logstream"
)

func testSource() Source {
	return Source{ID: "mission", Name: "Mission Process", SystemdUnit: "mission-process.service", Enabled: true}
}

func TestParseNormalJournaldJSON(t *testing.T) {
	entry := ParseEntry([]byte(`{"MESSAGE":"hello","PRIORITY":"4","_PID":"123","_COMM":"mission","_EXE":"/opt/mission/bin/mission","_SYSTEMD_UNIT":"mission-process.service","SYSLOG_IDENTIFIER":"mission-process","__REALTIME_TIMESTAMP":"1700000000123456"}`), testSource())
	if entry.SourceID != "mission" || entry.SourceName != "Mission Process" || entry.Unit != "mission-process.service" {
		t.Fatalf("bad source fields: %+v", entry)
	}
	if entry.Message != "hello" || entry.Priority != 4 || entry.PriorityLabel != "" || entry.ProcessID != "123" || entry.Identifier != "mission-process" {
		t.Fatalf("bad parsed fields: %+v", entry)
	}
	if entry.Timestamp != time.Unix(1700000000, 123456000).UTC() {
		t.Fatalf("timestamp=%s", entry.Timestamp)
	}
}

func TestParseMissingAndInvalidFields(t *testing.T) {
	entry := ParseEntry([]byte(`{"MESSAGE":["binary"],"PRIORITY":"bad","__REALTIME_TIMESTAMP":"bad"}`), testSource())
	if entry.Priority != -1 {
		t.Fatalf("priority=%d", entry.Priority)
	}
	if entry.Message != `["binary"]` {
		t.Fatalf("message=%q", entry.Message)
	}
	if entry.Unit != "mission-process.service" {
		t.Fatalf("unit=%q", entry.Unit)
	}
}

func TestOversizedJournalEntry(t *testing.T) {
	err := readEntries(context.Background(), strings.NewReader("123456789\n"), testSource(), 4, func(Entry) {})
	if err == nil {
		t.Fatal("oversized entry accepted")
	}
}

func TestReaderCancellation(t *testing.T) {
	reader := FakeReader{Interval: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	var count atomic.Int64
	go func() {
		for count.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	err := reader.Run(ctx, testSource(), func(Entry) { count.Add(1) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

type failingReader struct {
	count atomic.Int64
}

func (f *failingReader) Run(ctx context.Context, source Source, publish func(Entry)) error {
	f.count.Add(1)
	if f.count.Load() >= 2 {
		<-ctx.Done()
		return ctx.Err()
	}
	return errors.New("temporary journalctl failure")
}

func TestSupervisorRestartBackoff(t *testing.T) {
	fr := &failingReader{}
	ctx, cancel := context.WithCancel(context.Background())
	s := NewSupervisor(fr, []Source{testSource()}, func(Entry) {}, nil)
	s.SetBackoff(time.Millisecond)
	s.Start(ctx)
	for i := 0; i < 100 && fr.count.Load() < 2; i++ {
		time.Sleep(time.Millisecond)
	}
	cancel()
	s.Wait()
	if fr.count.Load() < 2 {
		t.Fatalf("reader was not restarted, count=%d", fr.count.Load())
	}
}

func TestPriorityLabel(t *testing.T) {
	if logstream.PriorityLabel(3) != "error" || logstream.PriorityLabel(99) != "unknown" {
		t.Fatal("bad priority labels")
	}
}
