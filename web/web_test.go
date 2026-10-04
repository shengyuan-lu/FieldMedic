package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/harness"
	"github.com/shengyuan-lu/fieldmedic/metrics"
	"github.com/shengyuan-lu/fieldmedic/repair"
)

type fakeFaults struct{ started []string }

func (f *fakeFaults) List(context.Context) ([]faults.Status, error) {
	return []faults.Status{{Name: "cpu"}}, nil
}
func (f *fakeFaults) Start(_ context.Context, name string) error {
	f.started = append(f.started, name)
	return nil
}
func (f *fakeFaults) Stop(context.Context, string) error { return nil }

func setup(t *testing.T) (*agent.Agent, *fakeFaults, Client) {
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, nil), Metrics: metrics.New(), Log: slog.New(slog.DiscardHandler)}
	fc := &fakeFaults{}
	srv := httptest.NewServer(Handler(a, fc))
	t.Cleanup(srv.Close)
	return a, fc, Client{BaseURL: srv.URL}
}

func TestHealth(t *testing.T) {
	a, _, c := setup(t)
	ctx := context.Background()
	if _, err := c.Health(ctx); err == nil {
		t.Fatal("healthy before first tick")
	}
	a.Tick(ctx)
	h, err := c.Health(ctx)
	if err != nil || h.Status != "ok" || h.Version != "test" {
		t.Fatalf("h=%+v err=%v", h, err)
	}
}

func TestInjectRecordsEvent(t *testing.T) {
	a, fc, c := setup(t)
	if err := c.Inject(context.Background(), "cpu"); err != nil {
		t.Fatal(err)
	}
	evs := a.Events.Since(0)
	if len(fc.started) != 1 || len(evs) != 1 || evs[0].Kind != events.Inject {
		t.Fatalf("started=%v events=%+v", fc.started, evs)
	}
}

func TestPostWithoutHeaderIsRejected(t *testing.T) {
	_, fc, c := setup(t)
	resp, err := http.Post(c.BaseURL+"/api/faults/cpu/start", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(fc.started) != 0 {
		t.Fatalf("status=%d started=%v", resp.StatusCode, fc.started)
	}
}

func TestServesDashboard(t *testing.T) {
	_, _, c := setup(t)
	for _, path := range []string{"/", "/app.js", "/incidents.js", "/style.css", "/metrics", "/api/thresholds"} {
		resp, err := http.Get(c.BaseURL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", path, resp.Status)
		}
	}
}

func post(t *testing.T, c Client, path string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, c.BaseURL+path, nil)
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestOperatorActions(t *testing.T) {
	a, _, c := setup(t)
	ctx := context.Background()
	if err := c.Ack(ctx, 3); err != nil {
		t.Fatal(err)
	}
	evs := a.Events.Since(0)
	if len(evs) != 1 || evs[0].Kind != events.Operator || evs[0].Data[events.KeyIncident] != 3 || evs[0].Data["action"] != "ack" {
		t.Fatalf("events %+v", evs)
	}
	for path, want := range map[string]int{
		"/api/incidents/x/ack":   http.StatusBadRequest,
		"/api/incidents/3/nope":  http.StatusNotFound,
		"/api/incidents/3/retry": http.StatusConflict, // repairs are off
	} {
		if got := post(t, c, path); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
	resp, _ := http.Post(c.BaseURL+"/api/incidents/3/ack", "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("ack without header: %d", resp.StatusCode)
	}
}

func TestOperatorRetry(t *testing.T) {
	a, _, c := setup(t)
	a.Doctor = &repair.Doctor{
		Sandbox: t.TempDir(),
		Record:  a.Record,
		Investigate: func(context.Context, string, harness.RecordFunc) (harness.Decision, error) {
			return harness.Decision{Escalate: true, Reason: "unclear"}, nil
		},
	}
	ctx := context.Background()
	if err := c.Retry(ctx, 1); err == nil {
		t.Fatal("retry before any incident")
	}
	a.Doctor.Step(ctx, "disk", checks.Result{Summary: "Disk 99%", Data: map[string]any{checks.UsedPct: 99.0}})
	a.Doctor.Wait()
	if err := c.Retry(ctx, 1); err != nil {
		t.Fatal(err)
	}
	evs := a.Events.Since(0)
	if last := evs[len(evs)-1]; last.Kind != events.Operator || last.Data["action"] != "retry" {
		t.Fatalf("last event %+v", last)
	}
}
