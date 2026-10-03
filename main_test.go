package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testAgent() *agent {
	return newAgent(slog.New(slog.DiscardHandler), time.Minute)
}

func TestTickRecordsDiskUsage(t *testing.T) {
	a := testAgent()
	a.tick(context.Background())
	evs := a.events.since(0)
	if len(evs) != 1 || evs[0].Kind != "observe" || evs[0].Data["disk_used_pct"] == nil {
		t.Fatalf("got %+v", evs)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	testAgent().run(ctx)
}

func TestEventLogSinceAndCap(t *testing.T) {
	l := newEventLog(2)
	for range 3 {
		l.add("tick", "", nil)
	}
	if got := l.since(0); len(got) != 2 || got[0].ID != 2 {
		t.Fatalf("got %+v", got)
	}
	if got := l.since(3); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestHealthz(t *testing.T) {
	a := testAgent()
	srv := httptest.NewServer(a.handler())
	defer srv.Close()

	status := func() (int, string) {
		resp, err := http.Get(srv.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct{ Status string }
		json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Status
	}

	if code, s := status(); code != http.StatusServiceUnavailable || s != "stale" {
		t.Fatalf("before first tick: %d %s", code, s)
	}
	a.tick(context.Background())
	if code, s := status(); code != http.StatusOK || s != "ok" {
		t.Fatalf("after tick: %d %s", code, s)
	}
	if probe(srv.URL+"/healthz") != 0 {
		t.Fatal("probe failed on healthy agent")
	}
}

func TestInterval(t *testing.T) {
	t.Setenv("FIELDMEDIC_INTERVAL_SECONDS", "5")
	if got := interval(); got != 5*time.Second {
		t.Fatalf("got %v, want 5s", got)
	}
	t.Setenv("FIELDMEDIC_INTERVAL_SECONDS", "junk")
	if got := interval(); got != 30*time.Second {
		t.Fatalf("got %v, want 30s", got)
	}
}
