package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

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

func (c Client) Inject(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/api/faults/"+name+"/start", nil)
}

func (c Client) Recover(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/api/faults/"+name+"/stop", nil)
}

func (c Client) do(ctx context.Context, method, path string, out any) error {
	return jsonhttp.Call(ctx, method, c.BaseURL+path, http.Header{csrfHeader: {"1"}}, out)
}

func (c Client) Ack(ctx context.Context, incident int) error {
	return c.do(ctx, http.MethodPost, "/api/incidents/"+strconv.Itoa(incident)+"/ack", nil)
}

func (c Client) Retry(ctx context.Context, incident int) error {
	return c.do(ctx, http.MethodPost, "/api/incidents/"+strconv.Itoa(incident)+"/retry", nil)
}
