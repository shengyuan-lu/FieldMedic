package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/events"
)

func TestHealthz(t *testing.T) {
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10), Log: slog.New(slog.DiscardHandler)}
	srv := httptest.NewServer(Handler(a))
	defer srv.Close()

	if err := Probe(srv.URL); err == nil {
		t.Fatal("healthy before first tick")
	}
	a.Tick(context.Background())
	if err := Probe(srv.URL); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct{ Status, Version string }
	json.NewDecoder(resp.Body).Decode(&body)
	if body.Status != "ok" || body.Version != "test" {
		t.Fatalf("got %+v", body)
	}
}

func TestServesDashboard(t *testing.T) {
	srv := httptest.NewServer(Handler(&agent.Agent{Events: events.NewLog(1)}))
	defer srv.Close()
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", path, resp.Status)
		}
	}
}
