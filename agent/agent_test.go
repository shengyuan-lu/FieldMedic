package agent

import (
	"context"
	"errors"
	"log/slog"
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
	return &Agent{Every: time.Minute, Checks: cs, Events: events.NewLog(10), Log: slog.New(slog.DiscardHandler)}
}

func TestTickRecordsEachCheck(t *testing.T) {
	a := newTestAgent(fakeCheck{}, fakeCheck{err: errors.New("boom")})
	if ok, _ := a.Healthy(); ok {
		t.Fatal("healthy before first tick")
	}
	a.Tick(context.Background())
	evs := a.Events.Since(0)
	if len(evs) != 2 || evs[0].Kind != events.Observe || evs[0].Data["check"] != "fake" || evs[0].Data["x"] != 1 || evs[1].Kind != events.Error {
		t.Fatalf("got %+v", evs)
	}
	if ok, _ := a.Healthy(); !ok {
		t.Fatal("unhealthy after tick")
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

func TestTickAlertsOnThreshold(t *testing.T) {
	a := newTestAgent(pctCheck(95))
	a.Tick(context.Background())
	evs := a.Events.Since(0)
	if len(evs) != 2 || evs[1].Kind != events.Alert || evs[1].Data["value"] != 95.0 {
		t.Fatalf("got %+v", evs)
	}
}
