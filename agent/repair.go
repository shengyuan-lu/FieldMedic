package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

const (
	maxAttempts = 2

	// clearFor is how long a check must stay under its limit before its incident
	// closes, so one good reading in a bad patch doesn't count as a fix. A dip
	// shorter than this doesn't restart the wait before an incident opens either.
	clearFor = 15 * time.Second
)

// InvestigateTimeout bounds one investigation, retries and rate-limit waits included.
const InvestigateTimeout = 2 * time.Minute

// InvestigateFunc runs one investigation of check's alert. record tags events with the incident.
type InvestigateFunc func(ctx context.Context, model, check, briefing string, record RecordFunc) (Decision, error)

type Doctor struct {
	Policy safety.Policy
	// Models in order of preference; one that is rate limited or unreachable is skipped until it's back.
	Models      []string
	Fast        string // if set, investigates first; see SecondOpinion
	Version     string // of this agent, kept with every incident event
	Investigate InvestigateFunc
	Record      RecordFunc
	Notify      func(Escalation) // optional; runs in the background
	Opened      int              // incidents so far; set from history so numbering continues after a restart
	Now         func() time.Time // the clock; nil means time.Now

	mu        sync.Mutex
	wg        sync.WaitGroup
	downUntil map[string]time.Time // by model: not asked before then, as it was rate limited or unreachable
	quiet     time.Time            // no new incidents before then: a deploy or a fresh start
	cur       *incident
	parked    map[string]*incident // escalated, by check: open until it recovers or an operator retries
	windows   map[string]*window   // by check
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
	reading  string   // the latest reading while over the limit
	evidence []string // what the last investigation's tools returned
}

// Step handles one check result without blocking: investigations run in the
// background while readings keep coming. One incident runs at a time; an
// escalated one is parked, so it doesn't hold up the others.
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
			d.close(d.cur, r, w.under)
			d.cur = nil
		}
		if inc := d.parked[check]; inc != nil {
			d.close(inc, r, w.under)
			delete(d.parked, check)
		}
		return
	}
	w.under = time.Time{}
	if w.over.IsZero() {
		w.over = now
	}
	if d.parked[check] != nil || d.cur != nil && d.cur.check != check {
		return
	}
	limit := breaches[0].Threshold
	if d.cur == nil {
		if now.Sub(w.over) < limit.For || now.Before(d.quiet) {
			return
		}
		d.Opened++
		d.cur = &incident{id: d.Opened, check: check, start: now}
		data := judged(check, r)
		data[events.KeyMax] = limit.Max
		d.record(d.cur, events.Detect, fmt.Sprintf("%s, over the %s limit", r.Summary, limit), data)
	}
	inc := d.cur
	inc.reading = r.Summary
	if inc.busy {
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
		d.escalate(inc, fmt.Sprintf("Not fixed after %d attempts: %s", maxAttempts, r.Summary), nil)
		return
	}
	model, ok := d.next(now)
	if !ok {
		return
	}
	reviewer := ""
	if model == d.Fast {
		reviewer, _ = d.available(now, d.Fast)
	}
	inc.attempts++
	inc.busy = true
	ctx, cancel := context.WithCancel(ctx)
	inc.cancel = cancel
	d.wg.Add(1)
	go d.attempt(ctx, cancel, inc, model, reviewer, briefing(check, r, limit, now, now.Sub(w.over), inc.history))
}

// Quiet opens no new incidents until then, for a deploy or while a fresh start
// settles: both load the machine for a while in ways that need no repair.
// Incidents already open carry on.
func (d *Doctor) Quiet(until time.Time, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.quiet = until
	d.Record(events.Quiet, fmt.Sprintf("No new incidents until %s: %s", until.Local().Format(time.TimeOnly), why), map[string]any{})
}

// next is the model to start an investigation with: the fast one if it may be asked now.
func (d *Doctor) next(now time.Time) (string, bool) {
	if d.Fast != "" && !now.Before(d.downUntil[d.Fast]) {
		return d.Fast, true
	}
	return d.available(now, "")
}

// All is every model the Doctor may ask, each once.
func (d *Doctor) All() []string {
	if d.Fast == "" || slices.Contains(d.Models, d.Fast) {
		return d.Models
	}
	return append(slices.Clip(d.Models), d.Fast)
}

// available is the first model other than skip that may be asked now.
func (d *Doctor) available(now time.Time, skip string) (string, bool) {
	for _, m := range d.Models {
		if m != skip && !now.Before(d.downUntil[m]) {
			return m, true
		}
	}
	return "", false
}

// soonest is the model that will be back first, and when.
func (d *Doctor) soonest() (model string, at time.Time) {
	for _, m := range d.All() {
		if model == "" || d.downUntil[m].Before(at) {
			model, at = m, d.downUntil[m]
		}
	}
	return model, at
}

func (d *Doctor) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Doctor) Wait() { d.wg.Wait() }

var (
	ErrNotEscalated = errors.New("incident is not open and escalated")
	ErrBusy         = errors.New("another incident is being handled")
)

// errRecovered: the model can finish deciding during the clearFor wait, when its
// problem may already be gone.
var errRecovered = errors.New("not run: the check went back under its limit while the model was deciding")

// Retry gives an escalated incident a fresh set of attempts, starting with the
// next reading. The earlier attempts stay in the briefing.
func (d *Doctor) Retry(id int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var inc *incident
	for _, p := range d.parked {
		if p.id == id {
			inc = p
		}
	}
	if inc == nil {
		return fmt.Errorf("%w: %d", ErrNotEscalated, id)
	}
	if d.cur != nil {
		return fmt.Errorf("%w: incident %d", ErrBusy, d.cur.id)
	}
	delete(d.parked, inc.check)
	inc.attempts = 0
	inc.history = append(inc.history, "the incident was escalated and an operator asked for another try")
	d.cur = inc
	return nil
}

// close ends inc and abandons any investigation still running. fixed is when the
// check went back under the limit. The caller forgets inc.
func (d *Doctor) close(inc *incident, r checks.Result, fixed time.Time) {
	if inc.cancel != nil {
		inc.cancel()
	}
	data := judged(inc.check, r)
	if inc.ran != "" {
		secs := fixed.Sub(inc.start).Round(100 * time.Millisecond).Seconds()
		data[events.KeySeconds] = secs
		d.record(inc, events.Verify, fmt.Sprintf("Fixed in %.1fs: now %s", secs, lowerFirst(r.Summary)), data)
	} else {
		d.record(inc, events.Resolve, "Back under the limit without a fix: now "+lowerFirst(r.Summary), data)
	}
}

func (d *Doctor) attempt(ctx context.Context, cancel context.CancelFunc, inc *incident, model, reviewer, brief string) {
	defer d.wg.Done()
	defer cancel()
	defer func() {
		d.mu.Lock()
		inc.busy = false
		d.mu.Unlock()
	}()
	var took time.Duration
	ask := func(model, brief string) (Decision, error) {
		dec, t, err := d.investigate(ctx, inc, model, brief)
		took = t
		return dec, err
	}
	fast := model
	model, dec, err := SecondOpinion(fast, reviewer, brief, ask, func(first Decision) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.cur == inc {
			d.record(inc, events.Review, fmt.Sprintf("Asked %s for a second opinion: %s %s", reviewer, fast, stance(first)), decisionData(inc, fast, first, took))
		}
	})
	act, ok := d.decide(inc, model, dec, took, err)
	if !ok {
		return
	}
	// Unlocked, as a container restart can be slow; busy stops another attempt meanwhile.
	err = d.Policy.Run(ctx, act)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		inc.ran = ""
		d.failed(inc, dec.Command, err)
		return
	}
	d.record(inc, events.Execute, "Ran "+dec.Command, map[string]any{events.KeyCommand: dec.Command})
}

// decide records how the investigation ended and returns the action to run, if any.
func (d *Doctor) decide(inc *incident, model string, dec Decision, took time.Duration, err error) (safety.Action, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	data := decisionData(inc, model, dec, took)
	if d.cur != inc { // closed while we were investigating
		if dec.Usage != (llm.Usage{}) {
			d.record(inc, events.Error, "Stopped investigating: the check went back under its limit", data) // so its tokens count
		}
		return safety.Action{}, false
	}
	if errors.Is(err, context.Canceled) { // FieldMedic is stopping, say for a deploy; the model is fine
		d.record(inc, events.Error, "Investigation stopped: FieldMedic is shutting down", data)
		return safety.Action{}, false
	}
	if err != nil {
		data[events.KeyError] = err.Error()
		data[events.KeyFailure] = failure(err)
		if wait, ok := modelDown(err); ok {
			// Not the model's judgement, so it costs no attempt and pages no one.
			inc.attempts--
			now := d.now()
			if d.downUntil == nil {
				d.downUntil = map[string]time.Time{}
			}
			d.downUntil[model] = now.Add(wait)
			d.record(inc, events.Error, d.downSummary(model, err, wait, now), data)
			return safety.Action{}, false
		}
		summary := failureSummary(err)
		d.record(inc, events.Error, summary, data)
		if failure(err) == events.FailureProvider {
			d.escalate(inc, summary, nil) // a bad key or model name fails the same way every time
		} else {
			inc.history = append(inc.history, fmt.Sprintf("attempt %d ended without a decision: %s", inc.attempts, lowerFirst(summary)))
		}
		return safety.Action{}, false
	}
	inc.evidence = dec.Evidence
	if dec.Command != "" {
		data[events.KeyChecks] = d.Policy.Explain(dec.Command)
	}
	d.record(inc, events.Propose, dec.Diagnosis, data)
	if dec.Escalate {
		d.escalate(inc, "The model asked for human attention: "+dec.Reason, &dec)
		return safety.Action{}, false
	}
	act, err := d.Policy.Check(dec.Command) // checked in the loop too; this is the last word
	if err == nil && !d.windows[inc.check].under.IsZero() {
		inc.attempts-- // one good reading isn't the model's fault; ask again if the alert holds
		err = errRecovered
	}
	if err != nil {
		d.failed(inc, dec.Command, err)
		return safety.Action{}, false
	}
	inc.ran, inc.ranAt = dec.Command, d.now() // so the incident closing during a slow command counts as a fix
	return act, true
}

func (d *Doctor) failed(inc *incident, cmd string, err error) {
	d.record(inc, events.Error, "Command failed: "+err.Error(), map[string]any{events.KeyCommand: cmd})
	inc.history = append(inc.history, fmt.Sprintf("attempt %d: %q failed: %v", inc.attempts, cmd, err))
}

// investigate records events only while inc is current.
func (d *Doctor) investigate(ctx context.Context, inc *incident, model, brief string) (Decision, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, InvestigateTimeout)
	defer cancel()
	start := time.Now()
	dec, err := d.Investigate(ctx, model, inc.check, brief, func(kind events.Kind, summary string, data map[string]any) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.cur == inc {
			d.record(inc, kind, summary, data)
		}
	})
	return dec, time.Since(start), err
}

func decisionData(inc *incident, model string, dec Decision, took time.Duration) map[string]any {
	return map[string]any{
		events.KeyModel:        model,
		events.KeyInputTokens:  dec.Usage.Input,
		events.KeyOutputTokens: dec.Usage.Output,
		events.KeyCommand:      dec.Command,
		events.KeyAttempt:      inc.attempts,
		events.KeySteps:        dec.Steps,
		events.KeyLatencyMS:    took.Milliseconds(),
		events.KeyCause:        dec.Cause,
		events.KeyConfidence:   dec.Confidence,
		events.KeyRisk:         dec.Risk,
		events.KeyReason:       dec.Reason,
		events.KeyThinking:     dec.Thinking,
		events.KeyNextSteps:    dec.NextSteps,
		events.KeyDiagnosis:    dec.Diagnosis,
	}
}

// judged is r's value of each metric check is judged on, kept with incident events.
func judged(check string, r checks.Result) map[string]any {
	data := map[string]any{}
	for _, t := range checks.Thresholds[check] {
		data[t.Metric] = r.Data[t.Metric]
	}
	return data
}

func briefing(check string, r checks.Result, limit checks.Threshold, now time.Time, over time.Duration, history []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Alert from the %s check at %s: %s (limit %s). It has been over the limit for %s.\n",
		check, now.UTC().Format(time.RFC3339), r.Summary, limit, over.Round(time.Second))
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

// failure sorts an investigation error into one of events.Failures.
func failure(err error) string {
	var api *llm.APIError
	var network *url.Error
	switch {
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return events.FailureRateLimited
	case errors.As(err, &api) && api.Garbled():
		return events.FailureMalformedReply
	case errors.As(err, &api):
		return events.FailureProvider
	case errors.Is(err, context.DeadlineExceeded):
		return events.FailureTimeout
	case errors.As(err, &network):
		return events.FailureNetwork
	case errors.Is(err, ErrNoDecision):
		return events.FailureNoDecision
	}
	return events.FailureOther
}

// modelDown reports whether the model couldn't be asked at all, and for how long to skip it.
func modelDown(err error) (time.Duration, bool) {
	var api *llm.APIError
	var network *url.Error
	switch {
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return cmp.Or(api.RetryAfter, time.Minute), true
	case errors.As(err, &api) && api.Status >= 500,
		errors.As(err, &network) && !errors.Is(err, context.DeadlineExceeded):
		return time.Minute, true
	}
	return 0, false
}

// downSummary says which model is out and what happens next.
func (d *Doctor) downSummary(model string, err error, wait time.Duration, now time.Time) string {
	limited := failure(err) == events.FailureRateLimited
	what := fmt.Sprintf("%s is rate limited for another %s", model, wait.Round(time.Second))
	if !limited {
		what = fmt.Sprintf("%s is unreachable (%v)", model, err)
	}
	if next, ok := d.next(now); ok {
		return what + "; continuing with " + next
	}
	next, at := d.soonest()
	in := at.Sub(now).Round(time.Second)
	switch {
	case next == model && limited:
		return "No model available: " + what
	case next == model:
		return fmt.Sprintf("No model available: %s; trying again in %s", what, in)
	}
	return fmt.Sprintf("No model available: %s; trying %s again in %s", what, next, in)
}

// failureSummary says why an investigation that reached the model ended without a decision.
func failureSummary(err error) string {
	switch failure(err) {
	case events.FailureMalformedReply:
		return "The model's reply was malformed: " + err.Error()
	case events.FailureNoDecision:
		return "The model reached no decision: " + err.Error()
	case events.FailureTimeout:
		return "The investigation timed out after " + InvestigateTimeout.String()
	case events.FailureProvider:
		return "The model API rejected the request, so check FieldMedic's model settings: " + err.Error()
	}
	return "The investigation failed: " + err.Error()
}

// escalate hands the incident to the operator. dec, when the model chose to
// escalate, carries its diagnosis and suggested next steps.
func (d *Doctor) escalate(inc *incident, reason string, dec *Decision) {
	e := Escalation{Incident: inc.id, Check: inc.check, Reason: reason, Reading: inc.reading, History: inc.history,
		Evidence: inc.evidence[max(0, len(inc.evidence)-maxEvidence):]}
	if dec != nil {
		e.Diagnosis, e.NextSteps = dec.Diagnosis, dec.NextSteps
	}
	d.record(inc, events.Escalate, reason, map[string]any{events.KeyReason: reason, events.KeyDiagnosis: e.Diagnosis,
		events.KeyNextSteps: e.NextSteps, events.KeyEscalation: e})
	if d.parked == nil {
		d.parked = map[string]*incident{}
	}
	d.parked[inc.check] = inc
	if d.cur == inc {
		d.cur = nil
	}
	if d.Notify != nil {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.Notify(e)
		}()
	}
}

// maxEvidence is how many tool results an escalation carries, the latest ones.
const maxEvidence = 4

// Escalation is what a person is told when FieldMedic gives up.
type Escalation struct {
	Incident  int      `json:"incident"`
	Check     string   `json:"check"`
	Reason    string   `json:"reason"`
	Reading   string   `json:"reading,omitempty"` // the latest, such as "CPU 98.0% busy"
	Diagnosis string   `json:"diagnosis,omitempty"`
	NextSteps []string `json:"next_steps,omitempty"`
	History   []string `json:"history,omitempty"`
	Evidence  []string `json:"evidence,omitempty"` // tool results from the last investigation
}

// record tags every event with its incident so the dashboard can group them.
func (d *Doctor) record(inc *incident, kind events.Kind, summary string, data map[string]any) {
	data[events.KeyIncident] = inc.id
	data[events.KeyCheck] = inc.check
	if d.Version != "" {
		data[events.KeyVersion] = d.Version
	}
	d.Record(kind, summary, data)
}
