// Package llm is a client for OpenAI-compatible chat completions with tool calling
// (Groq by default). It retries rate limits and server errors with backoff.
package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const GroqURL = "https://api.groq.com/openai/v1"

type Role string

const (
	System    Role = "system"
	User      Role = "user"
	Assistant Role = "assistant"
	ToolRole  Role = "tool"
)

type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content"`
	Reasoning  string     `json:"reasoning,omitempty"` // a reasoning model's thinking; replies only
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // always "function"
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON object, as the model wrote it
	} `json:"function"`
}

// Tool describes a function the model may call. Parameters is a JSON Schema object.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

func (t Tool) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":     "function",
		"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters},
	})
}

// Usage is the tokens one call consumed, as the provider reports them.
type Usage struct {
	Input  int `json:"prompt_tokens"`
	Output int `json:"completion_tokens"`
}

func (u Usage) Add(v Usage) Usage { return Usage{u.Input + v.Input, u.Output + v.Output} }

// APIError is a reply that wasn't 2xx.
type APIError struct {
	Status     int
	Body       string
	RetryAfter time.Duration // from the Retry-After header, if any
	// FailedGeneration is what the model wrote when it didn't make a valid tool
	// call, as the provider returns it; often the call's arguments as plain text.
	FailedGeneration string
}

// rateLimitMargin is added to the provider's suggested wait, which was sometimes
// just short and led straight to another rate limit.
const rateLimitMargin = 250 * time.Millisecond

// maxErrorBody bounds how much of an error reply is read: enough for a model's
// failed generation, which can be the whole answer it meant to give.
const maxErrorBody = 64 << 10

// Error reads the provider's message out of its JSON error body when there is one.
func (e *APIError) Error() string {
	var body struct {
		Error struct{ Message, Code string }
	}
	if json.Unmarshal([]byte(e.Body), &body) == nil && body.Error.Message != "" {
		return fmt.Sprintf("model API %d (%s): %s", e.Status, body.Error.Code, body.Error.Message)
	}
	return fmt.Sprintf("model API %d: %s", e.Status, e.Body)
}

// Groq's error codes for a reply the model garbled: output it couldn't parse,
// or a tool call whose arguments aren't valid JSON.
const (
	parseFailed   = "output_parse_failed"
	toolUseFailed = "tool_use_failed"
)

// retryTemperature is used after a garbled reply. At temperature 0 the model
// writes the same broken tool call again, so a retry needs some variety.
const retryTemperature = 0.6

// Garbled reports a reply the model garbled, which a retry may fix.
func (e *APIError) Garbled() bool {
	return e.Status == http.StatusBadRequest && (strings.Contains(e.Body, parseFailed) || strings.Contains(e.Body, toolUseFailed))
}

// Recoverable is a garbled reply whose failed generation is a whole JSON object:
// the model wrote its tool call as text, which the caller can still read.
func (e *APIError) Recoverable() bool {
	var obj map[string]json.RawMessage
	return e.Garbled() && json.Unmarshal([]byte(e.FailedGeneration), &obj) == nil
}

func (e *APIError) retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500 || e.Garbled()
}

type Client struct {
	URL      string
	Key      string
	Timeout  time.Duration // per request; 0 means 30s
	Attempts int           // tries per call, counting the first; 0 means 5
	Backoff  time.Duration // wait before the first retry, doubling after; 0 means 1s
	// ReasoningEffort is "low", "medium" or "high" for a reasoning model that
	// takes it, such as gpt-oss; empty leaves the provider's default.
	ReasoningEffort string
}

// Chat sends the conversation and returns the model's reply. With tools, the
// model must call at least one of them.
func (c Client) Chat(ctx context.Context, model string, msgs []Message, tools []Tool) (Message, Usage, error) {
	req := map[string]any{"model": model, "temperature": 0, "messages": msgs}
	if len(tools) > 0 {
		req["tools"], req["tool_choice"] = tools, "required"
	}
	if c.ReasoningEffort != "" {
		req["reasoning_effort"] = c.ReasoningEffort
	}
	attempts, wait := cmp.Or(c.Attempts, 5), cmp.Or(c.Backoff, time.Second)
	_, bounded := ctx.Deadline()
	for failures := 0; ; {
		body, err := json.Marshal(req)
		if err != nil {
			return Message{}, Usage{}, err
		}
		msg, usage, err := c.post(ctx, body)
		var apiErr *APIError
		retry := errors.As(err, &apiErr) && apiErr.retryable() || isNetwork(err)
		if err == nil || !retry || ctx.Err() != nil {
			return msg, usage, err
		}
		// Waiting out the per-minute limit isn't a failure: with a deadline to stop
		// it, it doesn't use up attempts, which a multi-step call can otherwise spend
		// in seconds while minutes are left.
		limited := apiErr != nil && apiErr.Status == http.StatusTooManyRequests
		if !limited || !bounded {
			if failures++; failures == attempts {
				return msg, usage, err
			}
		}
		if apiErr != nil && apiErr.Garbled() {
			if apiErr.Recoverable() {
				return msg, usage, err // the caller can use the answer; another try would cost the same tokens
			}
			req["temperature"] = retryTemperature
		}
		d := wait
		if apiErr != nil && apiErr.RetryAfter > 0 {
			d = apiErr.RetryAfter + rateLimitMargin
		}
		// Waiting past the deadline would only hide why the call failed, as when
		// the daily token quota runs out and Groq asks for minutes.
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < d {
			return msg, usage, err
		}
		select {
		case <-ctx.Done():
			return Message{}, Usage{}, ctx.Err()
		case <-time.After(d):
		}
		wait *= 2
	}
}

func (c Client) post(ctx context.Context, body []byte) (Message, Usage, error) {
	var out struct {
		Choices []struct{ Message Message } `json:"choices"`
		Usage   Usage                       `json:"usage"`
	}
	if err := c.do(ctx, http.MethodPost, "/chat/completions", body, &out); err != nil {
		return Message{}, Usage{}, err
	}
	if len(out.Choices) == 0 {
		return Message{}, out.Usage, errors.New("model API: reply has no choices")
	}
	return out.Choices[0].Message, out.Usage, nil
}

// CheckModel confirms the key, the network, and that model exists, is active and
// can call tools, by looking the model up (GET /models/{model}). It generates
// nothing, so it spends no tokens, and Groq sends no rate-limit headers for it.
func (c Client) CheckModel(ctx context.Context, model string) error {
	var m struct {
		Active   bool     `json:"active"`
		Features []string `json:"supported_features"` // not in Groq's documented schema, so absent means unknown
	}
	if err := c.do(ctx, http.MethodGet, "/models/"+model, nil, &m); err != nil {
		return err
	}
	if !m.Active {
		return fmt.Errorf("model %s is not active", model)
	}
	if len(m.Features) > 0 && !slices.Contains(m.Features, "tools") {
		return fmt.Errorf("model %s can't call tools", model)
	}
	return nil
}

// do sends one request to the API, with a JSON body if there is one, and decodes
// the reply into out. A reply that isn't 2xx is an *APIError.
func (c Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(c.Timeout, 30*time.Second))
	defer cancel()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		text := strings.TrimSpace(string(msg))
		var failed struct {
			Error struct {
				FailedGeneration string `json:"failed_generation"`
			} `json:"error"`
		}
		json.Unmarshal(msg, &failed)
		return &APIError{Status: resp.StatusCode, Body: text, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), text),
			FailedGeneration: failed.Error.FailedGeneration}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("model API: malformed reply: %w", err)
	}
	return nil
}

// tryAgainIn is Groq's hint in a rate-limit message: "Please try again in 7.47s".
var tryAgainIn = regexp.MustCompile(`try again in ((?:[0-9.]+(?:ms|s|m|h))+)`)

// retryAfter is how long a rate-limited client should wait: the message's hint,
// which is more precise than the Retry-After header, else the header in seconds.
func retryAfter(header, body string) time.Duration {
	if m := tryAgainIn.FindStringSubmatch(body); m != nil {
		if d, err := time.ParseDuration(m[1]); err == nil {
			return d
		}
	}
	secs, _ := strconv.ParseFloat(header, 64)
	return time.Duration(secs * float64(time.Second))
}

// isNetwork reports a failure to get any reply (refused, reset, timed out),
// which is worth retrying.
func isNetwork(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue)
}
