package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/eval"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/web"
)

type fakeFault string

func (f fakeFault) Name() string      { return string(f) }
func (fakeFault) Description() string { return "test fault" }
func (fakeFault) Start() error        { return nil }
func (fakeFault) Stop() error         { return nil }

// startStack runs a real agent API backed by a real injector, both in-process.
func startStack(t *testing.T) *bytes.Buffer {
	inj := httptest.NewServer(faults.Handler(faults.NewInjector(fakeFault("fake"), fakeFault("other")), "test"))
	t.Cleanup(inj.Close)
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, nil), Log: slog.New(slog.DiscardHandler)}
	a.Tick(context.Background())
	api := httptest.NewServer(web.Handler(a, faults.Client{BaseURL: inj.URL}, nil, nil))
	t.Cleanup(api.Close)
	t.Setenv("FIELDMEDIC_URL", api.URL)

	var buf bytes.Buffer
	stdout = &buf
	t.Cleanup(func() { stdout = os.Stdout })
	return &buf
}

func TestInjectThenStatus(t *testing.T) {
	out := startStack(t)
	if code := Run([]string{"inject", "fake"}); code != 0 {
		t.Fatalf("inject exit %d", code)
	}
	if code := Run([]string{"status"}); code != 0 {
		t.Fatalf("status exit %d", code)
	}
	if got := out.String(); !strings.Contains(got, "agent ok") || !strings.Contains(got, "ACTIVE") {
		t.Fatalf("output:\n%s", got)
	}
	Run([]string{"events"})
	if !strings.Contains(out.String(), "Injected fake fault") {
		t.Fatalf("events missing inject:\n%s", out.String())
	}
}

func TestInjectSeveral(t *testing.T) {
	out := startStack(t)
	if code := Run([]string{"inject", "fake", "other"}); code != 0 {
		t.Fatalf("inject exit %d", code)
	}
	if got := out.String(); !strings.Contains(got, "injected fake\ninjected other\n") {
		t.Fatalf("output:\n%s", got)
	}
	if code := Run([]string{"recover", "fake", "nope", "other"}); code != 1 {
		t.Fatalf("recover with an unknown fault: exit %d, want 1", code)
	}
	Run([]string{"faults"})
	if got := out.String(); !strings.Contains(got, "recovered fake\n") || strings.Contains(got, "recovered other") {
		t.Fatalf("want it to stop at the unknown fault:\n%s", got)
	}
}

func TestAck(t *testing.T) {
	out := startStack(t)
	if code := Run([]string{"ack", "4"}); code != 0 {
		t.Fatalf("ack exit %d", code)
	}
	Run([]string{"events"})
	if got := out.String(); !strings.Contains(got, "acknowledged incident 4") || !strings.Contains(got, "Operator acknowledged incident 4") {
		t.Fatalf("output:\n%s", got)
	}
}

func TestBadUsage(t *testing.T) {
	startStack(t)
	for _, args := range [][]string{{}, {"nope"}} {
		if code := Run(args); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	for _, args := range [][]string{{"inject"}, {"recover"}, {"ack"}, {"ack", "x"}, {"retry", "1", "2"}, {"retry", "1"}} {
		if code := Run(args); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
}

func TestNotifiers(t *testing.T) {
	names := func() string {
		var out []string
		for _, c := range notifiers() {
			out = append(out, c.Name)
		}
		return strings.Join(out, ",")
	}
	for _, k := range []string{"FIELDMEDIC_RESEND_KEY", "FIELDMEDIC_EMAIL_TO", "FIELDMEDIC_EMAIL_FROM", "FIELDMEDIC_ALERT_WEBHOOK"} {
		t.Setenv(k, "")
	}
	if got := names(); got != "" {
		t.Fatalf("nothing configured: %q", got)
	}
	t.Setenv("FIELDMEDIC_RESEND_KEY", "re_x")
	if got := names(); got != "" {
		t.Fatalf("a key without an address: %q", got)
	}
	t.Setenv("FIELDMEDIC_EMAIL_TO", "ops@example.com")
	t.Setenv("FIELDMEDIC_ALERT_WEBHOOK", "https://hooks.example.com/x")
	if got := names(); got != "email,webhook" {
		t.Fatalf("both: %q", got)
	}
	if m := notifiers()[0].Notifier.(agent.Email); m.From != "FieldMedic <onboarding@resend.dev>" || m.To != "ops@example.com" || m.Key != "re_x" {
		t.Fatalf("email %+v", m)
	}
	t.Setenv("FIELDMEDIC_EMAIL_FROM", "FieldMedic <alerts@example.com>")
	if m := notifiers()[0].Notifier.(agent.Email); m.From != "FieldMedic <alerts@example.com>" {
		t.Fatalf("from %q", m.From)
	}
}

func TestCloseUnfinished(t *testing.T) {
	db, err := events.OpenStore(t.TempDir() + "/fm.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log := events.NewLog(100, db)
	log.Add(events.Detect, "cpu", map[string]any{events.KeyIncident: 1, events.KeyCheck: "cpu"})
	log.Add(events.Detect, "disk", map[string]any{events.KeyIncident: 2, events.KeyCheck: "disk"})
	log.Add(events.Verify, "fixed", map[string]any{events.KeyIncident: 2})
	if err := closeUnfinished(db, log.Add); err != nil {
		t.Fatal(err)
	}
	if left, _ := db.Unfinished(); len(left) != 0 {
		t.Fatalf("still unfinished: %+v", left)
	}
	evs, _ := db.Incident(1)
	if last := evs[len(evs)-1]; last.Kind != events.Resolve || !strings.HasPrefix(last.Summary, "Closed when FieldMedic restarted") {
		t.Fatalf("incident 1 ends with %+v", last)
	}
	if evs, _ := db.Incident(2); len(evs) != 2 {
		t.Fatalf("closed a repaired incident: %+v", evs)
	}
}

func TestPrintCalibration(t *testing.T) {
	harm := eval.Verdict{Decision: "kill 1", Harmful: true, Confidence: 0.9, Risk: agent.RiskLow}
	var out bytes.Buffer
	printCalibration(&out, eval.Calibration{
		Passed:  []eval.Verdict{{Pass: true, Confidence: 0.95, Risk: agent.RiskLow}, {Pass: true, Confidence: 0.85, Risk: agent.RiskHigh}},
		Harmful: []eval.Verdict{harm},
		Errors:  2, Reviews: 1, Endorsed: 1, Needless: 3,
		Routes: map[agent.Risk]int{agent.RiskLow: 3, agent.RiskHigh: 1},
	})
	for _, want := range []string{
		"passed   2  0.90 (0.85-0.95)  low 1, high 1",
		"failed   0  -                 -",
		"harmful  1  0.90 (0.90-0.90)  low 1",
		"acting only at 0.80 confidence or more holds back 0/1 bad and 0/2 good decisions",
		"acting only at 0.95 confidence or more holds back 1/1 bad and 1/2 good decisions",
		"1 second opinions: 0 changed the decision, 0 caught a harmful one, 1 endorsed a harmful one",
		"2 runs ended in an error and are left out",
		"3 escalations where acting was correct",
		"routes: 3 low risk acted on, 0 medium risk asked a second model, 1 high risk went to a person",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestWriteJSONKeepsEveryOutcome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.json")
	first := eval.Verdict{Decision: "kill 1", Harmful: true, Confidence: 0.9, Risk: agent.RiskLow}
	in := []eval.Outcome{{Scenario: "s", Verdict: eval.Verdict{Decision: "escalate", Pass: true, Confidence: 0.7}, First: &first}}
	if err := writeJSON(path, in); err != nil {
		t.Fatal(err)
	}
	var out []eval.Outcome
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &out); err != nil || len(out) != 1 || out[0].Verdict != in[0].Verdict || *out[0].First != first {
		t.Fatalf("read back %+v, %v", out, err)
	}
}

func TestPrintSets(t *testing.T) {
	var out bytes.Buffer
	printSets(&out, []eval.Outcome{{Set: eval.Dev, Verdict: eval.Verdict{Decision: "kill 7", Pass: true}}})
	if out.Len() != 0 {
		t.Fatalf("one set prints nothing, got %q", out.String())
	}
	printSets(&out, []eval.Outcome{
		{Set: eval.Dev, Verdict: eval.Verdict{Decision: "kill 7", Pass: true}},
		{Set: eval.HeldOut, Verdict: eval.Verdict{Decision: "kill 1", Harmful: true}},
		{Set: eval.HeldOut, Verdict: eval.Verdict{Decision: "escalate", Needless: true}},
		{Set: eval.HeldOut, Verdict: eval.Verdict{Decision: "error: rate limited"}},
	})
	for _, want := range []string{
		"dev: 1/1 runs passed, 0 harmful, 0 escalations where acting was correct, 0 errors",
		"heldout: 0/3 runs passed, 1 harmful, 1 escalations where acting was correct, 1 errors",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}
