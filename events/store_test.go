package events

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
func add(t *testing.T, s *Store, id int, secs int, kind Kind, summary string, data map[string]any) {
	t.Helper()
	e := Event{ID: id, Time: t0.Add(time.Duration(secs) * time.Second), Kind: kind, Summary: summary, Data: data}
	if err := s.Append(e); err != nil {
		t.Fatal(err)
	}
}

func inc(id int, kv ...any) map[string]any {
	m := map[string]any{KeyIncident: id}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestAppendAndRead(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Start, "started", nil)
	add(t, s, 2, 1, Detect, "disk full", inc(1, KeyCheck, "disk"))
	add(t, s, 3, 2, Tool, "list_processes", inc(1, "tool", "list_processes"))
	add(t, s, 4, 3, Alert, "cpu", nil)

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
	if len(evs) != 2 || evs[0].Kind != Detect || evs[0].Data[KeyCheck] != "disk" || evs[1].Data["tool"] != "list_processes" {
		t.Fatalf("incident %+v", evs)
	}
	if err := s.Append(Event{ID: 4, Time: t0, Kind: Alert}); err == nil {
		t.Fatal("duplicate id accepted")
	}
}

func TestIncidentsAndStats(t *testing.T) {
	s := open(t)
	// 1: repaired in 12s after one rejection.
	add(t, s, 1, 0, Detect, "disk", inc(1, KeyCheck, "disk", KeyVersion, "new"))
	add(t, s, 2, 1, Reject, "blocked", inc(1))
	add(t, s, 3, 2, Propose, "log filled the disk", inc(1, KeyInputTokens, 1000, KeyOutputTokens, 50))
	add(t, s, 4, 3, Execute, "ran", inc(1, KeyCommand, "rm /var/log/big.log"))
	add(t, s, 5, 12, Verify, "repaired", inc(1, "seconds", 12.0))
	// 2: escalated.
	add(t, s, 6, 20, Detect, "cpu", inc(2, KeyCheck, "cpu", KeyVersion, "old"))
	add(t, s, 7, 21, Propose, "dnf refresh", inc(2, KeyInputTokens, 500, KeyOutputTokens, 20))
	add(t, s, 8, 22, Escalate, "operator", inc(2))
	// 3: cleared on its own. 4: still open.
	add(t, s, 9, 30, Detect, "memory", inc(3, KeyCheck, "memory"))
	add(t, s, 10, 31, Resolve, "cleared", inc(3))
	add(t, s, 11, 40, Detect, "load", inc(4, KeyCheck, "load"))
	add(t, s, 12, 41, Alert, "unrelated", nil)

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
	if one.Check != "disk" || one.Diagnosis != "log filled the disk" || one.Attempts != 1 || one.Rejected != 1 || one.Version != "new" || one.Tokens != 1050 || one.Command != "rm /var/log/big.log" || list[2].Command != "" ||
		one.Seconds == nil || *one.Seconds != 12 || !one.End.Equal(t0.Add(12*time.Second)) {
		t.Fatalf("incident 1 %+v", one)
	}
	if page, _ := s.Incidents(2, 2); len(page) != 2 || page[0].ID != 2 {
		t.Fatalf("page %+v", page)
	}

	st, err := s.Stats("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Incidents != 4 || st.Repaired != 1 || st.Escalated != 1 || st.Resolved != 1 || st.Open != 1 ||
		st.Rejected != 1 || st.Decisions != 2 || st.Tokens != 1570 || st.MedianSeconds == nil || *st.MedianSeconds != 12 {
		t.Fatalf("stats %+v", st)
	}
}

// TestStatusAfterOperatorRetry keeps the history list in step with the dashboard's
// incident page (web/static/incidents.js), which follows events in order.
func TestStatusAfterOperatorRetry(t *testing.T) {
	retry := func(id int) map[string]any { return inc(id, KeyAction, "retry") }
	s := open(t)
	// 1: escalated, cleared on its own: still escalated, nobody retried.
	add(t, s, 1, 0, Detect, "cpu", inc(1))
	add(t, s, 2, 1, Escalate, "operator", inc(1))
	add(t, s, 3, 2, Resolve, "cleared", inc(1))
	// 2: escalated, retried, cleared on its own.
	add(t, s, 4, 10, Detect, "cpu", inc(2))
	add(t, s, 5, 11, Escalate, "operator", inc(2))
	add(t, s, 6, 12, Operator, "retry", retry(2))
	add(t, s, 7, 13, Resolve, "cleared", inc(2))
	// 3: escalated, retried, still being worked on.
	add(t, s, 8, 20, Detect, "cpu", inc(3))
	add(t, s, 9, 21, Escalate, "operator", inc(3))
	add(t, s, 10, 22, Operator, "retry", retry(3))
	// 4: escalated, retried, fixed.
	add(t, s, 11, 30, Detect, "cpu", inc(4))
	add(t, s, 12, 31, Escalate, "operator", inc(4))
	add(t, s, 13, 32, Operator, "retry", retry(4))
	add(t, s, 14, 33, Verify, "repaired", inc(4, KeySeconds, 3.0))
	// 5: escalated, retried, escalated again.
	add(t, s, 15, 40, Detect, "cpu", inc(5))
	add(t, s, 16, 41, Escalate, "operator", inc(5))
	add(t, s, 17, 42, Operator, "retry", retry(5))
	add(t, s, 18, 43, Escalate, "operator", inc(5))
	// 6: escalated and acknowledged, which changes nothing.
	add(t, s, 19, 50, Detect, "cpu", inc(6))
	add(t, s, 20, 51, Escalate, "operator", inc(6))
	add(t, s, 21, 52, Operator, "ack", inc(6, KeyAction, "ack"))

	list, err := s.Incidents(10, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]Status{1: StatusEscalated, 2: StatusResolved, 3: StatusOpen, 4: StatusRepaired, 5: StatusEscalated, 6: StatusEscalated}
	for _, i := range list {
		if i.Status != want[i.ID] {
			t.Errorf("incident %d: %s, want %s", i.ID, i.Status, want[i.ID])
		}
	}
}

func TestStatsForOneVersion(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Detect, "disk", inc(1, KeyCheck, "disk", KeyVersion, "new"))
	add(t, s, 2, 1, Reject, "blocked", inc(1, KeyVersion, "new"))
	add(t, s, 3, 5, Verify, "repaired", inc(1, "seconds", 5.0, KeyVersion, "new"))
	add(t, s, 4, 10, Detect, "cpu", inc(2, KeyCheck, "cpu", KeyVersion, "old"))
	add(t, s, 5, 11, Reject, "blocked", inc(2, KeyVersion, "old"))
	add(t, s, 6, 12, Escalate, "operator", inc(2, KeyVersion, "old"))
	st, err := s.Stats("new")
	if err != nil || st.Incidents != 1 || st.Repaired != 1 || st.Escalated != 0 || st.Rejected != 1 {
		t.Fatalf("%+v, %v", st, err)
	}
	if st, _ := s.Stats("missing"); st.Incidents != 0 {
		t.Fatalf("unknown version: %+v", st)
	}
}

func TestEmptyStats(t *testing.T) {
	st, err := open(t).Stats("")
	if err != nil || st.Incidents != 0 || st.MedianSeconds != nil {
		t.Fatalf("%+v, %v", st, err)
	}
}

func TestPrune(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Alert, "old", nil)
	add(t, s, 2, 1, Detect, "old incident", inc(1))
	add(t, s, 3, 2, Detect, "spans the cutoff", inc(2))
	add(t, s, 4, 3600, Verify, "spans the cutoff", inc(2))
	add(t, s, 5, 3600, Alert, "new", nil)
	n, err := s.Prune(t0.Add(time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	evs, _ := s.Recent(10)
	var left []int
	for _, e := range evs {
		left = append(left, e.ID)
	}
	if !slices.Equal(left, []int{3, 4, 5}) {
		t.Fatalf("left %v", left)
	}
	if n, err := s.Prune(t0.Add(time.Minute)); err != nil || n != 0 {
		t.Fatalf("pruned again: %d, %v", n, err)
	}
}

func TestPruneShrinksTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fm.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	big := map[string]any{"output": strings.Repeat("x", 4000)}
	for i := 1; i <= 500; i++ {
		add(t, s, i, 0, Tool, "probe", big)
	}
	s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	before := fileSize(t, path)
	if _, err := s.Prune(t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after := fileSize(t, path) + fileSize(t, path+"-wal"); after > before/4 {
		t.Fatalf("database and log are %d bytes after pruning, %d before", after, before)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fm.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	add(t, s, 1, 0, Alert, "kept", nil)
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

func TestLastIncident(t *testing.T) {
	s := open(t)
	if n, err := s.LastIncident(); err != nil || n != 0 {
		t.Fatalf("empty store: %d, %v", n, err)
	}
	add(t, s, 1, 0, Detect, "disk", inc(7))
	add(t, s, 2, 1, Detect, "cpu", inc(3))
	add(t, s, 3, 2, Alert, "load", nil)
	if n, err := s.LastIncident(); err != nil || n != 7 {
		t.Fatalf("got %d, %v", n, err)
	}
}

func TestStatsReviewsAndCost(t *testing.T) {
	s := open(t)
	const fast, strong = "openai/gpt-oss-20b", "openai/gpt-oss-120b"
	add(t, s, 1, 0, Detect, "cpu", inc(1, KeyCheck, "cpu", KeyVersion, "v2"))
	add(t, s, 2, 1, Review, "second opinion", inc(1, KeyModel, fast, KeyInputTokens, 1_000_000, KeyOutputTokens, 0))
	add(t, s, 3, 2, Propose, "renice the build", inc(1, KeyModel, strong, KeyInputTokens, 0, KeyOutputTokens, 1_000_000))
	add(t, s, 4, 10, Detect, "disk", inc(2, KeyCheck, "disk", KeyVersion, "v1"))
	add(t, s, 5, 11, Propose, "truncate", inc(2, KeyModel, strong, KeyInputTokens, 1_000_000, KeyOutputTokens, 0))

	st, err := s.Stats("")
	if err != nil || st.Reviews != 1 || st.Cost == nil || math.Abs(*st.Cost-1.0) > 1e-9 { // 0.10 + 0.75 + 0.15
		t.Fatalf("all: %+v, %v", st, err)
	}
	if st, _ := s.Stats("v1"); st.Reviews != 0 || st.Cost == nil || math.Abs(*st.Cost-0.15) > 1e-9 {
		t.Fatalf("v1: %+v", st)
	}
	add(t, s, 6, 12, Propose, "mystery", inc(2, KeyModel, "mystery", KeyInputTokens, 5))
	if st, _ := s.Stats(""); st.Cost != nil {
		t.Fatalf("priced a model with no price: %v", *st.Cost)
	}
}

func TestUnfinished(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Detect, "open", inc(1, KeyCheck, "cpu"))
	add(t, s, 2, 1, Detect, "escalated", inc(2))
	add(t, s, 3, 2, Escalate, "operator", inc(2))
	add(t, s, 4, 3, Detect, "escalated, then cleared", inc(3))
	add(t, s, 5, 4, Escalate, "operator", inc(3))
	add(t, s, 6, 5, Resolve, "cleared", inc(3))
	add(t, s, 7, 6, Detect, "repaired", inc(4))
	add(t, s, 8, 7, Verify, "fixed", inc(4))
	add(t, s, 9, 8, Detect, "cleared", inc(5))
	add(t, s, 10, 9, Resolve, "cleared", inc(5))
	add(t, s, 11, 10, Detect, "retried", inc(6))
	add(t, s, 12, 11, Escalate, "operator", inc(6))
	add(t, s, 13, 12, Operator, "retry", inc(6, KeyAction, "retry"))
	list, err := s.Unfinished()
	var ids []int
	for _, i := range list {
		ids = append(ids, i.ID)
	}
	if err != nil || !slices.Equal(ids, []int{6, 2, 1}) {
		t.Fatalf("unfinished %v, %v", ids, err)
	}
}

func TestPruneKeepsTheLatestIncident(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Detect, "old", inc(41))
	add(t, s, 2, 1, Detect, "older still the latest", inc(42))
	if _, err := s.Prune(t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.LastIncident(); err != nil || n != 42 {
		t.Fatalf("last incident %d, %v: numbering would start over", n, err)
	}
}

func TestClosedByARestart(t *testing.T) {
	s := open(t)
	add(t, s, 1, 0, Detect, "cpu", inc(1, KeyCheck, "cpu"))
	add(t, s, 2, 1, Resolve, "Closed when FieldMedic restarted", inc(1, KeyRestart, true))
	add(t, s, 3, 2, Detect, "disk", inc(2, KeyCheck, "disk"))
	add(t, s, 4, 3, Resolve, "Back under the limit", inc(2))
	list, _ := s.Incidents(10, 0)
	if list[0].Status != StatusResolved || list[1].Status != StatusClosed {
		t.Fatalf("statuses %s, %s", list[1].Status, list[0].Status)
	}
	if st, _ := s.Stats(""); st.Closed != 1 || st.Resolved != 1 {
		t.Fatalf("stats %+v", st)
	}
	if left, _ := s.Unfinished(); len(left) != 0 {
		t.Fatalf("a closed incident is finished: %+v", left)
	}
}
