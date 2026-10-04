package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/repair"
)

var esc = repair.Escalation{
	Incident: 7, Check: "cpu", Reason: "The model requested operator review: dnf finishes on its own",
	Diagnosis: "dnf makecache is refreshing metadata", NextSteps: []string{"Wait 5 minutes", "Check /var/log/dnf.log"},
	History: []string{`attempt 1 ran "kill 42", but the alert persists`},
}

func TestMessage(t *testing.T) {
	got := Message(esc, "http://localhost:8080/")
	want := `FieldMedic incident 7 (cpu) needs an operator.
The model requested operator review: dnf finishes on its own
Diagnosis: dnf makecache is refreshing metadata
Tried: attempt 1 ran "kill 42", but the alert persists
Suggested next steps:
1. Wait 5 minutes
2. Check /var/log/dnf.log
Dashboard: http://localhost:8080/#incident-7
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if short := Message(repair.Escalation{Incident: 1, Check: "disk", Reason: "r"}, ""); short != "FieldMedic incident 1 (disk) needs an operator.\nr\n" {
		t.Fatalf("minimal message: %q", short)
	}
}

func TestSendRetriesThenDelivers(t *testing.T) {
	var n atomic.Int32
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type %q", r.Header.Get("Content-Type"))
		}
		json.NewDecoder(r.Body).Decode(&body)
	}))
	defer srv.Close()
	if err := (Webhook{URL: srv.URL, Backoff: time.Millisecond}).Send(context.Background(), esc); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Fatalf("%d requests", n.Load())
	}
	text, _ := body["text"].(string)
	if !strings.Contains(text, "incident 7") || body["content"] != text {
		t.Fatalf("body %v", body)
	}
	if e := body["escalation"].(map[string]any); e["incident"] != 7.0 || len(e["next_steps"].([]any)) != 2 {
		t.Fatalf("escalation %v", e)
	}
}

func TestSendGivesUp(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Error(w, "gone", http.StatusGone)
	}))
	defer srv.Close()
	err := (Webhook{URL: srv.URL, Backoff: time.Millisecond}).Send(context.Background(), esc)
	if err == nil || !strings.Contains(err.Error(), "410") || n.Load() != attempts {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestSendStopsWhenCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := (Webhook{URL: srv.URL, Backoff: time.Hour}).Send(ctx, esc); err != context.DeadlineExceeded {
		t.Fatalf("got %v", err)
	}
}
