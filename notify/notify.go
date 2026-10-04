// Package notify tells an operator when FieldMedic escalates, by posting to a
// webhook. The body works for Slack ("text") and Discord ("content") as is, and
// carries the escalation as structured JSON for anything else.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
	"github.com/shengyuan-lu/fieldmedic/repair"
)

const attempts = 3

type Webhook struct {
	URL       string
	Dashboard string        // linked from the message; optional
	Backoff   time.Duration // before the first retry, doubling; 0 means 2s
}

func (w Webhook) Send(ctx context.Context, e repair.Escalation) error {
	text := Message(e, w.Dashboard)
	body, err := json.Marshal(map[string]any{"text": text, "content": text, "escalation": e})
	if err != nil {
		return err
	}
	wait := w.Backoff
	if wait == 0 {
		wait = 2 * time.Second
	}
	for try := 1; ; try++ {
		err = w.post(ctx, body)
		if err == nil || try == attempts {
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

func (w Webhook) post(ctx context.Context, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return jsonhttp.Do(req, nil)
}

// Message is the escalation as text an operator can act on.
func Message(e repair.Escalation, dashboard string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FieldMedic incident %d (%s) needs an operator.\n%s\n", e.Incident, e.Check, e.Reason)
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
		fmt.Fprintf(&b, "Dashboard: %s/#incident-%d\n", strings.TrimRight(dashboard, "/"), e.Incident)
	}
	return b.String()
}
