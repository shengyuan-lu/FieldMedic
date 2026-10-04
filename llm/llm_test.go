package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeGroq replies to every request with content as the model's message.
func fakeGroq(t *testing.T, content string) Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 120, "completion_tokens": 30},
		})
	}))
	t.Cleanup(srv.Close)
	return Client{URL: srv.URL, Key: "k"}
}

func TestPropose(t *testing.T) {
	c := fakeGroq(t, `{"command":"truncate -s 0 /sandbox/runaway.log","risk":"low"}`)
	a, u, err := c.Propose(context.Background(), "m", "disk full")
	if err != nil || a.Command != "truncate -s 0 /sandbox/runaway.log" || a.Risk != RiskLow || u != (Usage{120, 30}) {
		t.Fatalf("a=%+v u=%+v err=%v", a, u, err)
	}

	if _, _, err := fakeGroq(t, "rm -rf /").Propose(context.Background(), "m", "disk full"); err == nil {
		t.Fatal("want error for a reply that isn't JSON")
	}
}
