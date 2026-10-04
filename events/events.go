// Package events records the agent's activity: recent events in memory for the
// dashboard, and every decision appended to an audit log.
package events

import (
	"cmp"
	"encoding/json"
	"io"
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

	// Repair: detect → propose → allow or reject → execute → verify or escalate.
	// Resolve closes an incident that cleared without FieldMedic's fix.
	Detect   Kind = "detect"
	Resolve  Kind = "resolve"
	Propose  Kind = "propose"
	Allow    Kind = "allow"
	Reject   Kind = "reject"
	Execute  Kind = "execute"
	Verify   Kind = "verify"
	Escalate Kind = "escalate"

	// Tool is one investigation step: a read-only probe the model ran.
	Tool Kind = "tool"

	// Notify is an operator being told about an escalation.
	Notify Kind = "notify"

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
	KeyInputTokens  = "input_tokens"
	KeyOutputTokens = "output_tokens"
)

type Event struct {
	ID      int            `json:"id"`
	Time    time.Time      `json:"time"`
	Kind    Kind           `json:"kind"`
	Summary string         `json:"summary"`
	Data    map[string]any `json:"data,omitempty"`
}

// Log keeps readings (Observe events, several per second) apart from everything
// else, so they can't push decisions out of memory. Readings also skip the audit
// log: Prometheus already keeps their history.
type Log struct {
	mu       sync.Mutex
	max      int
	last     int
	events   []Event
	readings []Event
	audit    io.Writer
	err      error
}

// NewLog keeps the newest max readings and max other events in memory, and writes
// each non-reading to audit as a JSON line. audit may be nil.
func NewLog(max int, audit io.Writer) *Log {
	return &Log{max: max, audit: audit}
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
	if l.audit != nil {
		l.err = json.NewEncoder(l.audit).Encode(e)
	}
}

func push(buf []Event, e Event, max int) []Event {
	buf = append(buf, e)
	if len(buf) > max {
		buf = buf[len(buf)-max:]
	}
	return buf
}

// Load replays an earlier run's audit log so history survives restarts. Events get
// new IDs after any already in l, and only the newest max are kept.
func (l *Log) Load(r io.Reader) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	dec := json.NewDecoder(r)
	for {
		var e Event
		if err := dec.Decode(&e); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if e.Kind == Observe { // older logs still have readings
			continue
		}
		l.last++
		e.ID = l.last
		l.events = push(l.events, e, l.max)
	}
}

// Err returns the error from the most recent audit write, if it failed.
func (l *Log) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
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
