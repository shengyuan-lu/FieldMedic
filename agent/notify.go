package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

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

// EscalationOf is the escalation an escalate event recorded. Events from before
// they carried the whole escalation give what they have.
func EscalationOf(ev events.Event) (Escalation, error) {
	var e Escalation
	if raw, ok := ev.Data[events.KeyEscalation]; ok {
		b, err := json.Marshal(raw) // a struct in memory, a map once stored
		if err != nil {
			return e, err
		}
		return e, json.Unmarshal(b, &e)
	}
	e.Reason = ev.Summary
	e.Check, _ = ev.Data[events.KeyCheck].(string)
	e.Diagnosis, _ = ev.Data[events.KeyDiagnosis].(string)
	if id, ok := ev.Data[events.KeyIncident].(float64); ok {
		e.Incident = int(id)
	} else if id, ok := ev.Data[events.KeyIncident].(int); ok {
		e.Incident = id
	}
	if steps, ok := ev.Data[events.KeyNextSteps].([]any); ok {
		for _, s := range steps {
			if s, ok := s.(string); ok {
				e.NextSteps = append(e.NextSteps, s)
			}
		}
	}
	return e, nil
}

// notifyAttempts is how many times each notifier tries to deliver an escalation.
const notifyAttempts = 3

// Notifier tells a person about an escalation.
type Notifier interface {
	Send(ctx context.Context, e Escalation) error
}

// Channel is a named way to reach a person, such as "email".
type Channel struct {
	Name string
	Notifier
}

// NotifyAll returns a Doctor.Notify that tries every channel, so one failing
// doesn't keep the others quiet, and records how each went.
func NotifyAll(channels []Channel, record RecordFunc) func(Escalation) {
	return func(e Escalation) {
		for _, c := range channels {
			data := map[string]any{events.KeyIncident: e.Incident, events.KeyChannel: c.Name}
			if err := c.Send(context.Background(), e); err != nil {
				data[events.KeyError] = err.Error()
				record(events.Error, "Notification by "+c.Name+" failed: "+err.Error(), data)
				continue
			}
			record(events.Notify, "Notified by "+c.Name, data)
		}
	}
}

// Webhook tells a person when FieldMedic escalates. The body works for Slack
// ("text") and Discord ("content") as is, and carries the escalation as JSON for
// anything else.
type Webhook struct {
	URL       string
	Dashboard string        // linked from the message; optional
	Backoff   time.Duration // before the first retry, doubling; 0 means 2s
}

func (w Webhook) Send(ctx context.Context, e Escalation) error {
	text := escalationText(e, w.Dashboard)
	return postJSON(ctx, w.URL, "", map[string]any{"text": text, "content": text, "escalation": e}, w.Backoff)
}

// postJSON posts v to url, with key as a bearer token if set, retrying failures
// after backoff (2s if 0), doubling each time.
func postJSON(ctx context.Context, url, key string, v any, backoff time.Duration) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wait := cmp.Or(backoff, 2*time.Second)
	for try := 1; ; try++ {
		err = post(ctx, url, key, body)
		if err == nil || try == notifyAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait *= 2
	}
}

func post(ctx context.Context, url, key string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return jsonhttp.Do(req, nil)
}

// escalationText is the escalation as text a person can act on.
func escalationText(e Escalation, dashboard string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FieldMedic incident %d (%s) needs human attention.\n%s\n", e.Incident, e.Check, e.Reason)
	if e.Reading != "" {
		fmt.Fprintf(&b, "Now: %s\n", e.Reading)
	}
	if e.Diagnosis != "" {
		fmt.Fprintf(&b, "Diagnosis: %s\n", e.Diagnosis)
	}
	for _, h := range e.History {
		fmt.Fprintf(&b, "Tried: %s\n", h)
	}
	if len(e.NextSteps) > 0 {
		b.WriteString("Suggested next steps:\n")
		for i, s := range e.NextSteps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, s)
		}
	}
	if dashboard != "" {
		fmt.Fprintf(&b, "Dashboard: %s\n", incidentURL(dashboard, e.Incident))
	}
	return b.String()
}

func incidentURL(dashboard string, id int) string {
	return fmt.Sprintf("%s/#incident-%d", strings.TrimRight(dashboard, "/"), id)
}
