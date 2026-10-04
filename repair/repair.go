// Package repair turns a disk alert into an incident: ask the model for a fix, check
// it, run it, and verify on the next reading. After two failed attempts, escalate.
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
	Propose func(ctx context.Context, evidence string) (llm.Action, llm.Usage, error)
	Record  func(kind events.Kind, summary string, data map[string]any)
	Opened  int // incidents so far; set from history so numbering continues after a restart

	cur *incident
}

type incident struct {
	id       int
	start    time.Time
	attempts int
	ran      string // command waiting to be verified by the next reading
	last     string // how the previous attempt went, for the next prompt
	gaveUp   bool
}

// Step handles one disk check result.
func (d *Doctor) Step(ctx context.Context, r checks.Result) {
	used, _ := r.Data[checks.UsedPct].(float64)
	breaches := checks.Breaches("disk", r)
	inc := d.cur
	if len(breaches) == 0 {
		switch {
		case inc == nil:
		case inc.ran != "":
			secs := time.Since(inc.start).Round(100 * time.Millisecond).Seconds()
			d.record(events.Verify, fmt.Sprintf("Disk back to %.1f%%, repaired in %.1fs", used, secs),
				map[string]any{checks.UsedPct: used, "seconds": secs})
		default:
			d.record(events.Resolve, fmt.Sprintf("Disk back to %.1f%%, resolved without automated repair", used),
				map[string]any{checks.UsedPct: used})
		}
		d.cur = nil
		return
	}
	limit := breaches[0].Max
	if inc == nil {
		d.Opened++
		inc = &incident{id: d.Opened, start: time.Now()}
		d.cur = inc
		d.record(events.Detect, fmt.Sprintf("Disk %.1f%% used, over the %.0f%% limit", used, limit),
			map[string]any{"check": "disk", checks.UsedPct: used, "max": limit})
	}
	if inc.gaveUp {
		return
	}
	if inc.ran != "" {
		inc.last = fmt.Sprintf("%q ran, but disk is still %.1f%% used", inc.ran, used)
		inc.ran = ""
	}
	if inc.attempts == maxAttempts {
		d.escalate(fmt.Sprintf("Disk still %.1f%% used after %d attempts", used, maxAttempts))
		return
	}
	inc.attempts++
	d.attempt(ctx, used, limit)
}

func (d *Doctor) attempt(ctx context.Context, used, limit float64) {
	inc := d.cur
	ev, err := evidence(d.Sandbox, used, limit, inc.last)
	if err != nil {
		d.escalate("Cannot read the sandbox: " + err.Error())
		return
	}
	start := time.Now()
	a, usage, err := d.Propose(ctx, ev)
	data := map[string]any{"model": d.Model, "attempt": inc.attempts, "latency_ms": time.Since(start).Milliseconds(),
		"input_tokens": usage.Input, "output_tokens": usage.Output}
	if err != nil {
		d.record(events.Error, "model call failed: "+err.Error(), data)
		d.escalate("The model could not propose a repair")
		return
	}
	data["command"], data["cause_path"], data["confidence"], data["risk"], data["reason"] =
		a.Command, a.CausePath, a.Confidence, a.Risk, a.Reason
	d.record(events.Propose, a.Diagnosis, data)
	if a.Escalate || a.Command == "" {
		d.escalate("The model requested operator review: " + a.Reason)
		return
	}
	act, err := safety.Check(a.Command, d.Sandbox)
	if err != nil {
		d.record(events.Reject, "blocked: "+err.Error(), map[string]any{"command": a.Command, "reason": err.Error()})
		inc.last = fmt.Sprintf("%q was rejected by the safety check: %v", a.Command, err)
		return
	}
	d.record(events.Allow, "safety check passed", map[string]any{"command": a.Command})
	if err := safety.Run(act, d.Sandbox); err != nil {
		d.record(events.Error, "command failed: "+err.Error(), map[string]any{"command": a.Command})
		inc.last = fmt.Sprintf("%q failed: %v", a.Command, err)
		return
	}
	d.record(events.Execute, "ran "+a.Command, map[string]any{"command": a.Command})
	inc.ran = a.Command
}

// LastIncident returns the highest incident number in evs, so a restarted agent
// continues the numbering.
func LastIncident(evs []events.Event) int {
	n := 0
	for _, e := range evs {
		switch id := e.Data["incident"].(type) {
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
	data["incident"] = d.cur.id
	d.Record(kind, summary, data)
}
