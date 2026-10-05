package repair

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/harness"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

type fixture struct {
	d         *Doctor
	mu        sync.Mutex
	kinds     []events.Kind
	data      []map[string]any
	briefings []string
	notified  []Escalation
	start     time.Time
	now       time.Time
}

// newFixture returns a Doctor over a sandbox holding big.log. Each investigation
// returns the next decision; "SB" in a command stands for the sandbox.
func newFixture(t *testing.T, decisions ...harness.Decision) *fixture {
	f := &fixture{now: time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)}
	start := f.now
	sb := t.TempDir()
	os.WriteFile(filepath.Join(sb, "big.log"), make([]byte, 4096), 0o644)
	f.d = &Doctor{
		Policy: safety.Policy{Sandbox: sb},
		Model:  "m",
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
		Investigate: func(_ context.Context, _, brief string, record harness.RecordFunc) (harness.Decision, error) {
			f.mu.Lock()
			f.briefings = append(f.briefings, brief)
			f.mu.Unlock()
			record(events.Tool, "list_processes", map[string]any{"tool": "list_processes"})
			if len(decisions) == 0 {
				return harness.Decision{Usage: llm.Usage{Input: 5}}, harness.ErrNoDecision
			}
			dec := decisions[0]
			decisions = decisions[1:]
			dec.Command = strings.ReplaceAll(dec.Command, "SB", sb)
			dec.Usage = llm.Usage{Input: 100, Output: 20}
			return dec, nil
		},
		Record: func(k events.Kind, _ string, data map[string]any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if data[events.KeyIncident] == nil {
				t.Errorf("%s event without incident", k)
			}
			f.kinds = append(f.kinds, k)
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

func repairWith(cmd string) harness.Decision {
	return harness.Decision{Diagnosis: "log filled the disk", Command: cmd, Confidence: 0.9, Risk: harness.RiskLow, Thinking: "big.log is huge"}
}

func TestRepairsAndVerifies(t *testing.T) {
	f := newFixture(t, repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	if _, err := os.Stat(filepath.Join(f.d.Policy.Sandbox, "big.log")); !errors.Is(err, os.ErrNotExist) {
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
	if got := f.data[4]["seconds"]; got != 2.0 { // detected at 10s, back under at 12s
		t.Fatalf("time to repair %v, want 2", got)
	}
}

func TestModelEscalates(t *testing.T) {
	f := newFixture(t, harness.Decision{Diagnosis: "dnf refresh", Escalate: true, Reason: "finishes on its own", NextSteps: []string{"wait"}})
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
	f := newFixture(t, repairWith("truncate -s 0 SB/big.log"), repairWith("rm SB/big.log"))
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
	f := newFixture(t, repairWith("kill 99999999"), repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(11, "disk", 95) // nothing ran, so nothing to wait for
	f.want(t, events.Detect, events.Tool, events.Propose, events.Error, events.Tool, events.Propose, events.Execute)
	if !strings.Contains(f.briefings[1], `"kill 99999999" failed`) {
		t.Fatalf("second briefing: %s", f.briefings[1])
	}
}

func TestInvestigationErrorEscalates(t *testing.T) {
	f := newFixture(t)
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.want(t, events.Detect, events.Tool, events.Error, events.Escalate)
	if f.data[2][events.KeyInputTokens] != 5 {
		t.Fatalf("tokens of a failed investigation should still count: %v", f.data[2])
	}
}

func TestRecoveryCancelsInvestigation(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	f := newFixture(t)
	f.d.Investigate = func(ctx context.Context, _, _ string, record harness.RecordFunc) (harness.Decision, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		record(events.Tool, "late", map[string]any{}) // after close: dropped
		return repairWith("rm " + filepath.Join(f.d.Policy.Sandbox, "big.log")), nil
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
	if _, err := os.Stat(filepath.Join(f.d.Policy.Sandbox, "big.log")); err != nil {
		t.Fatal("ran a command for an incident that had already cleared")
	}
}

func TestNewIncidentAfterEscalation(t *testing.T) {
	f := newFixture(t, harness.Decision{Escalate: true}, repairWith("rm SB/big.log"))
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
	f := newFixture(t, repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(9, "disk", 95)
	f.want(t) // a spike
	f.at(10, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

func TestBriefDipKeepsTheWindow(t *testing.T) {
	f := newFixture(t, repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(4, "disk", 40) // under for less than clearFor
	f.at(10, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

func TestLongDipRestartsTheWindow(t *testing.T) {
	f := newFixture(t, repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(1, "disk", 40)
	f.at(16, "disk", 40) // under for clearFor: back to normal
	f.at(17, "disk", 95)
	f.at(26, "disk", 95)
	f.want(t)
	f.at(27, "disk", 95)
	if len(f.kinds) == 0 || f.kinds[0] != events.Detect {
		t.Fatalf("got %v", f.kinds)
	}
}

// A reading taken just before a repair ran still shows the problem; it must not
// count as the repair failing (incident 41 on the droplet).
func TestStaleReadingAfterRepair(t *testing.T) {
	f := newFixture(t, repairWith("truncate -s 0 SB/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	f.at(11, "disk", 95)
	f.at(12, "disk", 40)
	f.at(27, "disk", 40)
	f.want(t, events.Detect, events.Tool, events.Propose, events.Execute, events.Verify)
}

func TestOneGoodReadingDoesNotClose(t *testing.T) {
	f := newFixture(t, repairWith("truncate -s 0 SB/big.log"))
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
	f.d.Investigate = func(context.Context, string, string, harness.RecordFunc) (harness.Decision, error) {
		<-release
		return repairWith("rm " + filepath.Join(f.d.Policy.Sandbox, "big.log")), nil
	}
	f.feed(0, "disk", 95)
	f.feed(10, "disk", 95)
	f.feed(12, "disk", 40) // recovered while the model decides
	close(release)
	f.d.Wait()
	if _, err := os.Stat(filepath.Join(f.d.Policy.Sandbox, "big.log")); err != nil {
		t.Fatal("ran a command after the check recovered")
	}
	f.want(t, events.Detect, events.Propose, events.Error)
	f.at(27, "disk", 40)
	f.want(t, events.Detect, events.Propose, events.Error, events.Resolve)
}

func TestOneIncidentAtATime(t *testing.T) {
	f := newFixture(t, repairWith("rm SB/big.log"))
	f.at(0, "disk", 95)
	f.at(10, "disk", 95)
	n := len(f.kinds)
	f.at(11, "cpu", 99)
	f.at(60, "cpu", 99)
	if len(f.kinds) != n {
		t.Fatalf("cpu interrupted the disk incident: %v", f.kinds)
	}
}

func TestLastIncident(t *testing.T) {
	evs := []events.Event{{Data: map[string]any{events.KeyIncident: 2.0}}, {}, {Data: map[string]any{events.KeyIncident: 5}}}
	if got := LastIncident(evs); got != 5 {
		t.Fatalf("got %d", got)
	}
}

func TestOperatorRetry(t *testing.T) {
	f := newFixture(t, harness.Decision{Escalate: true}, repairWith("rm SB/big.log"))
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
