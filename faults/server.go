package faults

import (
	"context"
	"errors"
	"net/http"

	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

func Handler(in *Injector, version string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonhttp.Write(w, http.StatusOK, map[string]any{"status": "ok", "version": version})
	})
	mux.HandleFunc("GET /faults", func(w http.ResponseWriter, r *http.Request) {
		jsonhttp.Write(w, http.StatusOK, in.List())
	})
	mux.HandleFunc("POST /faults/{name}/start", func(w http.ResponseWriter, r *http.Request) {
		reply(w, in.Start(r.PathValue("name")))
	})
	mux.HandleFunc("POST /faults/{name}/stop", func(w http.ResponseWriter, r *http.Request) {
		reply(w, in.Stop(r.PathValue("name")))
	})
	return mux
}

func reply(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrUnknown):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// Client talks to an injector server.
type Client struct {
	BaseURL string
}

func (c Client) List(ctx context.Context) ([]Status, error) {
	var out []Status
	return out, c.do(ctx, http.MethodGet, "/faults", &out)
}

func (c Client) Start(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/faults/"+name+"/start", nil)
}

func (c Client) Stop(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/faults/"+name+"/stop", nil)
}

func (c Client) do(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	return jsonhttp.Do(req, out)
}
