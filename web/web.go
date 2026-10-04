// Package web serves the agent's HTTP API and dashboard, and a client for it.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"strconv"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
)

//go:embed static
var static embed.FS

// Faults controls failure injection; faults.Client implements it.
type Faults interface {
	List(ctx context.Context) ([]faults.Status, error)
	Start(ctx context.Context, name faults.Name) error
	Stop(ctx context.Context, name faults.Name) error
}

// csrfHeader must be set on POSTs. Browsers can't add it cross-origin without a
// CORS preflight we never approve, so other sites can't trigger failures.
const csrfHeader = "X-FieldMedic"

func Handler(a *agent.Agent, fc Faults) http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(files))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		last, problems := a.Health()
		h := Health{Status: "ok", Version: a.Version, LastTick: last, Problems: problems}
		if a.Doctor != nil {
			h.Model = a.Doctor.Model
		}
		code := http.StatusOK
		if len(problems) > 0 {
			h.Status, code = "unhealthy", http.StatusServiceUnavailable
		}
		writeJSON(w, code, h)
	})
	if a.Metrics != nil {
		mux.Handle("GET /metrics", a.Metrics.Handler())
	}

	mux.HandleFunc("GET /api/thresholds", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, checks.Thresholds)
	})

	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		writeJSON(w, http.StatusOK, a.Events.Since(since))
	})

	mux.HandleFunc("GET /api/faults", func(w http.ResponseWriter, r *http.Request) {
		list, err := fc.List(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	mux.HandleFunc("POST /api/faults/{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(csrfHeader) == "" {
			http.Error(w, "missing "+csrfHeader+" header", http.StatusForbidden)
			return
		}
		name := faults.Name(r.PathValue("name"))
		var err error
		switch r.PathValue("action") {
		case "start":
			if err = fc.Start(r.Context(), name); err == nil {
				a.Record(events.Inject, "injected "+string(name)+" failure", map[string]any{"fault": name})
			}
		case "stop":
			if err = fc.Stop(r.Context(), name); err == nil {
				a.Record(events.Recover, "stopped "+string(name)+" failure", map[string]any{"fault": name})
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
