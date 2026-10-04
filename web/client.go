package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
)

type Health struct {
	Status   string    `json:"status"`
	Version  string    `json:"version"`
	LastTick time.Time `json:"last_tick"`
	Model    string    `json:"model,omitempty"` // empty when repairs are off
	Problems []string  `json:"problems,omitempty"`
}

// Client talks to a running agent; the CLI uses it.
type Client struct {
	BaseURL string
}

func (c Client) Health(ctx context.Context) (Health, error) {
	var h Health
	return h, c.do(ctx, http.MethodGet, "/healthz", &h)
}

func (c Client) Events(ctx context.Context) ([]events.Event, error) {
	var evs []events.Event
	return evs, c.do(ctx, http.MethodGet, "/api/events", &evs)
}

func (c Client) Faults(ctx context.Context) ([]faults.Status, error) {
	var list []faults.Status
	return list, c.do(ctx, http.MethodGet, "/api/faults", &list)
}

func (c Client) Inject(ctx context.Context, name faults.Name) error {
	return c.do(ctx, http.MethodPost, "/api/faults/"+string(name)+"/start", nil)
}

func (c Client) Recover(ctx context.Context, name faults.Name) error {
	return c.do(ctx, http.MethodPost, "/api/faults/"+string(name)+"/stop", nil)
}

func (c Client) do(ctx context.Context, method, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
