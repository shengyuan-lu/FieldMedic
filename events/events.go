// Package events records the agent's activity: recent events in memory for the
// dashboard, and every decision handed to a durable sink.
package events

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

type Kind string

const (
	Start   Kind = "start"
	Observe Kind = "observe"
	Alert   Kind = "alert"
	Error   Kind = "error"
	Inject  Kind = "inject"
	Recover Kind = "recover"

	// Repair: detect → propose (or reject, then propose again) → execute → verify or escalate.
	// Resolve closes an incident that cleared without FieldMedic's fix.
	Detect   Kind = "detect"
	Resolve  Kind = "resolve"
	Propose  Kind = "propose"
	Review   Kind = "review" // the fast model's decision, sent to a stronger model for a second opinion
	Reject   Kind = "reject"
	Execute  Kind = "execute"
	Verify   Kind = "verify"
	Escalate Kind = "escalate"

	// Tool is one investigation step: a read-only probe the model ran.
	Tool Kind = "tool"

	// Notify is an operator being told about an escalation.
	Notify Kind = "notify"

	// Quiet is the agent holding off new incidents, for a deploy or a fresh start.
	Quiet Kind = "quiet"

	// Operator is a human acting on an incident: acknowledging it or asking for a retry.
	Operator Kind = "operator"
)

// Data keys read outside the code that records them: by metrics, incident
// numbering, and the dashboard (web/static), which uses the same strings.
const (
	KeyCheck        = "check"
	KeyIncident     = "incident"
	KeyCommand      = "command"
	KeyModel        = "model"
	KeyVersion      = "version" // of the agent that handled an incident
	KeySeconds      = "seconds" // time to repair, on a verify
	KeyFailure      = "failure" // why an investigation failed, one of Failures
	KeyInputTokens  = "input_tokens"
	KeyOutputTokens = "output_tokens"
	KeyError        = "error"

	// The model's decision, on a propose, reject or escalate.
	KeyDiagnosis  = "diagnosis"
	KeyReason     = "reason"
	KeyConfidence = "confidence"
	KeyRisk       = "risk"
	KeyNextSteps  = "next_steps"
	KeyRoute      = "route" // the assessed risk that decided a decision's route
	KeyThinking   = "thinking"
	KeySteps      = "steps"
	KeyLatencyMS  = "latency_ms"

	// One investigation step, on a tool event.
	KeyTool       = "tool"
	KeyArgs       = "args"
	KeyOutput     = "output"
	KeyPrefetched = "prefetched"

	KeyAction     = "action"  // what an operator did: ack or retry
	KeyFault      = "fault"   // on an inject or recover
	KeyRestart    = "restart" // on a resolve: closed because FieldMedic restarted, not because it cleared
	KeyMetric     = "metric"  // on an alert, with the value that crossed the limit and the limit
	KeyValue      = "value"
	KeyMax        = "max"
	KeyAttempt    = "attempt"    // which attempt at an incident a decision belongs to
	KeyCause      = "cause"      // the process or file the model blamed
	KeyEscalation = "escalation" // everything a person is told, on an escalate
	KeyChannel    = "channel"    // how an operator was told: email or webhook

	KeyChecks = "checks" // the safety check's verdict on each rule, on a propose or reject
)

// Failures are the reasons an investigation fails, for metrics and alerts.
const (
	FailureRateLimited    = "rate_limited"
	FailureMalformedReply = "malformed_reply"
	FailureProvider       = "provider_error"
	FailureTimeout        = "timeout"
	FailureNetwork        = "network"
	FailureNoDecision     = "no_decision"
	FailureOther          = "other"
)

var Failures = []string{FailureRateLimited, FailureMalformedReply, FailureProvider, FailureTimeout, FailureNetwork, FailureNoDecision, FailureOther}

type Event struct {
	ID      int            `json:"id"`
	Time    time.Time      `json:"time"`
	Kind    Kind           `json:"kind"`
	Summary string         `json:"summary"`
	Data    map[string]any `json:"data,omitempty"`
}

// Sink stores decisions durably; Store is one.
type Sink interface {
	Append(Event) error
}

// Log keeps readings (Observe events, several per second) apart from everything
// else, so they can't push decisions out of memory. Readings also skip the sink:
// Prometheus already keeps their history.
type Log struct {
	mu       sync.Mutex
	max      int
	last     int
	events   []Event
	readings []Event
	sink     Sink
	err      error
}

// NewLog keeps the newest max readings and max other events in memory, and
// appends each non-reading to sink, which may be nil.
func NewLog(max int, sink Sink) *Log {
	return &Log{max: max, sink: sink}
}

func (l *Log) Add(kind Kind, summary string, data map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	e := Event{ID: l.last, Time: time.Now().UTC(), Kind: kind, Summary: summary, Data: data}
	if kind == Observe {
		l.readings = push(l.readings, e, l.max)
		return
	}
	l.events = push(l.events, e, l.max)
	if l.sink != nil {
		l.err = l.sink.Append(e)
	}
}

func push(buf []Event, e Event, max int) []Event {
	buf = append(buf, e)
	if len(buf) > max {
		buf = buf[len(buf)-max:]
	}
	return buf
}

// Seed loads earlier decisions, oldest first, so history survives restarts. They
// keep their IDs and new events number after them.
func (l *Log) Seed(evs []Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range evs {
		if e.ID > l.last {
			l.last = e.ID
			l.events = push(l.events, e, l.max)
		}
	}
}

func (l *Log) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *Log) LastID() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// Since returns events and readings with ID > id, oldest first.
func (l *Log) Since(id int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Event{}
	a, b := after(l.events, id), after(l.readings, id)
	for len(a) > 0 || len(b) > 0 {
		if len(b) == 0 || (len(a) > 0 && a[0].ID < b[0].ID) {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	return out
}

func after(buf []Event, id int) []Event {
	i, _ := slices.BinarySearchFunc(buf, id, func(e Event, id int) int { return cmp.Compare(e.ID, id+1) })
	return buf[i:]
}
