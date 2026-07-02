package logstream

import (
	"testing"
	"time"
)

func sources() []Source {
	return []Source{
		{ID: "mission", Name: "Mission", SystemdUnit: "mission.service", Enabled: true},
		{ID: "payload", Name: "Payload", SystemdUnit: "payload.service", Enabled: true},
	}
}

func TestRingEvictionAndSourceTagging(t *testing.T) {
	b := NewBroker(2, 2, sources())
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
	filtered, err := b.Recent("mission")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Message != "three" {
		t.Fatalf("filtered=%+v", filtered)
	}
}

func TestUnknownSourceFilterRejected(t *testing.T) {
	b := NewBroker(2, 2, sources())
	if _, err := b.Recent("unknown"); err == nil {
		t.Fatal("unknown source accepted")
	}
	if _, err := b.Subscribe("unknown"); err == nil {
		t.Fatal("unknown source subscription accepted")
	}
}

func TestSlowSubscriberDropsOldest(t *testing.T) {
	b := NewBroker(10, 1, sources())
	sub, err := b.Subscribe("")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	b.Publish(Entry{SourceID: "mission", Message: "one", Priority: 6})
	b.Publish(Entry{SourceID: "mission", Message: "two", Priority: 6})
	msg := <-sub.C
	if msg.Message != "two" {
		t.Fatalf("got %q want two", msg.Message)
	}
}

func TestBrokerCloseWakesSubscribersAndIsIdempotent(t *testing.T) {
	b := NewBroker(10, 1, sources())
	sub, err := b.Subscribe("")
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	b.Close()
	select {
	case <-sub.Done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("subscriber was not woken by broker close")
	}
	sub.Close()
	sub.Close()
	b.Publish(Entry{SourceID: "mission", Message: "after close"})
}
