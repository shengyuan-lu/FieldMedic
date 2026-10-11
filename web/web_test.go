package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/safety"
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
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, nil), Metrics: events.NewMetrics(), Log: slog.New(slog.DiscardHandler)}
	fc := &fakeFaults{}
	srv := httptest.NewServer(Handler(a, fc, nil, Login{}))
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
	a.Doctor = &agent.Doctor{
		Policy: safety.Policy{Root: t.TempDir()},
		Models: []string{"m"},
		Record: a.Record,
		Investigate: func(context.Context, string, string, string, agent.RecordFunc) (agent.Decision, error) {
			return agent.Decision{Escalate: true, Reason: "unclear"}, nil
		},
	}
	ctx := context.Background()
	if err := c.Retry(ctx, 1); err == nil {
		t.Fatal("retry before any incident")
	}
	// An OOM kill opens an incident at once; other checks wait for their limit to hold.
	a.Doctor.Step(ctx, "oom", checks.Result{Summary: "1 OOM kill", Data: map[string]any{checks.RecentKills: 1.0}})
	a.Doctor.Wait()
	if err := c.Retry(ctx, 1); err != nil {
		t.Fatal(err)
	}
	evs := a.Events.Since(0)
	if last := evs[len(evs)-1]; last.Kind != events.Operator || last.Data["action"] != "retry" {
		t.Fatalf("last event %+v", last)
	}
}

func getJSON(t *testing.T, url string, out any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func TestHistoryEndpoints(t *testing.T) {
	db, err := events.OpenStore(filepath.Join(t.TempDir(), "fm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, db), Log: slog.New(slog.DiscardHandler)}
	srv := httptest.NewServer(Handler(a, &fakeFaults{}, db, Login{}))
	defer srv.Close()
	for i := 1; i <= 3; i++ {
		a.Record(events.Detect, "disk full", map[string]any{events.KeyIncident: i, events.KeyCheck: "disk"})
	}
	a.Record(events.Verify, "repaired", map[string]any{events.KeyIncident: 2, "seconds": 4.5})
	a.Record(events.Detect, "cpu busy", map[string]any{events.KeyIncident: 4, events.KeyCheck: "cpu", events.KeyVersion: "abc1234"})

	var list []events.Incident
	if code := getJSON(t, srv.URL+"/api/incidents?limit=2&offset=2", &list); code != 200 || len(list) != 2 || list[0].ID != 2 || list[0].Status != events.StatusRepaired {
		t.Fatalf("%d %+v", code, list)
	}
	var evs []events.Event
	if code := getJSON(t, srv.URL+"/api/incidents/2", &evs); code != 200 || len(evs) != 2 || evs[1].Kind != events.Verify {
		t.Fatalf("%d %+v", code, evs)
	}
	var st events.Stats
	if code := getJSON(t, srv.URL+"/api/stats", &st); code != 200 || st.Incidents != 4 || st.Repaired != 1 || *st.MedianSeconds != 4.5 {
		t.Fatalf("%d %+v", code, st)
	}
	if code := getJSON(t, srv.URL+"/api/stats?version=abc1234", &st); code != 200 || st.Incidents != 1 || st.Repaired != 0 {
		t.Fatalf("one version: %d %+v", code, st)
	}
	if code := getJSON(t, srv.URL+"/api/incidents/x", nil); code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", code)
	}
	if code := getJSON(t, srv.URL+"/api/incidents?limit=-5", &list); code != 200 || len(list) != 1 {
		t.Fatalf("limit is clamped to at least 1: %d %+v", code, list)
	}
}

func TestHistoryOffWithoutStore(t *testing.T) {
	_, _, c := setup(t)
	if code := getJSON(t, c.BaseURL+"/api/stats", nil); code == http.StatusOK {
		t.Fatal("stats served without a store")
	}
}

func TestOperatorActionNeedsAKnownIncident(t *testing.T) {
	db, err := events.OpenStore(t.TempDir() + "/fm.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, db), Metrics: events.NewMetrics(), Log: slog.New(slog.DiscardHandler)}
	a.Record(events.Detect, "cpu", map[string]any{events.KeyIncident: 3})
	srv := httptest.NewServer(Handler(a, &fakeFaults{}, db, Login{}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL}
	if err := c.Ack(context.Background(), 3); err != nil {
		t.Fatalf("known incident: %v", err)
	}
	if err := c.Ack(context.Background(), 9999); err == nil || !strings.Contains(err.Error(), "no incident 9999") {
		t.Fatalf("unknown incident: %v", err)
	}
	if evs, _ := db.Incident(9999); len(evs) != 0 {
		t.Fatalf("recorded a phantom incident: %+v", evs)
	}
}

func TestHealthSaysWhenTheAgentStarted(t *testing.T) {
	a, _, c := setup(t)
	a.Tick(context.Background())
	h, err := c.Health(context.Background())
	if err != nil || h.Started.IsZero() || time.Since(h.Started) > time.Minute {
		t.Fatalf("started %v, %v", h.Started, err)
	}
}

func TestEscalationEmail(t *testing.T) {
	db, err := events.OpenStore(t.TempDir() + "/fm.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, db), Metrics: events.NewMetrics(), Log: slog.New(slog.DiscardHandler)}
	a.Record(events.Detect, "cpu", map[string]any{events.KeyIncident: 4, events.KeyCheck: "cpu"})
	a.Record(events.Escalate, "Not fixed after 2 attempts", map[string]any{events.KeyIncident: 4,
		events.KeyEscalation: agent.Escalation{Incident: 4, Check: "cpu", Reason: "Not fixed after 2 attempts", Reading: "CPU 98.0% busy"}})
	a.Record(events.Detect, "disk", map[string]any{events.KeyIncident: 5, events.KeyCheck: "disk"})
	srv := httptest.NewServer(Handler(a, &fakeFaults{}, db, Login{}))
	defer srv.Close()

	var m struct{ Subject, HTML string }
	resp, err := http.Get(srv.URL + "/api/incidents/4/email")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%v %v", resp.StatusCode, err)
	}
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m.Subject != "FieldMedic: CPU incident 4 needs human attention" || !strings.Contains(m.HTML, "CPU 98.0% busy") ||
		!strings.Contains(m.HTML, `href="`+srv.URL+`/#incident-4"`) {
		t.Fatalf("subject %q, html %d bytes", m.Subject, len(m.HTML))
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/incidents/4/email", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if want := `href="https://` + strings.TrimPrefix(srv.URL, "http://") + `/#incident-4"`; !strings.Contains(m.HTML, want) {
		t.Errorf("behind HTTPS, the link should be %s", want)
	}
	for path, code := range map[string]int{"/api/incidents/5/email": http.StatusNotFound, "/api/incidents/x/email": http.StatusBadRequest} {
		if resp, _ := http.Get(srv.URL + path); resp.StatusCode != code {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, code)
		}
	}
}

func TestQuietNeedsRepairsAndSaneMinutes(t *testing.T) {
	_, _, c := setup(t)
	resp, err := http.Post(c.BaseURL+"/api/quiet?minutes=3", "", nil)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("without the header: %v %v", resp.StatusCode, err)
	}
	req, _ := http.NewRequest("POST", c.BaseURL+"/api/quiet?minutes=3", nil)
	req.Header.Set(csrfHeader, "1")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("repairs are off in this test agent: %d", resp.StatusCode)
	}
}
