package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/metrics"
)

type fakeFaults struct{ started []faults.Name }

func (f *fakeFaults) List(context.Context) ([]faults.Status, error) {
	return []faults.Status{{Name: "cpu"}}, nil
}
func (f *fakeFaults) Start(_ context.Context, name faults.Name) error {
	f.started = append(f.started, name)
	return nil
}
func (f *fakeFaults) Stop(context.Context, faults.Name) error { return nil }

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
