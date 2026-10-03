package main

import (
	"sync"
	"time"
)

type event struct {
	ID      int            `json:"id"`
	Time    time.Time      `json:"time"`
	Kind    string         `json:"kind"`
	Summary string         `json:"summary"`
	Data    map[string]any `json:"data,omitempty"`
}

// eventLog keeps the most recent events in memory for the dashboard.
type eventLog struct {
	mu   sync.Mutex
	max  int
	last int
	buf  []event
}

func newEventLog(max int) *eventLog {
	return &eventLog{max: max}
}

func (l *eventLog) add(kind, summary string, data map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	l.buf = append(l.buf, event{ID: l.last, Time: time.Now().UTC(), Kind: kind, Summary: summary, Data: data})
	if len(l.buf) > l.max {
		l.buf = l.buf[len(l.buf)-l.max:]
	}
}

// since returns events with ID > id, oldest first.
func (l *eventLog) since(id int) []event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []event{}
	for _, e := range l.buf {
		if e.ID > id {
			out = append(out, e)
		}
	}
	return out
}
