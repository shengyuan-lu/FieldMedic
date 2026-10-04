package events

import (
	"errors"
	"slices"
	"testing"
)

func TestSinceAndCap(t *testing.T) {
	l := NewLog(2, nil)
	for range 3 {
		l.Add(Observe, "", nil)
	}
	if got := l.Since(0); len(got) != 2 || got[0].ID != 2 {
		t.Fatalf("got %+v", got)
	}
	if got := l.Since(3); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestReadingsDontEvictDecisions(t *testing.T) {
	l := NewLog(2, nil)
	l.Add(Detect, "", nil) // 1
	l.Add(Observe, "", nil)
	l.Add(Propose, "", nil) // 3
	l.Add(Observe, "", nil)
	l.Add(Observe, "", nil) // 5
	var ids []int
	for _, e := range l.Since(0) {
		ids = append(ids, e.ID)
	}
	if !slices.Equal(ids, []int{1, 3, 4, 5}) {
		t.Fatalf("got %v", ids)
	}
	if got := l.Since(3); len(got) != 2 || got[0].ID != 4 {
		t.Fatalf("got %+v", got)
	}
}

type memSink struct {
	evs []Event
	err error
}

func (m *memSink) Append(e Event) error {
	m.evs = append(m.evs, e)
	return m.err
}

func TestSinkGetsDecisionsOnly(t *testing.T) {
	sink := &memSink{}
	l := NewLog(1, sink)
	l.Add(Alert, "disk full", map[string]any{KeyCheck: "disk"})
	l.Add(Observe, "ok", nil)
	if len(sink.evs) != 1 || sink.evs[0].Kind != Alert || sink.evs[0].ID != 1 || sink.evs[0].Data[KeyCheck] != "disk" {
		t.Fatalf("sink got %+v", sink.evs)
	}
	if l.Err() != nil {
		t.Fatal(l.Err())
	}
}

func TestSinkErrorIsReportedUntilAWriteSucceeds(t *testing.T) {
	sink := &memSink{err: errors.New("disk full")}
	l := NewLog(1, sink)
	l.Add(Alert, "", nil)
	if l.Err() == nil {
		t.Fatal("want sink error")
	}
	sink.err = nil
	l.Add(Alert, "", nil)
	if l.Err() != nil {
		t.Fatal("error should clear after a good write")
	}
}

func TestSeedKeepsIDs(t *testing.T) {
	l := NewLog(2, nil)
	if l.LastID() != 0 {
		t.Fatal("empty log has a last ID")
	}
	l.Seed([]Event{{ID: 4, Kind: Detect}, {ID: 9, Kind: Verify}, {ID: 7, Kind: Alert}, {ID: 12, Kind: Escalate}})
	l.Add(Alert, "new", nil)
	evs := l.Since(0)
	if len(evs) != 2 || evs[0].ID != 12 || evs[1].ID != 13 || l.LastID() != 13 {
		t.Fatalf("got %+v", evs)
	}
}
