package events

import (
	"bytes"
	"encoding/json"
	"errors"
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
	if l.Err() != nil {
		t.Fatal(l.Err())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestAuditErrorIsReported(t *testing.T) {
	l := NewLog(1, failWriter{})
	l.Add(Observe, "", nil)
	if l.Err() == nil {
		t.Fatal("want audit error")
	}
}
