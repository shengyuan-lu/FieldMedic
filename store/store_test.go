package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "fm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var t0 = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

// add appends an event at t0+secs.
func add(t *testing.T, s *Store, id int, secs int, kind events.Kind, summary string, data map[string]any) {
	t.Helper()
	e := events.Event{ID: id, Time: t0.Add(time.Duration(secs) * time.Second), Kind: kind, Summary: summary, Data: data}
	if err := s.Append(e); err != nil {
		t.Fatal(err)
	}
}

func inc(id int, kv ...any) map[string]any {
	m := map[string]any{events.KeyIncident: id}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestAppendAndRead(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, events.Start, "started", nil)
	add(t, s, 2, 1, events.Detect, "disk full", inc(1, events.KeyCheck, "disk"))
	add(t, s, 3, 2, events.Tool, "list_processes", inc(1, "tool", "list_processes"))
	add(t, s, 4, 3, events.Alert, "cpu", nil)

	recent, err := s.Recent(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 || recent[0].ID != 3 || recent[1].ID != 4 || !recent[1].Time.Equal(t0.Add(3*time.Second)) {
		t.Fatalf("recent %+v", recent)
	}
	evs, err := s.Incident(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].Kind != events.Detect || evs[0].Data[events.KeyCheck] != "disk" || evs[1].Data["tool"] != "list_processes" {
		t.Fatalf("incident %+v", evs)
	}
	if err := s.Append(events.Event{ID: 4, Time: t0, Kind: events.Alert}); err == nil {
		t.Fatal("duplicate id accepted")
	}
}

func TestIncidentsAndStats(t *testing.T) {
	s := open(t)
	// 1: repaired in 12s after one rejection.
	add(t, s, 1, 0, events.Detect, "disk", inc(1, events.KeyCheck, "disk"))
	add(t, s, 2, 1, events.Reject, "blocked", inc(1))
	add(t, s, 3, 2, events.Propose, "log filled the disk", inc(1, events.KeyInputTokens, 1000, events.KeyOutputTokens, 50))
	add(t, s, 4, 3, events.Execute, "ran", inc(1))
	add(t, s, 5, 12, events.Verify, "repaired", inc(1, "seconds", 12.0))
	// 2: escalated.
	add(t, s, 6, 20, events.Detect, "cpu", inc(2, events.KeyCheck, "cpu"))
	add(t, s, 7, 21, events.Propose, "dnf refresh", inc(2, events.KeyInputTokens, 500, events.KeyOutputTokens, 20))
	add(t, s, 8, 22, events.Escalate, "operator", inc(2))
	// 3: cleared on its own. 4: still open.
	add(t, s, 9, 30, events.Detect, "memory", inc(3, events.KeyCheck, "memory"))
	add(t, s, 10, 31, events.Resolve, "cleared", inc(3))
	add(t, s, 11, 40, events.Detect, "load", inc(4, events.KeyCheck, "load"))
	add(t, s, 12, 41, events.Alert, "unrelated", nil)

	list, err := s.Incidents(10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 || list[0].ID != 4 || list[3].ID != 1 {
		t.Fatalf("order %+v", list)
	}
	want := map[int]Status{1: StatusRepaired, 2: StatusEscalated, 3: StatusResolved, 4: StatusOpen}
	for _, i := range list {
		if i.Status != want[i.ID] {
			t.Errorf("incident %d: %s, want %s", i.ID, i.Status, want[i.ID])
		}
	}
	one := list[3]
	if one.Check != "disk" || one.Diagnosis != "log filled the disk" || one.Attempts != 1 || one.Tokens != 1050 ||
		one.Seconds == nil || *one.Seconds != 12 || !one.End.Equal(t0.Add(12*time.Second)) {
		t.Fatalf("incident 1 %+v", one)
	}
	if page, _ := s.Incidents(2, 2); len(page) != 2 || page[0].ID != 2 {
		t.Fatalf("page %+v", page)
	}

	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Incidents != 4 || st.Repaired != 1 || st.Escalated != 1 || st.Resolved != 1 || st.Open != 1 ||
		st.Rejected != 1 || st.ModelCalls != 2 || st.Tokens != 1570 || st.MedianSeconds == nil || *st.MedianSeconds != 12 {
		t.Fatalf("stats %+v", st)
	}
}

func TestEmptyStats(t *testing.T) {
	st, err := open(t).Stats()
	if err != nil || st.Incidents != 0 || st.MedianSeconds != nil {
		t.Fatalf("%+v, %v", st, err)
	}
}

func TestPrune(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, events.Alert, "old", nil)
	add(t, s, 2, 3600, events.Alert, "new", nil)
	n, err := s.Prune(t0.Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if evs, _ := s.Recent(10); len(evs) != 1 || evs[0].Summary != "new" {
		t.Fatalf("left %+v", evs)
	}
}

func TestImport(t *testing.T) {
	s := open(t)
	jsonl := `{"id":50,"time":"2026-10-03T12:00:00Z","kind":"detect","summary":"disk","data":{"incident":1,"check":"disk"}}
{"id":51,"time":"2026-10-03T12:00:01Z","kind":"observe","summary":"reading"}
{"id":52,"time":"2026-10-03T12:00:02Z","kind":"verify","summary":"fixed","data":{"incident":1,"seconds":2}}
`
	n, err := s.Import(strings.NewReader(jsonl))
	if err != nil || n != 2 {
		t.Fatalf("imported %d, %v", n, err)
	}
	evs, _ := s.Incident(1)
	if len(evs) != 2 || evs[0].ID != 1 || evs[1].ID != 2 || evs[1].Kind != events.Verify {
		t.Fatalf("got %+v", evs)
	}
	if _, err := s.Import(strings.NewReader(jsonl)); err == nil {
		t.Fatal("import into a non-empty store")
	}
	if _, err := open(t).Import(strings.NewReader("{broken")); err == nil {
		t.Fatal("want error for a malformed line")
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fm.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	add(t, s, 1, 0, events.Alert, "kept", nil)
	s.Close()
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if evs, _ := s.Recent(5); len(evs) != 1 || evs[0].Summary != "kept" {
		t.Fatalf("got %+v", evs)
	}
}
