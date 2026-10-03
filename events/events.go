// Package events records the agent's activity: recent events in memory for the
// dashboard, and every event appended to an audit log.
package events

import (
	"encoding/json"
	"io"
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

	// Repair in process:
	// 1. LLM proposes cmd
	// 2. safety check allows or rejects
	// 3. if allowed, execute; verify or escalate
	Propose  Kind = "propose"
	Allow    Kind = "allow"
	Reject   Kind = "reject"
	Execute  Kind = "execute"
	Verify   Kind = "verify"
	Escalate Kind = "escalate"
)

type Event struct {
	ID      int            `json:"id"`
	Time    time.Time      `json:"time"`
	Kind    Kind           `json:"kind"`
	Summary string         `json:"summary"`
	Data    map[string]any `json:"data,omitempty"`
}

type Log struct {
	mu    sync.Mutex
	max   int
	last  int
	buf   []Event
	audit io.Writer
	err   error
}

// NewLog keeps the newest max events in memory and writes each one to audit as
// a JSON line. audit may be nil.
func NewLog(max int, audit io.Writer) *Log {
	return &Log{max: max, audit: audit}
}

func (l *Log) Add(kind Kind, summary string, data map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	e := Event{ID: l.last, Time: time.Now().UTC(), Kind: kind, Summary: summary, Data: data}
	l.buf = append(l.buf, e)
	if len(l.buf) > l.max {
		l.buf = l.buf[len(l.buf)-l.max:]
	}
	if l.audit != nil {
		l.err = json.NewEncoder(l.audit).Encode(e)
	}
}

// Err returns the error from the most recent audit write, if it failed.
func (l *Log) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// Since returns events with ID > id, oldest first.
func (l *Log) Since(id int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Event{}
	for _, e := range l.buf {
		if e.ID > id {
			out = append(out, e)
		}
	}
	return out
}
