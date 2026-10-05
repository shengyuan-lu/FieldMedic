package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
)

type fakeCheck struct{ err error }

func (fakeCheck) Name() string { return "fake" }

func (f fakeCheck) Run(context.Context) (checks.Result, error) {
	return checks.Result{Summary: "fine", Data: map[string]any{"x": 1}}, f.err
}

func newTestAgent(cs ...checks.Check) *Agent {
	return &Agent{Every: time.Minute, Checks: cs, Events: events.NewLog(10, nil), Log: slog.New(slog.DiscardHandler)}
}

func TestTickRecordsEachCheck(t *testing.T) {
	a := newTestAgent(fakeCheck{}, fakeCheck{err: errors.New("boom")})
	if _, problems := a.Health(); len(problems) == 0 {
		t.Fatal("healthy before first tick")
	}
	a.Tick(context.Background())
	evs := a.Events.Since(0)
	if len(evs) != 2 || evs[0].Kind != events.Observe || evs[0].Data["check"] != "fake" || evs[0].Data["x"] != 1 || evs[1].Kind != events.Error {
		t.Fatalf("got %+v", evs)
	}
	if _, problems := a.Health(); len(problems) != 0 {
		t.Fatalf("unhealthy after tick: %v", problems)
	}
}

func TestUnhealthyWithoutHostFilesystem(t *testing.T) {
	a := newTestAgent()
	a.Tick(context.Background())
	mounted := t.TempDir()
	os.Mkdir(filepath.Join(mounted, "etc"), 0o755)
	for root, want := range map[string]string{
		mounted:                           "",
		t.TempDir():                       "host filesystem: nothing mounted at ",
		filepath.Join(mounted, "missing"): "host filesystem: open ",
	} {
		a.HostRoot = root
		_, problems := a.Health()
		if want == "" && len(problems) != 0 || want != "" && (len(problems) != 1 || !strings.HasPrefix(problems[0], want)) {
			t.Errorf("%s: problems %v, want %q", root, problems, want)
		}
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	newTestAgent().Run(ctx)
}

type pctCheck float64

func (pctCheck) Name() string { return "disk" }

func (p pctCheck) Run(context.Context) (checks.Result, error) {
	return checks.Result{Data: map[string]any{"used_pct": float64(p)}}, nil
}

func TestTickAlertsOnceWhenThresholdIsCrossed(t *testing.T) {
	a := newTestAgent(pctCheck(95))
	a.Tick(context.Background())
	evs := a.Events.Since(0)
	if len(evs) != 2 || evs[1].Kind != events.Alert || evs[1].Data["value"] != 95.0 {
		t.Fatalf("got %+v", evs)
	}
	a.Tick(context.Background())
	if evs := a.Events.Since(2); len(evs) != 1 || evs[0].Kind != events.Observe {
		t.Fatalf("second tick should only observe; got %+v", evs)
	}
}

func TestRecordCapitalizesSummary(t *testing.T) {
	a := newTestAgent()
	a.Record(events.Propose, "large log file", nil)
	if got := a.Events.Since(0)[0].Summary; got != "Large log file" {
		t.Fatalf("got %q", got)
	}
}

type panicCheck struct{}

func (panicCheck) Name() string { return "boom" }

func (panicCheck) Run(context.Context) (checks.Result, error) { panic("nil map") }

type slowCheck struct{ name string }

func (s slowCheck) Name() string { return s.name }

func (s slowCheck) Run(context.Context) (checks.Result, error) {
	time.Sleep(200 * time.Millisecond)
	return checks.Result{Summary: s.name, Data: map[string]any{}}, nil
}

func TestPanickingCheckBecomesError(t *testing.T) {
	a := newTestAgent(panicCheck{}, fakeCheck{})
	a.Tick(context.Background())
	evs := a.Events.Since(0)
	if len(evs) != 2 || evs[0].Kind != events.Error || !strings.Contains(evs[0].Summary, "panic: nil map") || evs[1].Kind != events.Observe {
		t.Fatalf("got %+v", evs)
	}
}

func TestChecksRunConcurrentlyAndRecordInOrder(t *testing.T) {
	a := newTestAgent(slowCheck{"a"}, slowCheck{"b"}, slowCheck{"c"})
	start := time.Now()
	a.Tick(context.Background())
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("tick took %v; checks ran one after another", d)
	}
	var got []string
	for _, e := range a.Events.Since(0) {
		got = append(got, e.Summary)
	}
	if strings.Join(got, "") != "ABC" { // Record capitalizes
		t.Fatalf("order %v", got)
	}
}

type flakyCheck struct{ errs []error }

func (*flakyCheck) Name() string { return "flaky" }

func (f *flakyCheck) Run(context.Context) (checks.Result, error) {
	err := f.errs[0]
	f.errs = f.errs[1:]
	return checks.Result{Summary: "fine", Data: map[string]any{}}, err
}

func TestCheckErrorsAreRecordedOncePerChange(t *testing.T) {
	down, other := errors.New("proxy down"), errors.New("timeout")
	a := newTestAgent(&flakyCheck{errs: []error{down, down, down, other, nil, nil}})
	for range 6 {
		a.Tick(context.Background())
	}
	var got []string
	for _, e := range a.Events.Since(0) {
		if e.Kind != events.Observe {
			got = append(got, string(e.Kind)+": "+e.Summary)
		}
	}
	want := []string{"error: Check flaky failed: proxy down", "error: Check flaky failed: timeout", "recover: Check flaky works again"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

// flakySink fails its appends while err is set.
type flakySink struct{ err error }

func (f *flakySink) Append(events.Event) error { return f.err }

func TestHeartbeatAtMostEveryMinuteWhileHealthy(t *testing.T) {
	var pings atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { pings.Add(1) }))
	defer srv.Close()
	sink := &flakySink{err: errors.New("disk full")}
	a := newTestAgent(fakeCheck{err: errors.New("boom")}) // each new error is stored
	a.Events = events.NewLog(10, sink)
	a.HeartbeatURL = srv.URL
	a.Tick(context.Background()) // the store failed: unhealthy, no ping
	time.Sleep(50 * time.Millisecond)
	if n := pings.Load(); n != 0 {
		t.Fatalf("pinged %d times while unhealthy", n)
	}
	sink.err = nil
	a.Checks = []checks.Check{fakeCheck{}} // "works again" is stored, clearing the failure
	for range 3 {
		a.Tick(context.Background())
	}
	deadline := time.Now().Add(5 * time.Second)
	for pings.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := pings.Load(); n != 1 {
		t.Fatalf("%d pings, want 1", n)
	}
}
