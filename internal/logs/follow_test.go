package logs

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestReadJournalLineAndOversizedEntry(t *testing.T) {
	var got []Entry
	err := readJournal(strings.NewReader("{\"MESSAGE\":\"hi\"}\n\n"), testSource(), 1024, func(entry Entry) {
		got = append(got, entry)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Message != "hi" || got[0].SourceID != "mission" {
		t.Fatalf("got %+v", got)
	}

	err = readJournal(strings.NewReader("123456789\n"), testSource(), 4, func(Entry) {})
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("err=%v", err)
	}
}

func TestFakeFollowerStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var count atomic.Int64
	go func() {
		for count.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	err := Fake{Interval: time.Millisecond}.Follow(ctx, testSource(), func(Entry) { count.Add(1) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

type failingFollower struct {
	count atomic.Int64
}

func (f *failingFollower) Follow(ctx context.Context, source Source, publish func(Entry)) error {
	f.count.Add(1)
	if f.count.Load() >= 2 {
		<-ctx.Done()
		return ctx.Err()
	}
	return errors.New("temporary journalctl failure")
}

func TestRunRestartsUntilCancel(t *testing.T) {
	follower := &failingFollower{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 100 && follower.count.Load() < 2; i++ {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	Run(ctx, follower, []Source{testSource()}, func(Entry) {}, time.Millisecond, nil)
	if follower.count.Load() < 2 {
		t.Fatalf("follower was not restarted, count=%d", follower.count.Load())
	}
}

func TestRunSkipsDisabledSources(t *testing.T) {
	follower := &failingFollower{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	disabled := testSource()
	disabled.Enabled = false
	Run(ctx, follower, []Source{disabled}, func(Entry) {}, time.Millisecond, nil)
	if follower.count.Load() != 0 {
		t.Fatalf("disabled source was followed: %d", follower.count.Load())
	}
}

func TestPriorityLabel(t *testing.T) {
	if PriorityLabel(3) != "error" || PriorityLabel(99) != "unknown" {
		t.Fatal("bad priority labels")
	}
}
