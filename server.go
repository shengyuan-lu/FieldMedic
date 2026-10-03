package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

//go:embed dashboard.html
var dashboardHTML []byte

func (a *agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(dashboardHTML)
	})
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		writeJSON(w, http.StatusOK, a.events.since(since))
	})
	return mux
}

// healthz reports stale if the loop has missed three ticks.
func (a *agent) healthz(w http.ResponseWriter, r *http.Request) {
	last := time.Unix(0, a.lastTick.Load()).UTC()
	status, code := "ok", http.StatusOK
	if time.Since(last) > 3*a.every {
		status, code = "stale", http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{"status": status, "version": version, "last_tick": last})
}

func (a *agent) serve(ctx context.Context, addr string) {
	srv := &http.Server{Addr: addr, Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		a.log.Error("http server stopped", "err", err)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
