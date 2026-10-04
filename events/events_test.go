package events

import (
	"bytes"
	"encoding/json"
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

func TestAuditLog(t *testing.T) {
	var buf bytes.Buffer
	l := NewLog(1, &buf)
	l.Add(Alert, "disk full", map[string]any{"check": "disk"})
	l.Add(Observe, "ok", nil)

	dec := json.NewDecoder(&buf)
	var first Event
	if err := dec.Decode(&first); err != nil || first.Kind != Alert || first.Data["check"] != "disk" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	if dec.More() {
		t.Fatal("readings shouldn't reach the audit log")
	}
	if l.Err() != nil {
		t.Fatal(l.Err())
	}
}

func TestLoadReplaysDecisions(t *testing.T) {
	var buf bytes.Buffer
	old := NewLog(10, &buf)
	old.Add(Detect, "disk full", map[string]any{"incident": 1})
	old.Add(Verify, "repaired", map[string]any{"incident": 1})

	l := NewLog(10, nil)
	if err := l.Load(&buf); err != nil {
		t.Fatal(err)
	}
	l.Add(Alert, "new", nil)
	evs := l.Since(0)
	if len(evs) != 3 || evs[0].Kind != Detect || evs[0].Data["incident"] != 1.0 || evs[2].ID != 3 {
		t.Fatalf("got %+v", evs)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestAuditErrorIsReported(t *testing.T) {
	l := NewLog(1, failWriter{})
	l.Add(Alert, "", nil)
	if l.Err() == nil {
		t.Fatal("want audit error")
	}
}
