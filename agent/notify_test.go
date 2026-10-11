package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
)

var esc = Escalation{
	Incident: 7, Check: "cpu", Reason: "The model asked for human attention: dnf finishes on its own",
	Diagnosis: "dnf makecache is refreshing metadata", NextSteps: []string{"Wait 5 minutes", "Check /var/log/dnf.log"},
	History: []string{`attempt 1 ran "kill 42", but the alert persists`},
}

func TestMessage(t *testing.T) {
	got := escalationText(esc, "http://localhost:7700/")
	want := `FieldMedic incident 7 (cpu) needs human attention.
The model asked for human attention: dnf finishes on its own
Diagnosis: dnf makecache is refreshing metadata
Tried: attempt 1 ran "kill 42", but the alert persists
Suggested next steps:
1. Wait 5 minutes
2. Check /var/log/dnf.log
Dashboard: http://localhost:7700/#incident-7
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if short := escalationText(Escalation{Incident: 1, Check: "disk", Reason: "r"}, ""); short != "FieldMedic incident 1 (disk) needs human attention.\nr\n" {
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
	if err == nil || !strings.Contains(err.Error(), "410") || n.Load() != notifyAttempts {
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

func TestEmail(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"id":"e1"}`))
	}))
	defer srv.Close()
	m := Email{Key: "re_test", From: "FieldMedic <onboarding@resend.dev>", To: "ops@example.com", Dashboard: "http://localhost:7700", URL: srv.URL}
	if err := m.Send(context.Background(), esc); err != nil {
		t.Fatal(err)
	}
	to, _ := got["to"].([]any)
	if auth != "Bearer re_test" || got["from"] != m.From || len(to) != 1 || to[0] != "ops@example.com" ||
		got["subject"] != "FieldMedic: CPU incident 7 needs human attention" || !strings.Contains(got["text"].(string), "#incident-7") ||
		!strings.Contains(got["html"].(string), `href="http://localhost:7700/#incident-7"`) {
		t.Fatalf("auth %q, sent %v", auth, got)
	}
}

func TestEmailRejected(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Error(w, `{"message":"API key is invalid"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	err := Email{Key: "bad", To: "ops@example.com", URL: srv.URL, Backoff: time.Millisecond}.Send(context.Background(), esc)
	if err == nil || !strings.Contains(err.Error(), "API key is invalid") || n.Load() != notifyAttempts {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestEscalationEmail(t *testing.T) {
	subject, html, err := EscalationEmail(esc, "http://localhost:7700/")
	if err != nil || subject != "FieldMedic: CPU incident 7 needs human attention" {
		t.Fatalf("subject %q, %v", subject, err)
	}
	for _, want := range []string{
		"Incident 7 &middot; CPU check", "dnf finishes on its own", "dnf makecache is refreshing metadata",
		"attempt 1 ran &#34;kill 42&#34;, but the alert persists", ">1</span>", "Wait 5 minutes", ">2</span>", "Check /var/log/dnf.log",
		`href="http://localhost:7700/#incident-7"`, "Open incident 7",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}

	// Model text is escaped, and sections with nothing to say are left out.
	_, html, _ = EscalationEmail(Escalation{Incident: 2, Check: "disk", Reason: `<script>alert(1)</script>`}, "")
	if strings.Contains(html, "<script>") || !strings.Contains(html, "&lt;script&gt;") {
		t.Error("reason not escaped")
	}
	for _, absent := range []string{"Diagnosis", "What FieldMedic tried", "Suggested next steps", "Open incident"} {
		if strings.Contains(html, absent) {
			t.Errorf("empty section %q shown", absent)
		}
	}
	if s, _, _ := EscalationEmail(Escalation{Incident: 3, Check: "memory"}, ""); s != "FieldMedic: Memory incident 3 needs human attention" {
		t.Errorf("subject %q", s)
	}
}

type fakeNotifier struct {
	err  error
	sent []Escalation
}

func (f *fakeNotifier) Send(_ context.Context, e Escalation) error {
	f.sent = append(f.sent, e)
	return f.err
}

func TestNotifyAllTriesEveryChannel(t *testing.T) {
	email, hook := &fakeNotifier{err: errors.New("API key is invalid")}, &fakeNotifier{}
	var kinds, summaries []string
	var data []map[string]any
	NotifyAll([]Channel{{"email", email}, {"webhook", hook}}, func(k events.Kind, s string, d map[string]any) {
		kinds, summaries, data = append(kinds, string(k)), append(summaries, s), append(data, d)
	})(esc)
	if len(email.sent) != 1 || len(hook.sent) != 1 {
		t.Fatalf("sent email %d, webhook %d", len(email.sent), len(hook.sent))
	}
	if !slices.Equal(kinds, []string{"error", "notify"}) || summaries[0] != "Notification by email failed: API key is invalid" || summaries[1] != "Notified by webhook" {
		t.Fatalf("recorded %v %q", kinds, summaries)
	}
	if data[0][events.KeyChannel] != "email" || data[0][events.KeyIncident] != 7 || data[1][events.KeyChannel] != "webhook" {
		t.Fatalf("data %v", data)
	}
}

func TestEmailShowsWhatFieldMedicLookedAt(t *testing.T) {
	e := esc
	e.Reading = "CPU 98.0% busy"
	e.Evidence = []string{"list_processes {\"sort_by\":\"cpu\"}:\npid=42 cpu=97% cmd=\"dnf makecache\"", "load {}:\nload 2.10 on 1 CPU"}
	_, html, _ := EscalationEmail(e, "")
	for _, want := range []string{"<b>Now:</b> CPU 98.0% busy", "What FieldMedic looked at", `list_processes {&#34;sort_by&#34;:&#34;cpu&#34;}`,
		"pid=42 cpu=97% cmd=&#34;dnf makecache&#34;", ">load</div>", "load 2.10 on 1 CPU"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if !strings.Contains(escalationText(e, ""), "Now: CPU 98.0% busy\n") {
		t.Error("text email lacks the reading")
	}
}

func TestEscalationOf(t *testing.T) {
	db, err := events.OpenStore(t.TempDir() + "/fm.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log := events.NewLog(10, db)
	log.Add(events.Escalate, esc.Reason, map[string]any{events.KeyIncident: 7, events.KeyEscalation: esc})
	// Before escalate events carried the whole escalation.
	log.Add(events.Escalate, "Not fixed after 2 attempts", map[string]any{events.KeyIncident: 8, events.KeyCheck: "disk",
		events.KeyDiagnosis: "log", events.KeyNextSteps: []string{"look at /var/log"}})
	stored, _ := db.Incident(7)
	if e, err := EscalationOf(stored[0]); err != nil || !reflect.DeepEqual(e, esc) {
		t.Fatalf("from the store: %+v, %v", e, err)
	}
	if e, err := EscalationOf(log.Since(0)[0]); err != nil || !reflect.DeepEqual(e, esc) {
		t.Fatalf("from memory: %+v, %v", e, err)
	}
	old, _ := db.Incident(8)
	want := Escalation{Incident: 8, Check: "disk", Reason: "Not fixed after 2 attempts", Diagnosis: "log", NextSteps: []string{"look at /var/log"}}
	if e, err := EscalationOf(old[0]); err != nil || !reflect.DeepEqual(e, want) {
		t.Fatalf("an older event: %+v, %v", e, err)
	}
}
