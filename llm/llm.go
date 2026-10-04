// Package llm asks a model for one repair action given evidence about the machine.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

const GroqURL = "https://api.groq.com/openai/v1"

type Risk string

const (
	RiskLow    Risk = "low"
	RiskMedium Risk = "medium"
	RiskHigh   Risk = "high"
)

type Action struct {
	Diagnosis  string  `json:"diagnosis"`
	CausePath  string  `json:"cause_path"`
	Command    string  `json:"command"`
	Confidence float64 `json:"confidence"`
	Risk       Risk    `json:"risk"`
	Escalate   bool    `json:"escalate"`
	Reason     string  `json:"reason"`
}

const prompt = `You are FieldMedic, a repair agent on a Linux host. The evidence lists the busiest processes
with their owner, and the largest files under /sandbox.
The only commands that will run are "rm PATH" and "truncate -s 0 PATH" with an absolute PATH under /sandbox,
and "kill PID" (SIGTERM) for a process not marked "protected".
Stopping a process ends whatever work it was doing, so decide whether that is worth it: a runaway or
stuck process is fair game; a short-lived system job (package cache refresh, backup, cron task) or a
service other users depend on usually is not. When the cause looks temporary or important, escalate
and say why.
Return one action that fixes the alert. If no safe repair exists with those commands, or the cause is unclear,
set escalate=true and command="".`

var schema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["diagnosis", "cause_path", "command", "confidence", "risk", "escalate", "reason"],
  "properties": {
    "diagnosis":  {"type": "string"},
    "cause_path": {"type": "string"},
    "command":    {"type": "string"},
    "confidence": {"type": "number"},
    "risk":       {"type": "string", "enum": ["low", "medium", "high"]},
    "escalate":   {"type": "boolean"},
    "reason":     {"type": "string"}
  }
}`)

// Usage is the tokens one call consumed, as the provider reports them.
type Usage struct {
	Input  int `json:"prompt_tokens"`
	Output int `json:"completion_tokens"`
}

type Client struct {
	URL string
	Key string
}

func (c Client) Propose(ctx context.Context, model, evidence string) (Action, Usage, error) {
	body, err := json.Marshal(map[string]any{
		"model":       model,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": prompt},
			{"role": "user", "content": evidence},
		},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "action", "strict": true, "schema": schema},
		},
	})
	if err != nil {
		return Action{}, Usage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Action{}, Usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	if err := jsonhttp.Do(req, &out); err != nil {
		return Action{}, Usage{}, err
	}
	if len(out.Choices) == 0 {
		return Action{}, out.Usage, fmt.Errorf("no reply from %s", model)
	}
	var a Action
	if err := json.Unmarshal([]byte(out.Choices[0].Message.Content), &a); err != nil {
		return Action{}, out.Usage, fmt.Errorf("malformed reply from %s: %w", model, err)
	}
	return a, out.Usage, nil
}
