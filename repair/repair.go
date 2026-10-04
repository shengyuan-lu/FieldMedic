// Package repair turns a sustained alert into an incident: ask the model for a fix,
// check it, run it, and verify with the next reading. After two failed attempts, escalate.
package repair

import (
	"context"
	"fmt"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

const maxAttempts = 2

type Doctor struct {
	Sandbox string
	Model   string
	Sustain int // readings over the limit before an incident opens, so a brief spike costs no model call
	Propose func(ctx context.Context, evidence string) (llm.Action, llm.Usage, error)
	Record  func(kind events.Kind, summary string, data map[string]any)
	Opened  int // incidents so far; set from history so numbering continues after a restart

	cur    *incident
	streak map[string]int // consecutive readings over the limit, by check
}

type incident struct {
	id       int
	check    string
	start    time.Time
	attempts int
	ran      string // command waiting to be verified by the next reading
	last     string // how the previous attempt went, for the next prompt
	gaveUp   bool
}

// Step handles one check result. One incident runs at a time; other checks wait.
func (d *Doctor) Step(ctx context.Context, check string, r checks.Result) {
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
	limit := breaches[0].Max
	if d.cur == nil {
		if d.streak == nil {
			d.streak = map[string]int{}
		}
		if d.streak[check]++; d.streak[check] < d.Sustain {
			return
		}
		d.Opened++
		d.cur = &incident{id: d.Opened, check: check, start: time.Now()}
		d.record(events.Detect, fmt.Sprintf("%s, over the %.0f%% limit", r.Summary, limit),
			map[string]any{events.KeyCheck: check, checks.UsedPct: r.Data[checks.UsedPct], "max": limit})
	}
	inc := d.cur
	if inc.gaveUp {
		return
	}
	if inc.ran != "" {
		inc.last = fmt.Sprintf("%q ran, but now: %s", inc.ran, r.Summary)
		inc.ran = ""
	}
	if inc.attempts == maxAttempts {
		d.escalate(fmt.Sprintf("Still over the limit after %d attempts: %s", maxAttempts, r.Summary))
		return
	}
	inc.attempts++
	d.attempt(ctx, r, limit)
}

// close ends the incident once its check is back under the limit.
func (d *Doctor) close(r checks.Result) {
	data := map[string]any{checks.UsedPct: r.Data[checks.UsedPct]}
	if d.cur.ran != "" {
		secs := time.Since(d.cur.start).Round(100 * time.Millisecond).Seconds()
		data["seconds"] = secs
		d.record(events.Verify, fmt.Sprintf("%s, repaired in %.1fs", r.Summary, secs), data)
	} else {
		d.record(events.Resolve, r.Summary+", resolved without automated repair", data)
	}
	d.cur = nil
}

func (d *Doctor) attempt(ctx context.Context, r checks.Result, limit float64) {
	inc := d.cur
	ev, err := evidence(d.Sandbox, inc.check, r.Summary, limit, inc.last)
	if err != nil {
		d.escalate("Cannot read the sandbox: " + err.Error())
		return
	}
	start := time.Now()
	a, usage, err := d.Propose(ctx, ev)
	data := map[string]any{
		events.KeyModel:        d.Model,
		events.KeyInputTokens:  usage.Input,
		events.KeyOutputTokens: usage.Output,
		"attempt":              inc.attempts,
		"latency_ms":           time.Since(start).Milliseconds(),
	}
	if err != nil {
		d.record(events.Error, "Model call failed: "+err.Error(), data)
		d.escalate("The model could not propose a repair")
		return
	}
	data[events.KeyCommand] = a.Command
	data["cause_path"] = a.CausePath
	data["confidence"] = a.Confidence
	data["risk"] = a.Risk
	data["reason"] = a.Reason
	d.record(events.Propose, a.Diagnosis, data)
	if a.Escalate || a.Command == "" {
		d.escalate("The model requested operator review: " + a.Reason)
		return
	}
	act, err := safety.Check(a.Command, d.Sandbox)
	if err != nil {
		d.record(events.Reject, "Blocked: "+err.Error(), map[string]any{events.KeyCommand: a.Command, "reason": err.Error()})
		inc.last = fmt.Sprintf("%q was rejected by the safety check: %v", a.Command, err)
		return
	}
	d.record(events.Allow, "Safety check passed", map[string]any{events.KeyCommand: a.Command})
	if err := safety.Run(act, d.Sandbox); err != nil {
		d.record(events.Error, "Command failed: "+err.Error(), map[string]any{events.KeyCommand: a.Command})
		inc.last = fmt.Sprintf("%q failed: %v", a.Command, err)
		return
	}
	d.record(events.Execute, "Ran "+a.Command, map[string]any{events.KeyCommand: a.Command})
	inc.ran = a.Command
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

func (d *Doctor) escalate(reason string) {
	d.record(events.Escalate, reason, map[string]any{"reason": reason})
	d.cur.gaveUp = true
}

// record tags every event with its incident so the dashboard can group them.
func (d *Doctor) record(kind events.Kind, summary string, data map[string]any) {
	data[events.KeyIncident] = d.cur.id
	d.Record(kind, summary, data)
}
