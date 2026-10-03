// Package llm asks a model for one repair action given evidence about the machine.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const GroqURL = "https://api.groq.com/openai/v1"

type Action struct {
	Diagnosis  string  `json:"diagnosis"`
	CausePath  string  `json:"cause_path"`
	Command    string  `json:"command"`
	Confidence float64 `json:"confidence"`
	Risk       string  `json:"risk"`
	Escalate   bool    `json:"escalate"`
	Reason     string  `json:"reason"`
}

// TODO: add a safety check here to ensure the command is one of the allowed ones, and the path is under /sandbox.
// TODO: tailor the prompt to the specific model being used, and the specific evidence being provided.
const prompt = `You are FieldMedic, a repair agent on a Linux host. You may only act on files under /sandbox.
The only commands that will run are "rm PATH" and "truncate -s 0 PATH" with an absolute PATH under /sandbox.
Return one action. If no safe repair exists with those commands, or the cause is unclear, set escalate=true and command="".`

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

type Client struct {
	URL string
	Key string
}

func (c Client) Propose(ctx context.Context, model, evidence string) (Action, error) {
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
		return Action{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Action{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Action{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Action{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Action{}, err
	}
	if len(out.Choices) == 0 {
		return Action{}, fmt.Errorf("no reply from %s", model)
	}
	var a Action
	if err := json.Unmarshal([]byte(out.Choices[0].Message.Content), &a); err != nil {
		return Action{}, fmt.Errorf("malformed reply from %s: %w", model, err)
	}
	return a, nil
}
