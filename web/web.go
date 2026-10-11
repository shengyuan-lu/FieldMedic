// Package web serves the agent's HTTP API and dashboard, and a client for it.
package web

import (
	"cmp"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

//go:embed static
var static embed.FS

type Health struct {
	Status   string    `json:"status"`
	Version  string    `json:"version"`
	LastTick time.Time `json:"last_tick"`
	Model    string    `json:"model,omitempty"` // the models, in order; empty when repairs are off
	Fast     string    `json:"fast,omitempty"`  // the model that investigates first, if any
	Problems []string  `json:"problems,omitempty"`
	// Started and LastEvent let the dashboard notice an agent restart.
	Started   time.Time `json:"started"`
	LastEvent int       `json:"last_event"`
}

// Faults controls failure injection; faults.Client implements it.
type Faults interface {
	List(ctx context.Context) ([]faults.Status, error)
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
}

// History answers questions about past incidents; events.Store implements it.
type History interface {
	Incidents(limit, offset int) ([]events.Incident, error)
	Incident(id int) ([]events.Event, error)
	Stats(version string) (events.Stats, error)
}

// csrfHeader must be set on POSTs. Browsers can't add it cross-origin without a
// CORS preflight we never approve, so other sites can't trigger failures.
const csrfHeader = "X-FieldMedic"

// Handler serves the API and dashboard. hist may be nil, which turns off the
// history endpoints. With a login, changes from the internet need a session.
func Handler(a *agent.Agent, fc Faults, hist History, login Login) http.Handler {
	started := time.Now().UTC()
	mux := http.NewServeMux()
	auth := newSignIn(login)
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if csrfOK(w, r) {
			auth.login(w, r)
		}
	})
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if csrfOK(w, r) {
			auth.logout(w, r)
		}
	})
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		jsonhttp.Write(w, http.StatusOK, map[string]any{"needed": auth.needed(r), "signed_in": auth.needed(r) && auth.allowed(r), "user": auth.User})
	})
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(files))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		last, problems := a.Health()
		h := Health{Status: "ok", Version: a.Version, Started: started, LastTick: last, Problems: problems, LastEvent: a.Events.LastID()}
		if a.Doctor != nil {
			h.Model, h.Fast = strings.Join(a.Doctor.Models, ", "), a.Doctor.Fast
		}
		code := http.StatusOK
		if len(problems) > 0 {
			h.Status, code = "unhealthy", http.StatusServiceUnavailable
		}
		jsonhttp.Write(w, code, h)
	})
	if a.Metrics != nil {
		mux.Handle("GET /metrics", a.Metrics.Handler())
	}

	mux.HandleFunc("GET /api/thresholds", func(w http.ResponseWriter, r *http.Request) {
		jsonhttp.Write(w, http.StatusOK, checks.Thresholds)
	})

	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		jsonhttp.Write(w, http.StatusOK, a.Events.Since(since))
	})

	mux.HandleFunc("GET /api/faults", func(w http.ResponseWriter, r *http.Request) {
		list, err := fc.List(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonhttp.Write(w, http.StatusOK, list)
	})

	if hist != nil {
		mux.HandleFunc("GET /api/incidents", func(w http.ResponseWriter, r *http.Request) {
			limit, offset := queryInt(r, "limit", 20), queryInt(r, "offset", 0)
			reply(w, func() (any, error) { return hist.Incidents(min(max(limit, 1), 100), max(offset, 0)) })
		})
		mux.HandleFunc("GET /api/incidents/{id}", func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.Atoi(r.PathValue("id"))
			if err != nil {
				http.Error(w, "bad incident id", http.StatusBadRequest)
				return
			}
			reply(w, func() (any, error) { return hist.Incident(id) })
		})
		// The escalation email as it was sent, for the dashboard to show.
		mux.HandleFunc("GET /api/incidents/{id}/email", func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.Atoi(r.PathValue("id"))
			if err != nil {
				http.Error(w, "bad incident id", http.StatusBadRequest)
				return
			}
			evs, err := hist.Incident(id)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var last *events.Event
			for i := range evs {
				if evs[i].Kind == events.Escalate {
					last = &evs[i]
				}
			}
			if last == nil {
				http.Error(w, fmt.Sprintf("incident %d never escalated", id), http.StatusNotFound)
				return
			}
			reply(w, func() (any, error) {
				e, err := agent.EscalationOf(*last)
				if err != nil {
					return nil, err
				}
				subject, html, err := agent.EscalationEmail(e, origin(r))
				return map[string]string{"subject": subject, "html": html}, err
			})
		})
		mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
			reply(w, func() (any, error) { return hist.Stats(r.URL.Query().Get("version")) })
		})
	}

	mux.HandleFunc("POST /api/quiet", func(w http.ResponseWriter, r *http.Request) {
		if !csrfOK(w, r) {
			return
		}
		mins := queryInt(r, "minutes", 0)
		if a.Doctor == nil || mins < 1 || mins > 60 {
			http.Error(w, "minutes must be 1 to 60, with repairs on", http.StatusBadRequest)
			return
		}
		a.Doctor.Quiet(time.Now().Add(time.Duration(mins)*time.Minute), cmp.Or(r.URL.Query().Get("why"), "asked over the API"))
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/incidents/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if !csrfOK(w, r) {
			return
		}
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil {
			http.Error(w, "bad incident id", http.StatusBadRequest)
			return
		}
		if hist != nil { // every incident event is stored, so one with none doesn't exist
			if evs, err := hist.Incident(id); err == nil && len(evs) == 0 {
				http.Error(w, fmt.Sprintf("no incident %d", id), http.StatusNotFound)
				return
			}
		}
		action := r.PathValue("action")
		switch action {
		case "ack":
			a.Record(events.Operator, fmt.Sprintf("Operator acknowledged incident %d", id),
				map[string]any{events.KeyIncident: id, events.KeyAction: action})
		case "retry":
			if a.Doctor == nil {
				http.Error(w, "repairs are off", http.StatusConflict)
				return
			}
			if err := a.Doctor.Retry(id); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			a.Record(events.Operator, fmt.Sprintf("Operator asked FieldMedic to retry incident %d", id),
				map[string]any{events.KeyIncident: id, events.KeyAction: action})
		default:
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/faults/{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if !csrfOK(w, r) {
			return
		}
		name := r.PathValue("name")
		var err error
		switch r.PathValue("action") {
		case "start":
			if err = fc.Start(r.Context(), name); err == nil {
				a.Record(events.Inject, "Injected "+name+" fault", map[string]any{events.KeyFault: name})
			}
		case "stop":
			if err = fc.Stop(r.Context(), name); err == nil {
				a.Record(events.Recover, "Cleared "+name+" fault", map[string]any{events.KeyFault: name})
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/api/login" && r.URL.Path != "/api/logout" && !auth.allowed(r) {
			http.Error(w, "sign in to change anything", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func csrfOK(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get(csrfHeader) == "" {
		http.Error(w, "missing "+csrfHeader+" header", http.StatusForbidden)
		return false
	}
	return true
}

func queryInt(r *http.Request, key string, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil {
		return n
	}
	return def
}

// reply writes what get returns as JSON, or a 500 with the error.
func reply(w http.ResponseWriter, get func() (any, error)) {
	v, err := get()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonhttp.Write(w, http.StatusOK, v)
}
