// Package repair turns a sustained alert into an incident: investigate with the
// model, run the command it proposes, and verify with the next reading. After two
// failed attempts, escalate.
package repair

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/harness"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

const (
	maxAttempts        = 2
	investigateTimeout = 2 * time.Minute
)

// InvestigateFunc runs one investigation of check's alert. record tags events with the incident.
type InvestigateFunc func(ctx context.Context, check, briefing string, record harness.RecordFunc) (harness.Decision, error)

type Doctor struct {
	Policy      safety.Policy
	Model       string
	Sustain     int // readings over the limit before an incident opens, so a brief spike costs no model call
	Investigate InvestigateFunc
	Record      harness.RecordFunc
	Notify      func(Escalation) // optional; runs in the background
	Opened      int              // incidents so far; set from history so numbering continues after a restart

	mu     sync.Mutex
	wg     sync.WaitGroup
	cur    *incident
	streak map[string]int // consecutive readings over the limit, by check
}

type incident struct {
	id       int
	check    string
	start    time.Time
	attempts int
	history  []string // how each attempt went, for the next briefing
	ran      string   // command waiting to be verified by the next reading
	busy     bool     // an investigation is running
	cancel   context.CancelFunc
	gaveUp   bool
}

// Step handles one check result without blocking: investigations run in the
// background while readings keep coming. One incident runs at a time.
func (d *Doctor) Step(ctx context.Context, check string, r checks.Result) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cur != nil && d.cur.check != check {
		return
	}
	breaches := checks.Breaches(check, r)
	if len(breaches) == 0 {
		delete(d.streak, check)
		if d.cur != nil {
			d.close(r)
		}
		return
	}
	limit := breaches[0].Threshold
	if d.cur == nil {
		if d.streak == nil {
			d.streak = map[string]int{}
		}
		if d.streak[check]++; d.streak[check] < d.Sustain {
			return
		}
		d.Opened++
		d.cur = &incident{id: d.Opened, check: check, start: time.Now()}
		d.record(d.cur, events.Detect, fmt.Sprintf("%s, over the %s limit", r.Summary, limit),
			map[string]any{events.KeyCheck: check, checks.UsedPct: r.Data[checks.UsedPct], "max": limit.Max})
	}
	inc := d.cur
	if inc.busy || inc.gaveUp {
		return
	}
	if inc.ran != "" {
		inc.history = append(inc.history, fmt.Sprintf("attempt %d ran %q, but the alert persists: %s", inc.attempts, inc.ran, r.Summary))
		inc.ran = ""
	}
	if inc.attempts == maxAttempts {
		d.escalate(inc, fmt.Sprintf("Still over the limit after %d attempts: %s", maxAttempts, r.Summary), nil)
		return
	}
	inc.attempts++
	inc.busy = true
	ctx, cancel := context.WithTimeout(ctx, investigateTimeout)
	inc.cancel = cancel
	d.wg.Add(1)
	go d.attempt(ctx, cancel, inc, briefing(check, r, limit, inc.history))
}

// Wait blocks until running investigations finish.
func (d *Doctor) Wait() { d.wg.Wait() }

var ErrNotEscalated = errors.New("incident is not open and escalated")

// Retry gives an escalated incident a fresh set of attempts, starting with the
// next reading. The earlier attempts stay in the briefing.
func (d *Doctor) Retry(id int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cur == nil || d.cur.id != id || !d.cur.gaveUp {
		return fmt.Errorf("%w: %d", ErrNotEscalated, id)
	}
	d.cur.gaveUp, d.cur.attempts = false, 0
	d.cur.history = append(d.cur.history, "the incident was escalated and an operator asked for another try")
	return nil
}

// close ends the incident once its check is back under the limit, abandoning any
// investigation still running: there is nothing left to fix.
func (d *Doctor) close(r checks.Result) {
	inc := d.cur
	if inc.cancel != nil {
		inc.cancel()
	}
	data := map[string]any{checks.UsedPct: r.Data[checks.UsedPct]}
	if inc.ran != "" {
		secs := time.Since(inc.start).Round(100 * time.Millisecond).Seconds()
		data["seconds"] = secs
		d.record(inc, events.Verify, fmt.Sprintf("Fixed in %.1fs: now %s", secs, lowerFirst(r.Summary)), data)
	} else {
		d.record(inc, events.Resolve, "Back under the limit without a fix: now "+lowerFirst(r.Summary), data)
	}
	d.cur = nil
}

func (d *Doctor) attempt(ctx context.Context, cancel context.CancelFunc, inc *incident, brief string) {
	defer d.wg.Done()
	defer cancel()
	start := time.Now()
	dec, err := d.Investigate(ctx, inc.check, brief, func(kind events.Kind, summary string, data map[string]any) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.cur == inc {
			d.record(inc, kind, summary, data)
		}
	})

	d.mu.Lock()
	defer d.mu.Unlock()
	inc.busy = false
	if d.cur != inc {
		return // closed while we were investigating
	}
	data := map[string]any{
		events.KeyModel:        d.Model,
		events.KeyInputTokens:  dec.Usage.Input,
		events.KeyOutputTokens: dec.Usage.Output,
		events.KeyCommand:      dec.Command,
		"attempt":              inc.attempts,
		"steps":                dec.Steps,
		"latency_ms":           time.Since(start).Milliseconds(),
		"cause":                dec.Cause,
		"confidence":           dec.Confidence,
		"risk":                 dec.Risk,
		"reason":               dec.Reason,
		"thinking":             dec.Thinking,
		"next_steps":           dec.NextSteps,
	}
	if err != nil {
		data["err"] = err.Error()
		d.record(inc, events.Error, "Investigation failed: "+err.Error(), data)
		d.escalate(inc, "The investigation could not reach a decision: "+err.Error(), nil)
		return
	}
	d.record(inc, events.Propose, dec.Diagnosis, data)
	if dec.Escalate {
		d.escalate(inc, "The model requested operator review: "+dec.Reason, &dec)
		return
	}
	act, err := d.Policy.Check(dec.Command) // checked in the loop too; this is the last word
	if err == nil {
		err = d.Policy.Run(ctx, act)
	}
	if err != nil {
		d.record(inc, events.Error, "Command failed: "+err.Error(), map[string]any{events.KeyCommand: dec.Command})
		inc.history = append(inc.history, fmt.Sprintf("attempt %d: %q failed: %v", inc.attempts, dec.Command, err))
		return
	}
	d.record(inc, events.Execute, "Ran "+dec.Command, map[string]any{events.KeyCommand: dec.Command})
	inc.ran = dec.Command
}

func briefing(check string, r checks.Result, limit checks.Threshold, history []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Alert from the %s check at %s: %s (limit %s). It has stayed over the limit for several readings.\n",
		check, time.Now().UTC().Format(time.RFC3339), r.Summary, limit)
	for _, h := range history {
		b.WriteString("Earlier, " + h + ".\n")
	}
	return b.String()
}

// lowerFirst lets a check summary ("Disk / 40.0% used") continue a sentence,
// leaving names such as "CPU" alone.
func lowerFirst(s string) string {
	if len(s) > 1 && unicode.IsUpper(rune(s[0])) && !unicode.IsUpper(rune(s[1])) {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

// LastIncident returns the highest incident number in evs, so a restarted agent
// continues the numbering.
func LastIncident(evs []events.Event) int {
	n := 0
	for _, e := range evs {
		switch id := e.Data[events.KeyIncident].(type) {
		case int:
			n = max(n, id)
		case float64: // replayed from JSON
			n = max(n, int(id))
		}
	}
	return n
}

// escalate hands the incident to the operator. dec, when the model chose to
// escalate, carries its diagnosis and suggested next steps.
func (d *Doctor) escalate(inc *incident, reason string, dec *harness.Decision) {
	e := Escalation{Incident: inc.id, Check: inc.check, Reason: reason, History: inc.history}
	if dec != nil {
		e.Diagnosis, e.NextSteps = dec.Diagnosis, dec.NextSteps
	}
	d.record(inc, events.Escalate, reason, map[string]any{"reason": reason, "diagnosis": e.Diagnosis, "next_steps": e.NextSteps})
	inc.gaveUp = true
	if d.Notify != nil {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.Notify(e)
		}()
	}
}

// Escalation is what the operator is told when FieldMedic gives up.
type Escalation struct {
	Incident  int      `json:"incident"`
	Check     string   `json:"check"`
	Reason    string   `json:"reason"`
	Diagnosis string   `json:"diagnosis,omitempty"`
	NextSteps []string `json:"next_steps,omitempty"`
	History   []string `json:"history,omitempty"`
}

// record tags every event with its incident so the dashboard can group them.
func (d *Doctor) record(inc *incident, kind events.Kind, summary string, data map[string]any) {
	data[events.KeyIncident] = inc.id
	d.Record(kind, summary, data)
}
