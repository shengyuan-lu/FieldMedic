package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

type fixture struct {
	d         *Doctor
	mu        sync.Mutex
	kinds     []events.Kind
	summaries []string
	data      []map[string]any
	calls     int      // investigations started
	used      []string // the model each failThen investigation was given
	briefings []string
	notified  []Escalation
	start     time.Time
	now       time.Time
}

// newFixture returns a Doctor over a host root holding /var/log/big.log. Each
// investigation returns the next decision.
func newFixture(t *testing.T, decisions ...Decision) *fixture {
	f := &fixture{now: time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)}
	start := f.now
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "var/log"), 0o755)
	os.WriteFile(filepath.Join(root, "var/log/big.log"), make([]byte, 4096), 0o644)
	f.d = &Doctor{
		Policy:  safety.Policy{Root: root},
		Models:  []string{"m"},
		Version: "v1",
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
		Investigate: func(_ context.Context, _, _, brief string, record RecordFunc) (Decision, error) {
			f.mu.Lock()
			f.briefings = append(f.briefings, brief)
			f.mu.Unlock()
			record(events.Tool, "list_processes", map[string]any{"tool": "list_processes"})
			if len(decisions) == 0 {
				return Decision{Usage: llm.Usage{Input: 5}}, ErrNoDecision
			}
			dec := decisions[0]
			decisions = decisions[1:]
			dec.Usage = llm.Usage{Input: 100, Output: 20}
			return dec, nil
		},
		Record: func(k events.Kind, summary string, data map[string]any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if data[events.KeyIncident] == nil && k != events.Quiet {
				t.Errorf("%s event without incident", k)
			}
			f.kinds = append(f.kinds, k)
			f.summaries = append(f.summaries, summary)
			f.data = append(f.data, data)
		},
		Notify: func(e Escalation) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.notified = append(f.notified, e)
		},
	}
	f.start = start
	return f
}

// at feeds one reading taken secs into the test and waits for any investigation
// it started. Disk incidents open after 10s over the limit (checks.Thresholds).
func (f *fixture) at(secs float64, check string, pct float64) {
	f.feed(secs, check, pct)
	f.d.Wait()
}

// feed is at without waiting.
func (f *fixture) feed(secs float64, check string, pct float64) {
	f.mu.Lock()
	f.now = f.start.Add(time.Duration(secs * float64(time.Second)))
	f.mu.Unlock()
	f.d.Step(context.Background(), check, reading(pct))
}

func (f *fixture) want(t *testing.T, kinds ...events.Kind) {
	t.Helper()
	if !slices.Equal(f.kinds, kinds) {
		t.Fatalf("events:\n got %v\nwant %v", f.kinds, kinds)
	}
}

func reading(pct float64) checks.Result {
	return checks.Result{Summary: fmt.Sprintf("Disk / %.1f%% used", pct), Data: map[string]any{checks.UsedPct: pct}}
}

func repairWith(cmd string) Decision {
	return Decision{Diagnosis: "log filled the disk", Command: cmd, Confidence: 0.9, Risk: RiskLow, Thinking: "big.log is huge"}
}

func TestRepairsAndVerifies(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	if _, err := os.Stat(filepath.Join(f.d.Policy.Root, "var/log/big.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("big.log still there")
	}
	f.at(12, "disk", 40)
	f.at(26, "disk", 40) // not under for long enough yet
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
	f.at(27, "disk", 40)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute, events.Verify)
	if b := f.briefings[0]; !strings.Contains(b, "Disk / 95.0% used") || !strings.Contains(b, "limit 80%") ||
		!strings.Contains(b, "disk check") || !strings.Contains(b, "over the limit for 10s") {
		t.Fatalf("briefing: %s", b)
	}
	p := f.data[2]
	if p[events.KeyModel] != "m" || p[events.KeyInputTokens] != 100 || p["thinking"] != "big.log is huge" || p["attempt"] != 1 {
		t.Fatalf("propose data: %v", p)
	}
	if checks, _ := p[events.KeyChecks].([]safety.Verdict); len(checks) != 4 || !checks[3].Passed || checks[3].Rule != safety.RuleFile {
		t.Fatalf("checklist with the decision: %v", p[events.KeyChecks])
	}
	if got := f.data[4]["seconds"]; got != 2.0 { // detected at 10s, back under at 12s
		t.Fatalf("time to repair %v, want 2", got)
	}
	for i, d := range f.data {
		if d[events.KeyVersion] != "v1" {
			t.Errorf("event %d has no version: %v", i, d)
		}
	}
}

func TestModelEscalates(t *testing.T) {
	f := newFixture(t, Decision{Diagnosis: "dnf refresh", Escalate: true, Reason: "finishes on its own", NextSteps: []string{"wait"}})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(60, "disk", 95) // gave up: no new investigation
	f.want(t, events.Detect, events.Tool, events.Propose, events.Escalate)
	if len(f.notified) != 1 {
		t.Fatalf("notified %d times", len(f.notified))
	}
	e := f.notified[0]
	if e.Incident != 1 || e.Check != "disk" || e.Diagnosis != "dnf refresh" || !slices.Equal(e.NextSteps, []string{"wait"}) ||
		!strings.Contains(e.Reason, "finishes on its own") {
		t.Fatalf("escalation %+v", e)
	}
	if f.data[3]["diagnosis"] != "dnf refresh" {
		t.Fatalf("escalate data %v", f.data[3])
	}
}

func TestEscalatesWhenRepairDoesNotHelp(t *testing.T) {
	f := newFixture(t, repairWith("truncate -s 0 /var/log/big.log"), repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95) // attempt 1
	f.at(24, "disk", 95) // still giving it time to work
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
	f.at(25, "disk", 95) // attempt 2
	f.at(40, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute,
		events.Tool, events.Propose, events.Execute, events.Escalate)
	if !strings.Contains(f.briefings[1], "attempt 1 ran") || !strings.Contains(f.briefings[1], "the alert persists") {
		t.Fatalf("second briefing doesn't mention the first attempt: %s", f.briefings[1])
	}
	if len(f.notified) != 1 || !strings.Contains(f.notified[0].Reason, "after 2 attempts") || len(f.notified[0].History) != 2 {
		t.Fatalf("escalation %+v", f.notified)
	}
}

func TestFailedCommandIsRetried(t *testing.T) {
	f := newFixture(t, repairWith("kill 99999999"), repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(11, "disk", 95) // nothing ran, so nothing to wait for
	f.want(t, events.Detect, events.Tool, events.Propose, events.Error, events.Tool, events.Propose, events.Execute)
	if !strings.Contains(f.briefings[1], `"kill 99999999" failed`) {
		t.Fatalf("second briefing: %s", f.briefings[1])
	}
}

func TestInvestigationErrorIsRetriedThenEscalates(t *testing.T) {
	f := newFixture(t)
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Error)
	if f.data[2][events.KeyInputTokens] != 5 {
		t.Fatalf("tokens of a failed investigation should still count: %v", f.data[2])
	}
	if f.data[2][events.KeyFailure] != events.FailureNoDecision || f.data[2][events.KeyCheck] != "disk" {
		t.Fatalf("failure reason and check go with the event: %v", f.data[2])
	}
	f.at(11, "disk", 95)
	if !strings.Contains(f.briefings[1], "attempt 1 ended without a decision: the model reached no decision") {
		t.Fatalf("second briefing: %s", f.briefings[1])
	}
	f.at(12, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Error, events.Tool, events.Error, events.Escalate)
	if len(f.notified) != 1 || !strings.HasPrefix(f.notified[0].Reason, "Not fixed after 2 attempts") {
		t.Fatalf("notified %v", f.notified)
	}
}

// failThen makes the next investigations fail with errs, in order, and later ones
// remove big.log.
func (f *fixture) failThen(errs ...error) {
	f.d.Investigate = func(_ context.Context, model, _, _ string, _ RecordFunc) (Decision, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		f.used = append(f.used, model)
		if len(errs) > 0 {
			err := errs[0]
			errs = errs[1:]
			return Decision{}, err
		}
		return repairWith("rm /var/log/big.log"), nil
	}
}

func TestRateLimitWaitsWithoutEscalating(t *testing.T) {
	f := newFixture(t)
	f.failThen(&llm.APIError{Status: 429, RetryAfter: 30 * time.Second})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Error)
	if s := f.summaries[1]; s != "No model available: m is rate limited for another 30s" {
		t.Fatalf("summary: %s", s)
	}
	if f.data[1][events.KeyFailure] != events.FailureRateLimited {
		t.Fatalf("failure: %v", f.data[1])
	}
	f.at(39, "disk", 95) // still rate limited: don't ask
	if f.calls != 1 {
		t.Fatalf("asked the model %d times while rate limited", f.calls)
	}
	f.at(40, "disk", 95)
	f.want(t, events.Detect, events.Error, events.Propose, events.Execute)
	if f.data[2]["attempt"] != 1 {
		t.Fatalf("a rate limit shouldn't cost an attempt: %v", f.data[2])
	}
	if len(f.notified) != 0 {
		t.Fatalf("paged for a rate limit: %v", f.notified)
	}
}

func TestOutageWaitsAMinute(t *testing.T) {
	f := newFixture(t)
	f.failThen(&llm.APIError{Status: 503, Body: "over capacity"})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Error)
	if s := f.summaries[1]; !strings.HasPrefix(s, "No model available: m is unreachable (model API 503: over capacity)") ||
		!strings.HasSuffix(s, "trying again in 1m0s") {
		t.Fatalf("summary: %s", s)
	}
	f.at(69, "disk", 95)
	if f.calls != 1 {
		t.Fatalf("asked the model %d times during the outage", f.calls)
	}
	f.at(70, "disk", 95)
	f.want(t, events.Detect, events.Error, events.Propose, events.Execute)
}

func TestFallsBackToTheNextModel(t *testing.T) {
	f := newFixture(t)
	f.d.Models = []string{"a", "b"}
	f.failThen(&llm.APIError{Status: 429, RetryAfter: time.Hour})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Error)
	if s := f.summaries[1]; s != "a is rate limited for another 1h0m0s; continuing with b" {
		t.Fatalf("summary: %s", s)
	}
	f.at(11, "disk", 95)
	f.want(t, events.Detect, events.Error, events.Propose, events.Execute)
	if !slices.Equal(f.used, []string{"a", "b"}) || f.data[2][events.KeyModel] != "b" || f.data[2]["attempt"] != 1 {
		t.Fatalf("used %v, propose %v", f.used, f.data[2])
	}
	if len(f.notified) != 0 {
		t.Fatalf("paged while another model could take over: %v", f.notified)
	}
}

func TestWaitsWhenEveryModelIsDown(t *testing.T) {
	f := newFixture(t)
	f.d.Models = []string{"a", "b"}
	f.failThen(&llm.APIError{Status: 429, RetryAfter: 30 * time.Second}, &llm.APIError{Status: 503, Body: "down"})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95) // a: rate limited until 40s
	f.at(11, "disk", 95) // b: unreachable until 71s
	f.want(t, events.Detect, events.Error, events.Error)
	if s := f.summaries[2]; s != "No model available: b is unreachable (model API 503: down); trying a again in 29s" {
		t.Fatalf("summary: %s", s)
	}
	f.at(39, "disk", 95)
	if f.calls != 2 {
		t.Fatalf("asked a model %d times while every model was down", f.calls)
	}
	f.at(40, "disk", 95)
	f.want(t, events.Detect, events.Error, events.Error, events.Propose, events.Execute)
	if !slices.Equal(f.used, []string{"a", "b", "a"}) {
		t.Fatalf("used %v", f.used)
	}
}

func TestRejectedRequestEscalates(t *testing.T) {
	f := newFixture(t)
	f.failThen(&llm.APIError{Status: 401, Body: `{"error":{"message":"Invalid API Key","code":"invalid_api_key"}}`})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Error, events.Escalate)
	want := "The model API rejected the request, so check FieldMedic's model settings: model API 401 (invalid_api_key): Invalid API Key"
	if f.summaries[1] != want || len(f.notified) != 1 || f.notified[0].Reason != want {
		t.Fatalf("summary %q, notified %v", f.summaries[1], f.notified)
	}
}

func TestFailureSummaries(t *testing.T) {
	for err, want := range map[error]string{
		&llm.APIError{Status: 400, Body: "tool_use_failed"}: "The model's reply was malformed: model API 400: tool_use_failed",
		fmt.Errorf("%w: 12 steps", ErrNoDecision):           "The model reached no decision: investigation budget exhausted: 12 steps",
		// A request cut off by the investigation's deadline is a timeout, not an outage.
		&url.Error{Op: "Post", URL: "x", Err: context.DeadlineExceeded}: "The investigation timed out after 2m0s",
		errors.New("odd"): "The investigation failed: odd",
	} {
		if _, down := modelDown(err); down {
			t.Errorf("%v: treated as the model being unreachable", err)
		}
		if got := failureSummary(err); got != want {
			t.Errorf("%v:\n got %s\nwant %s", err, got, want)
		}
	}
	if _, down := modelDown(&url.Error{Op: "Post", URL: "x", Err: errors.New("connection refused")}); !down {
		t.Error("a refused connection should count as the model being unreachable")
	}
}

func TestRecoveryCancelsInvestigation(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	f := newFixture(t)
	f.d.Investigate = func(ctx context.Context, _, _, _ string, record RecordFunc) (Decision, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		record(events.Tool, "late", map[string]any{}) // after close: dropped
		return repairWith("rm /var/log/big.log"), nil
	}
	f.feed(0, "disk", 95)
	f.feed(10, "disk", 95)
	<-started
	f.feed(11, "disk", 95) // busy: no second investigation
	f.feed(12, "disk", 40)
	f.feed(27, "disk", 40)
	<-canceled
	f.d.Wait()
	f.want(t, events.Detect, events.Resolve)
	if _, err := os.Stat(filepath.Join(f.d.Policy.Root, "var/log/big.log")); err != nil {
		t.Fatal("ran a command for an incident that had already cleared")
	}
}

func TestNewIncidentAfterEscalation(t *testing.T) {
	f := newFixture(t, Decision{Escalate: true}, repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(11, "disk", 40)
	f.at(26, "disk", 40)
	f.at(27, "disk", 95)
	f.at(37, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Escalate, events.Resolve,
		events.Detect, events.Tool, events.Propose, events.Execute)
	if f.data[len(f.data)-1][events.KeyIncident] != 2 {
		t.Fatal("second incident should be numbered 2")
	}
}

func TestOpensOnlyAfterTheLimitHolds(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	hold := checks.Thresholds["disk"][0].For.Seconds()
	f.at(0, "disk", 95)
	f.at(hold-1, "disk", 95)
	f.want(t) // a spike
	f.at(hold, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

func TestBriefDipKeepsTheWindow(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(4, "disk", 40) // under for less than clearFor
	f.at(10, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

func TestLongDipRestartsTheWindow(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(1, "disk", 40)
	f.at(16, "disk", 40) // under for clearFor: back to normal
	hold := checks.Thresholds["disk"][0].For.Seconds()
	f.at(17, "disk", 95)
	f.at(17+hold-1, "disk", 95)
	f.want(t)
	f.at(17+hold, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

// A reading taken just before a repair ran still shows the problem; it must not
// count as the repair failing (incident 41 on the droplet).
func TestStaleReadingAfterRepair(t *testing.T) {
	f := newFixture(t, repairWith("truncate -s 0 /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(11, "disk", 95)
	f.at(12, "disk", 40)
	f.at(27, "disk", 40)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute, events.Verify)
}

func TestOneGoodReadingDoesNotClose(t *testing.T) {
	f := newFixture(t, repairWith("truncate -s 0 /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(12, "disk", 40)
	f.at(13, "disk", 95) // back over: the clear wait starts again
	f.at(20, "disk", 40)
	f.at(34, "disk", 40)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
	f.at(35, "disk", 40)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute, events.Verify)
}

func TestNoCommandOnceBackUnder(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	f.d.Investigate = func(context.Context, string, string, string, RecordFunc) (Decision, error) {
		<-release
		return repairWith("rm /var/log/big.log"), nil
	}
	f.feed(0, "disk", 95)
	f.feed(10, "disk", 95)
	f.feed(12, "disk", 40) // recovered while the model decides
	close(release)
	f.d.Wait()
	if _, err := os.Stat(filepath.Join(f.d.Policy.Root, "var/log/big.log")); err != nil {
		t.Fatal("ran a command after the check recovered")
	}
	f.want(t, events.Detect, events.Propose, events.Error)
	f.at(27, "disk", 40)
	f.want(t, events.Detect, events.Propose, events.Error, events.Resolve)
}

func TestOneIncidentAtATime(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	n := len(f.kinds)
	f.at(11, "cpu", 99)
	f.at(60, "cpu", 99)
	if len(f.kinds) != n {
		t.Fatalf("cpu interrupted the disk incident: %v", f.kinds)
	}
}

func TestOperatorRetry(t *testing.T) {
	f := newFixture(t, Decision{Escalate: true}, repairWith("rm /var/log/big.log"))
	if err := f.d.Retry(1); !errors.Is(err, ErrNotEscalated) {
		t.Fatalf("retry with no incident: %v", err)
	}
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	if err := f.d.Retry(2); !errors.Is(err, ErrNotEscalated) {
		t.Fatalf("retry of the wrong incident: %v", err)
	}
	if err := f.d.Retry(1); err != nil {
		t.Fatal(err)
	}
	f.at(11, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Escalate, events.Tool, events.Propose, events.Execute)
	if !strings.Contains(f.briefings[1], "an operator asked for another try") {
		t.Fatalf("briefing: %s", f.briefings[1])
	}
	if err := f.d.Retry(1); !errors.Is(err, ErrNotEscalated) {
		t.Fatalf("retry while being handled: %v", err)
	}
}

func TestLowerFirst(t *testing.T) {
	for in, want := range map[string]string{"Disk / 40.0% used": "disk / 40.0% used", "CPU 4.0% busy": "CPU 4.0% busy", "OOM": "OOM", "": "", "x": "x"} {
		if got := lowerFirst(in); got != want {
			t.Errorf("lowerFirst(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEscalationDoesNotBlindOtherChecks(t *testing.T) {
	f := newFixture(t, Decision{Escalate: true}, repairWith("rm /var/log/big.log"))
	f.at(0, "memory", 95)
	f.at(30, "memory", 95) // opens incident 1, which the model escalates and stays over
	f.at(31, "disk", 95)
	f.at(41, "disk", 95)
	f.at(42, "memory", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Escalate,
		events.Detect, events.Tool, events.Propose, events.Execute)
	if err := f.d.Retry(1); !errors.Is(err, ErrBusy) {
		t.Fatalf("retry while incident 2 runs: %v", err)
	}
	f.at(43, "memory", 40)
	f.at(58, "memory", 40) // the parked incident closes once its check recovers
	if k := f.kinds[len(f.kinds)-1]; k != events.Resolve || f.data[len(f.data)-1][events.KeyIncident] != 1 {
		t.Fatalf("last event %s for incident %v", k, f.data[len(f.data)-1][events.KeyIncident])
	}
	if err := f.d.Retry(1); !errors.Is(err, ErrNotEscalated) {
		t.Fatalf("retry after it closed: %v", err)
	}
}

func TestFailureReasons(t *testing.T) {
	for err, want := range map[error]string{
		&llm.APIError{Status: 429}:                                   events.FailureRateLimited,
		&llm.APIError{Status: 400, Body: "tool_use_failed"}:          events.FailureMalformedReply,
		&llm.APIError{Status: 503}:                                   events.FailureProvider,
		fmt.Errorf("chat: %w", context.DeadlineExceeded):             events.FailureTimeout,
		&url.Error{Op: "Post", URL: "x", Err: errors.New("refused")}: events.FailureNetwork,
		fmt.Errorf("%w: 12 steps", ErrNoDecision):                    events.FailureNoDecision,
		errors.New("odd"):                                            events.FailureOther,
	} {
		if got := failure(err); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
}

func TestIncidentEventsKeepTheCheckedMetric(t *testing.T) {
	r := checks.Result{Summary: "1 of 2 containers failing", Data: map[string]any{checks.Failing: 1.0, "total": 2.0}}
	got := judged("containers", r)
	if len(got) != 1 || got[checks.Failing] != 1.0 {
		t.Errorf("got %v", got)
	}
}

// routed sets up a fast model and a stronger one; each investigation returns the
// next decision and remembers which model made it.
func (f *fixture) routed(decisions ...Decision) {
	f.d.Fast, f.d.Models = "fast", []string{"strong", "fast"}
	f.d.Investigate = func(_ context.Context, model, _, brief string, record RecordFunc) (Decision, error) {
		f.mu.Lock()
		f.used = append(f.used, model)
		f.briefings = append(f.briefings, brief)
		f.mu.Unlock()
		record(events.Tool, "list_processes", map[string]any{})
		dec := decisions[0]
		decisions = decisions[1:]
		dec.Usage = llm.Usage{Input: 100, Output: 20}
		return dec, nil
	}
}

type okRestart struct{}

func (okRestart) Restart(context.Context, string) error          { return nil }
func (okRestart) List(context.Context) ([]host.Container, error) { return nil, nil }

// Restarting a container can be undone, so a confident, low-risk one needs no second opinion.
func TestFastModelRepairsAlone(t *testing.T) {
	f := newFixture(t)
	f.d.Policy.Containers = okRestart{}
	f.routed(Decision{Diagnosis: "web hung", Command: "docker restart web", Confidence: 0.9, Risk: RiskLow})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
	if !slices.Equal(f.used, []string{"fast"}) || f.data[2][events.KeyModel] != "fast" {
		t.Fatalf("used %v, propose %v", f.used, f.data[2])
	}
}

func TestSecondOpinion(t *testing.T) {
	for name, fast := range map[string]Decision{
		"risky":     {Diagnosis: "hog", Command: "kill 1", Confidence: 0.95, Risk: RiskHigh, Reason: "it loops"},
		"unsure":    {Diagnosis: "hog", Command: "kill 1", Confidence: 0.5, Risk: RiskLow, Reason: "it loops"},
		"escalates": {Diagnosis: "unclear", Escalate: true, Confidence: 0.4, Reason: "no idea"},
		// Sure and calling it low risk, but deleting can't be undone.
		"irreversible": {Diagnosis: "log", Command: "rm /var/log/big.log", Confidence: 0.95, Risk: RiskLow, Reason: "it's huge"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.routed(fast, repairWith("rm /var/log/big.log"))
			f.at(0, "disk", 95)
			f.at(10, "disk", 95)
			f.want(t, events.Detect, events.Tool, events.Review, events.Tool, events.Propose, events.Execute)
			if !slices.Equal(f.used, []string{"fast", "strong"}) {
				t.Fatalf("used %v", f.used)
			}
			if r := f.data[2]; r[events.KeyModel] != "fast" || r[events.KeyCommand] != fast.Command || r[events.KeyInputTokens] != 100 ||
				!strings.HasPrefix(f.summaries[2], "Asked strong for a second opinion: ") {
				t.Fatalf("review %q: %v", f.summaries[2], r)
			}
			if p := f.data[4]; p[events.KeyModel] != "strong" || p["attempt"] != 1 {
				t.Fatalf("propose %v", p)
			}
			if b := f.briefings[1]; !strings.Contains(b, "A faster model (fast) investigated first. It concluded \""+fast.Diagnosis+"\"") ||
				!strings.Contains(b, fast.Reason) || !strings.Contains(b, "Alert from the disk check") {
				t.Fatalf("reviewer's briefing: %s", b)
			}
		})
	}
}

func TestFastModelActsAloneWithoutAReviewer(t *testing.T) {
	f := newFixture(t)
	f.routed(Decision{Diagnosis: "log", Command: "rm /var/log/big.log", Confidence: 0.5, Risk: RiskHigh})
	f.d.downUntil = map[string]time.Time{"strong": f.start.Add(time.Hour)}
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
}

type blockingRestart struct{ started, release chan struct{} }

func (blockingRestart) List(context.Context) ([]host.Container, error) { return nil, nil }

func (b blockingRestart) Restart(context.Context, string) error {
	close(b.started)
	<-b.release
	return nil
}

func TestSlowCommandDoesNotBlockOtherChecks(t *testing.T) {
	f := newFixture(t, Decision{Diagnosis: "web hung", Command: "docker restart web", Confidence: 0.9, Risk: RiskLow})
	r := blockingRestart{make(chan struct{}), make(chan struct{})}
	f.d.Policy.Containers = r
	f.feed(0, "disk", 95)
	f.feed(10, "disk", 95)
	<-r.started
	stepped := make(chan struct{})
	go func() {
		f.feed(11, "cpu", 99)
		f.feed(30, "disk", 95) // still running: no second attempt
		close(stepped)
	}()
	select {
	case <-stepped:
	case <-time.After(5 * time.Second):
		t.Fatal("readings blocked while the command ran")
	}
	close(r.release)
	f.d.Wait()
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute)
}

func TestStoppedInvestigationKeepsItsTokens(t *testing.T) {
	started := make(chan struct{})
	f := newFixture(t)
	f.d.Investigate = func(ctx context.Context, _, _, _ string, _ RecordFunc) (Decision, error) {
		close(started)
		<-ctx.Done()
		return Decision{Steps: 3, Usage: llm.Usage{Input: 900, Output: 40}}, ctx.Err()
	}
	f.feed(0, "disk", 95)
	f.feed(10, "disk", 95)
	<-started
	f.feed(12, "disk", 40)
	f.feed(27, "disk", 40)
	f.d.Wait()
	f.want(t, events.Detect, events.Resolve, events.Error)
	if d := f.data[2]; d[events.KeyInputTokens] != 900 || d[events.KeyModel] != "m" || d[events.KeyFailure] != nil {
		t.Fatalf("stopped investigation: %v", d)
	}
}

func TestShutdownIsNotAnOutage(t *testing.T) {
	f := newFixture(t)
	f.d.Models = []string{"a", "b"}
	f.failThen(&url.Error{Op: "Post", URL: "x", Err: context.Canceled})
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Error)
	if f.summaries[1] != "Investigation stopped: FieldMedic is shutting down" || f.d.downUntil["a"] != (time.Time{}) || len(f.notified) != 0 {
		t.Fatalf("summary %q, a down until %v, notified %v", f.summaries[1], f.d.downUntil["a"], f.notified)
	}
}

func TestEscalationCarriesTheReadingAndEvidence(t *testing.T) {
	var evidence []string
	for i := range 6 {
		evidence = append(evidence, fmt.Sprintf("probe%d {}:\nout%d", i, i))
	}
	f := newFixture(t, Decision{Escalate: true, Diagnosis: "unclear", Reason: "no safe fix", Evidence: evidence})
	f.at(0, "disk", 95)
	f.at(10, "disk", 96)
	if len(f.notified) != 1 {
		t.Fatalf("notified %v", f.notified)
	}
	e := f.notified[0]
	if e.Reading != "Disk / 96.0% used" || !slices.Equal(e.Evidence, evidence[2:]) {
		t.Fatalf("reading %q, evidence %q", e.Reading, e.Evidence)
	}
}

func TestQuietOpensNoIncidents(t *testing.T) {
	f := newFixture(t, repairWith("rm /var/log/big.log"))
	f.d.Quiet(f.start.Add(30*time.Second), "deploying")
	f.at(0, "disk", 95)
	f.at(10, "disk", 95) // over its window, but quiet
	if len(f.kinds) != 1 || f.kinds[0] != events.Quiet || !strings.HasSuffix(f.summaries[0], ": deploying") {
		t.Fatalf("events %v %q", f.kinds, f.summaries)
	}
	f.at(30, "disk", 95)
	f.want(t, events.Quiet, events.Detect, events.Tool, events.Propose, events.Execute)
}
