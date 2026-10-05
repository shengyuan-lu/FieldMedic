// Package repair turns a sustained alert into an incident: investigate with the
// model, run the command it proposes, and verify that the check stays back under
// its limit. After two failed attempts, escalate.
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

	// clearFor is how long a check must stay under its limit before its incident
	// closes, so one good reading in a bad patch doesn't count as a fix. A dip
	// shorter than this doesn't restart the wait before an incident opens either.
	clearFor = 15 * time.Second
)

// InvestigateFunc runs one investigation of check's alert. record tags events with the incident.
type InvestigateFunc func(ctx context.Context, check, briefing string, record harness.RecordFunc) (harness.Decision, error)

type Doctor struct {
	Policy      safety.Policy
	Model       string
	Investigate InvestigateFunc
	Record      harness.RecordFunc
	Notify      func(Escalation) // optional; runs in the background
	Opened      int              // incidents so far; set from history so numbering continues after a restart
	Now         func() time.Time // the clock; nil means time.Now

	mu      sync.Mutex
	wg      sync.WaitGroup
	cur     *incident
	windows map[string]*window // by check
}

// window is when a check last went over its limit and when it last came back
// under; each is zero while the check is on the other side.
type window struct{ over, under time.Time }

type incident struct {
	id       int
	check    string
	start    time.Time
	attempts int
	history  []string  // how each attempt went, for the next briefing
	ran      string    // command waiting to be verified
	ranAt    time.Time // when it ran
	busy     bool      // an investigation is running
	cancel   context.CancelFunc
	gaveUp   bool
}

// Step handles one check result without blocking: investigations run in the
// background while readings keep coming. One incident runs at a time.
func (d *Doctor) Step(ctx context.Context, check string, r checks.Result) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.windows == nil {
		d.windows = map[string]*window{}
	}
	w := d.windows[check]
	if w == nil {
		w = &window{}
		d.windows[check] = w
	}
	breaches := checks.Breaches(check, r)
	if len(breaches) == 0 {
		if w.under.IsZero() {
			w.under = now
		}
		if now.Sub(w.under) < clearFor {
			return
		}
		w.over = time.Time{}
		if d.cur != nil && d.cur.check == check {
			d.close(r, w.under)
		}
		return
	}
	w.under = time.Time{}
	if w.over.IsZero() {
		w.over = now
	}
	if d.cur != nil && d.cur.check != check {
		return
	}
	limit := breaches[0].Threshold
	if d.cur == nil {
		if now.Sub(w.over) < limit.For {
			return
		}
		d.Opened++
		d.cur = &incident{id: d.Opened, check: check, start: now}
		d.record(d.cur, events.Detect, fmt.Sprintf("%s, over the %s limit", r.Summary, limit),
			map[string]any{events.KeyCheck: check, checks.UsedPct: r.Data[checks.UsedPct], "max": limit.Max})
	}
	inc := d.cur
	if inc.busy || inc.gaveUp {
		return
	}
	if inc.ran != "" {
		// A repair takes a moment to show: a reading may have been taken before the
		// command ran, and averages such as load fall gradually.
		if now.Sub(inc.ranAt) < max(limit.For, clearFor) {
			return
		}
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
	go d.attempt(ctx, cancel, inc, briefing(check, r, limit, now.Sub(w.over), inc.history))
}

func (d *Doctor) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Wait blocks until running investigations finish.
func (d *Doctor) Wait() { d.wg.Wait() }

var ErrNotEscalated = errors.New("incident is not open and escalated")

// errRecovered stops a command whose problem may be gone: the incident stays
// open until the check has been under its limit for clearFor, and the model can
// finish deciding in that time.
var errRecovered = errors.New("not run: the check went back under its limit while the model was deciding")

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

// close ends the incident once its check has stayed under the limit for clearFor,
// abandoning any investigation still running: there is nothing left to fix. fixed
// is when the check went back under.
func (d *Doctor) close(r checks.Result, fixed time.Time) {
	inc := d.cur
	if inc.cancel != nil {
		inc.cancel()
	}
	data := map[string]any{checks.UsedPct: r.Data[checks.UsedPct]}
	if inc.ran != "" {
		secs := fixed.Sub(inc.start).Round(100 * time.Millisecond).Seconds()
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
	if err == nil && !d.windows[inc.check].under.IsZero() {
		err = errRecovered
	}
	if err == nil {
		err = d.Policy.Run(ctx, act)
	}
	if err != nil {
		d.record(inc, events.Error, "Command failed: "+err.Error(), map[string]any{events.KeyCommand: dec.Command})
		inc.history = append(inc.history, fmt.Sprintf("attempt %d: %q failed: %v", inc.attempts, dec.Command, err))
		return
	}
	d.record(inc, events.Execute, "Ran "+dec.Command, map[string]any{events.KeyCommand: dec.Command})
	inc.ran, inc.ranAt = dec.Command, d.now()
}

func briefing(check string, r checks.Result, limit checks.Threshold, over time.Duration, history []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Alert from the %s check at %s: %s (limit %s). It has been over the limit for %s.\n",
		check, time.Now().UTC().Format(time.RFC3339), r.Summary, limit, over.Round(time.Second))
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
