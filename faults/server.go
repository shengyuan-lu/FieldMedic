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
	return out, jsonhttp.Call(ctx, http.MethodGet, c.BaseURL+"/faults", nil, &out)
}

func (c Client) Start(ctx context.Context, name string) error {
	return jsonhttp.Call(ctx, http.MethodPost, c.BaseURL+"/faults/"+name+"/start", nil, nil)
}

func (c Client) Stop(ctx context.Context, name string) error {
	return jsonhttp.Call(ctx, http.MethodPost, c.BaseURL+"/faults/"+name+"/stop", nil, nil)
}
