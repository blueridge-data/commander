package logs

import (
	"testing"
	"time"
)

func testSources() []Source {
	return []Source{
		{ID: "mission", Name: "Mission", SystemdUnit: "mission.service", Enabled: true},
		{ID: "payload", Name: "Payload", SystemdUnit: "payload.service", Enabled: true},
	}
}

func TestHistoryEvictionAndSourceFilter(t *testing.T) {
	b := NewBuffer(2, 2, testSources())
	b.Publish(Entry{SourceID: "mission", SourceName: "Mission", Timestamp: time.Unix(1, 0), Priority: 6, Message: "one"})
	b.Publish(Entry{SourceID: "payload", SourceName: "Payload", Timestamp: time.Unix(2, 0), Priority: 4, Message: "two"})
	b.Publish(Entry{SourceID: "mission", SourceName: "Mission", Timestamp: time.Unix(3, 0), Priority: 3, Message: "three"})

	got, err := b.Recent("")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Message != "two" || got[1].Message != "three" || got[1].SourceID != "mission" {
		t.Fatalf("recent=%+v", got)
	}
	if got[1].PriorityLabel != "error" || got[1].ID == 0 {
		t.Fatalf("publish did not fill id and priority: %+v", got[1])
	}

	filtered, err := b.Recent("mission")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Message != "three" {
		t.Fatalf("filtered=%+v", filtered)
	}
}

func TestUnknownSourceRejected(t *testing.T) {
	b := NewBuffer(2, 2, testSources())
	if _, err := b.Recent("unknown"); err == nil {
		t.Fatal("unknown source accepted")
	}
	if _, err := b.Subscribe("unknown"); err == nil {
		t.Fatal("unknown source subscription accepted")
	}
}

func TestSourcesKeepConfigOrder(t *testing.T) {
	got := NewBuffer(1, 1, testSources()).Sources()
	if len(got) != 2 || got[0].ID != "mission" || got[1].ID != "payload" {
		t.Fatalf("sources=%+v", got)
	}
}

func TestSlowSubscriberDropsOldest(t *testing.T) {
	b := NewBuffer(10, 1, testSources())
	sub, err := b.Subscribe("")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	b.Publish(Entry{SourceID: "mission", Message: "one", Priority: 6})
	b.Publish(Entry{SourceID: "mission", Message: "two", Priority: 6})
	got := sub.Take()
	if len(got) != 1 || got[0].Message != "two" {
		t.Fatalf("got %+v", got)
	}
}

func TestSubscribeFiltersSource(t *testing.T) {
	b := NewBuffer(10, 4, testSources())
	sub, err := b.Subscribe("payload")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	b.Publish(Entry{SourceID: "mission", Message: "no", Priority: 6})
	b.Publish(Entry{SourceID: "payload", Message: "yes", Priority: 6})
	got := sub.Take()
	if len(got) != 1 || got[0].Message != "yes" {
		t.Fatalf("got %+v", got)
	}
}

func TestCloseWakesSubscribersAndIsIdempotent(t *testing.T) {
	b := NewBuffer(10, 1, testSources())
	sub, err := b.Subscribe("")
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	b.Close()
	select {
	case <-sub.Done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("subscriber was not woken by buffer close")
	}
	sub.Close()
	sub.Close()
	b.Publish(Entry{SourceID: "mission", Message: "after close"})
	if got := sub.Take(); len(got) != 0 {
		t.Fatalf("publish after close queued %+v", got)
	}
}
