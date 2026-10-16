package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// server replies with each handler in turn and counts requests.
func server(t *testing.T, handlers ...http.HandlerFunc) (Client, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if r.Header.Get("Authorization") != "Bearer k" || r.URL.Path != "/chat/completions" {
			t.Errorf("auth %q, path %q", r.Header.Get("Authorization"), r.URL.Path)
		}
		handlers[min(i, len(handlers)-1)](w, r)
	}))
	t.Cleanup(srv.Close)
	return Client{URL: srv.URL, Key: "k", Backoff: time.Millisecond}, &n
}

func reply(msg string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":` + msg + `}],"usage":{"prompt_tokens":120,"completion_tokens":30}}`))
	}
}

func status(code int, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		http.Error(w, "nope", code)
	}
}

var tool = Tool{Name: "kill", Description: "stop it", Parameters: json.RawMessage(`{"type":"object"}`)}

func TestChatSendsToolsAndParsesCalls(t *testing.T) {
	var body map[string]any
	c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		reply(`{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"kill","arguments":"{\"pid\":7}"}}]}`)(w, r)
	})
	msgs := []Message{{Role: System, Content: "be careful"}, {Role: ToolRole, ToolCallID: "c0", Content: "ok"}}
	m, u, err := c.Chat(context.Background(), "m", msgs, []Tool{tool})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].ID != "c1" || m.ToolCalls[0].Function.Name != "kill" || m.ToolCalls[0].Function.Arguments != `{"pid":7}` {
		t.Fatalf("got %+v", m)
	}
	if u != (Usage{120, 30}) {
		t.Fatalf("usage %+v", u)
	}
	if body["model"] != "m" || body["tool_choice"] != "required" || body["temperature"] != 0.0 {
		t.Fatalf("request %v", body)
	}
	tools := body["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	if tools[0].(map[string]any)["type"] != "function" || fn["name"] != "kill" || fn["description"] != "stop it" {
		t.Fatalf("tools %v", tools)
	}
	sent := body["messages"].([]any)
	if sent[1].(map[string]any)["tool_call_id"] != "c0" || sent[1].(map[string]any)["role"] != "tool" {
		t.Fatalf("messages %v", sent)
	}
	if _, ok := sent[0].(map[string]any)["tool_calls"]; ok {
		t.Fatal("empty tool_calls should be omitted")
	}
}

func TestChatWithoutToolsOmitsToolChoice(t *testing.T) {
	var body map[string]any
	c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		reply(`{"role":"assistant","content":"hi"}`)(w, r)
	})
	if m, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil || m.Content != "hi" {
		t.Fatal(m, err)
	}
	if _, ok := body["tool_choice"]; ok {
		t.Fatal("tool_choice sent without tools")
	}
}

func TestChatRetriesRateLimitsAndServerErrors(t *testing.T) {
	c, n := server(t, status(429), status(503), reply(`{"role":"assistant","content":"ok"}`))
	m, _, err := c.Chat(context.Background(), "m", nil, nil)
	if err != nil || m.Content != "ok" || n.Load() != 3 {
		t.Fatalf("got %+v, %v after %d requests", m, err, n.Load())
	}
}

func TestChatGivesUpAfterAttempts(t *testing.T) {
	c, n := server(t, status(500))
	_, _, err := c.Chat(context.Background(), "m", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 500 || apiErr.Body != "nope" || n.Load() != 5 {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestChatDoesNotRetryClientErrors(t *testing.T) {
	c, n := server(t, status(400))
	if _, _, err := c.Chat(context.Background(), "m", nil, nil); err == nil || n.Load() != 1 {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestChatHonorsRetryAfter(t *testing.T) {
	c, _ := server(t, status(429, "Retry-After", "1"), reply(`{"role":"assistant","content":"ok"}`))
	start := time.Now()
	if _, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Fatal("didn't wait for Retry-After")
	}
}

func TestRetryAfter(t *testing.T) {
	groq := `{"error":{"message":"Rate limit reached for model ... on tokens per minute (TPM): Limit 8000, Used 7674, Requested 1564. Please try again in %s. Need more tokens?","code":"rate_limit_exceeded"}}`
	for _, tc := range []struct {
		header, hint string
		want         time.Duration
	}{
		{"", "9.285s", 9285 * time.Millisecond},
		{"1", "90ms", 90 * time.Millisecond}, // the hint is more precise than the header
		{"", "1m2.5s", 62500 * time.Millisecond},
		{"3", "", 3 * time.Second},
		{"0.5", "", 500 * time.Millisecond},
		{"", "", 0},
	} {
		body := ""
		if tc.hint != "" {
			body = fmt.Sprintf(groq, tc.hint)
		}
		if got := retryAfter(tc.header, body); got != tc.want {
			t.Errorf("header %q, hint %q: got %v, want %v", tc.header, tc.hint, got, tc.want)
		}
	}
}

func TestChatGivesUpWhenTheWaitOutlastsTheDeadline(t *testing.T) {
	c, n := server(t, status(429, "Retry-After", "60"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, _, err := c.Chat(ctx, "m", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 429 || time.Since(start) > time.Second || n.Load() != 1 {
		t.Fatalf("got %v after %v and %d requests", err, time.Since(start), n.Load())
	}
}

func TestChatStopsWaitingWhenCanceled(t *testing.T) {
	c, n := server(t, status(429, "Retry-After", "60"))
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, _, err := c.Chat(ctx, "m", nil, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second || n.Load() != 1 {
		t.Fatalf("got %v after %v and %d requests", err, time.Since(start), n.Load())
	}
}

func TestChatRetriesNetworkErrors(t *testing.T) {
	c := Client{URL: "http://127.0.0.1:1", Key: "k", Backoff: time.Millisecond, Attempts: 2}
	_, _, err := c.Chat(context.Background(), "m", nil, nil)
	if !isNetwork(err) {
		t.Fatalf("got %v", err)
	}
}

func TestChatMalformedReplies(t *testing.T) {
	for _, h := range []http.HandlerFunc{
		func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("rm -rf /")) },
		func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"choices":[]}`)) },
	} {
		c, n := server(t, h)
		if _, _, err := c.Chat(context.Background(), "m", nil, nil); err == nil || n.Load() != 1 {
			t.Errorf("got %v after %d requests", err, n.Load())
		}
	}
}

func TestUsageAdd(t *testing.T) {
	if got := (Usage{1, 2}).Add(Usage{10, 20}); got != (Usage{11, 22}) {
		t.Fatal(got)
	}
}

func TestChatRetriesGarbledOutput(t *testing.T) {
	garbled := func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"Parsing failed. The model generated output that could not be parsed.","type":"invalid_request_error","code":"output_parse_failed"}}`, http.StatusBadRequest)
	}
	c, n := server(t, garbled, reply(`{"role":"assistant","content":"ok"}`))
	if m, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil || m.Content != "ok" || n.Load() != 2 {
		t.Fatalf("got %+v, %v after %d requests", m, err, n.Load())
	}
	c, _ = server(t, garbled)
	_, _, err := c.Chat(context.Background(), "m", nil, nil)
	if err == nil || err.Error() != "model API 400 (output_parse_failed): Parsing failed. The model generated output that could not be parsed." {
		t.Fatalf("error should read cleanly: %v", err)
	}
}

func TestChatRetriesMalformedToolCall(t *testing.T) {
	var temps []float64
	malformed := func(w http.ResponseWriter, r *http.Request) {
		temps = append(temps, temperature(t, r))
		http.Error(w, `{"error":{"message":"Failed to parse tool call arguments as JSON","type":"invalid_request_error","code":"tool_use_failed","failed_generation":"{\"name\": \"list_containers\", \"arguments\": {\"\"}\"}"}}`, http.StatusBadRequest)
	}
	ok := func(w http.ResponseWriter, r *http.Request) {
		temps = append(temps, temperature(t, r))
		reply(`{"role":"assistant","content":"ok"}`)(w, r)
	}
	c, n := server(t, malformed, ok)
	if m, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil || m.Content != "ok" || n.Load() != 2 {
		t.Fatalf("got %+v, %v after %d requests", m, err, n.Load())
	}
	// At temperature 0 the model would write the same broken call again.
	if len(temps) != 2 || temps[0] != 0 || temps[1] != retryTemperature {
		t.Fatalf("temperatures %v", temps)
	}
}

func TestChatKeepsTemperatureForOtherRetries(t *testing.T) {
	var temps []float64
	record := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			temps = append(temps, temperature(t, r))
			h(w, r)
		}
	}
	c, _ := server(t, record(status(http.StatusServiceUnavailable)), record(reply(`{"role":"assistant","content":"ok"}`)))
	if _, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(temps) != 2 || temps[1] != 0 {
		t.Fatalf("temperatures %v", temps)
	}
}

func TestChatSendsReasoningEffort(t *testing.T) {
	for _, effort := range []string{"low", ""} {
		var got map[string]any
		c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&got)
			reply(`{"role":"assistant","content":"ok"}`)(w, r)
		})
		c.ReasoningEffort = effort
		if _, _, err := c.Chat(context.Background(), "m", nil, nil); err != nil {
			t.Fatal(err)
		}
		if v, ok := got["reasoning_effort"]; effort == "" && ok || effort != "" && v != effort {
			t.Errorf("effort %q: sent %v", effort, got["reasoning_effort"])
		}
	}
}

func temperature(t *testing.T, r *http.Request) float64 {
	var req struct{ Temperature float64 }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Error(err)
	}
	return req.Temperature
}

func TestChatDoesNotRetryOtherBadRequests(t *testing.T) {
	c, n := server(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`, http.StatusBadRequest)
	})
	if _, _, err := c.Chat(context.Background(), "m", nil, nil); err == nil || n.Load() != 1 {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestCheckModel(t *testing.T) {
	// Replies as recorded from Groq, trimmed.
	for name, tc := range map[string]struct {
		code int
		body string
		want string // error substring; empty for success
	}{
		"ok":        {200, `{"id":"openai/gpt-oss-20b","active":true,"supported_features":["tools","json_mode","reasoning"]}`, ""},
		"no list":   {200, `{"id":"openai/gpt-oss-20b","active":true}`, ""},
		"inactive":  {200, `{"id":"openai/gpt-oss-20b","active":false}`, "is not active"},
		"no tools":  {200, `{"id":"openai/gpt-oss-20b","active":true,"supported_features":["json_mode"]}`, "can't call tools"},
		"bad key":   {401, `{"error":{"message":"Invalid API Key","type":"invalid_request_error","code":"invalid_api_key"}}`, "model API 401 (invalid_api_key): Invalid API Key"},
		"no model":  {404, `{"error":{"message":"The model ` + "`openai/nope`" + ` does not exist or you do not have access to it.","type":"invalid_request_error","code":"model_not_found"}}`, "model API 404 (model_not_found)"},
		"malformed": {200, `<html>`, "malformed reply"},
		"outage":    {503, `upstream down`, "model API 503: upstream down"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A lookup, never a completion: that is what keeps it free of quota.
			if r.Method != http.MethodGet || r.URL.Path != "/models/openai/gpt-oss-20b" || r.Header.Get("Authorization") != "Bearer k" {
				t.Errorf("%s: %s %s, auth %q", name, r.Method, r.URL.Path, r.Header.Get("Authorization"))
			}
			w.WriteHeader(tc.code)
			w.Write([]byte(tc.body))
		}))
		err := Client{URL: srv.URL, Key: "k"}.CheckModel(context.Background(), "openai/gpt-oss-20b")
		srv.Close()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: err %v, want %q", name, err, tc.want)
		}
	}
}

// noToolCall is Groq's reply when the model writes its tool call as text: a whole
// escalation, here padded past the 1 KB that used to be read.
func noToolCall(t *testing.T) http.HandlerFunc {
	gen, _ := json.Marshal(map[string]any{"diagnosis": "sshd children use the CPU", "confidence": 0.95,
		"reason": "they are protected", "next_steps": []string{strings.Repeat("check auth.log ", 100)}})
	body, _ := json.Marshal(map[string]any{"error": map[string]any{"message": "Tool choice is required, but model did not call a tool",
		"type": "invalid_request_error", "code": "tool_use_failed", "failed_generation": string(gen)}})
	return func(w http.ResponseWriter, r *http.Request) { http.Error(w, string(body), http.StatusBadRequest) }
}

func TestChatHandsBackAToolCallWrittenAsText(t *testing.T) {
	c, n := server(t, noToolCall(t), reply(`{"role":"assistant","content":"ok"}`))
	_, _, err := c.Chat(context.Background(), "m", nil, nil)
	var api *APIError
	if !errors.As(err, &api) || !api.Recoverable() || n.Load() != 1 {
		t.Fatalf("a recoverable reply should come back at once: %v after %d requests", err, n.Load())
	}
	var gen map[string]any
	if json.Unmarshal([]byte(api.FailedGeneration), &gen) != nil || gen["reason"] != "they are protected" {
		t.Fatalf("the whole failed generation should be kept: %q", api.FailedGeneration)
	}
}

func TestChatWaitsOutRateLimitsUntilTheDeadline(t *testing.T) {
	limited := []http.HandlerFunc{status(429), status(429), status(429), status(429), status(429), status(429), status(429)}
	c, n := server(t, append(limited, reply(`{"role":"assistant","content":"ok"}`))...)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if m, _, err := c.Chat(ctx, "m", nil, nil); err != nil || m.Content != "ok" || n.Load() != 8 {
		t.Fatalf("with a deadline, rate limits shouldn't use up attempts: %+v, %v after %d requests", m, err, n.Load())
	}
	c, n = server(t, limited...)
	if _, _, err := c.Chat(context.Background(), "m", nil, nil); err == nil || n.Load() != 5 {
		t.Fatalf("without a deadline, attempts still bound them: %v after %d requests", err, n.Load())
	}
}
