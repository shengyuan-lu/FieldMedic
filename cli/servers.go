package cli

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/containers"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/harness"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/metrics"
	"github.com/shengyuan-lu/fieldmedic/notify"
	"github.com/shengyuan-lu/fieldmedic/repair"
	"github.com/shengyuan-lu/fieldmedic/safety"
	"github.com/shengyuan-lu/fieldmedic/store"
	"github.com/shengyuan-lu/fieldmedic/web"
)

func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	once := fs.Bool("once", false, "run a single tick and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	db, err := openStore(log)
	if err != nil {
		return err
	}
	history := events.NewLog(1000, nil) // no history without a store (local development)
	if db != nil {
		defer db.Close()
		recent, err := db.Recent(1000)
		if err != nil {
			return err
		}
		history = events.NewLog(1000, db)
		history.Seed(recent)
	}
	a := &agent.Agent{
		Version:      Version,
		Every:        interval(),
		HeartbeatURL: os.Getenv("FIELDMEDIC_HEARTBEAT_URL"),
		Sandbox:      os.Getenv("FIELDMEDIC_SANDBOX"),
		Checks:       checks.All(),
		Events:       history,
		Metrics:      metrics.NewMetrics(),
		Log:          log,
	}
	var docker *containers.Docker // nil: containers aren't watched
	if url := os.Getenv("FIELDMEDIC_DOCKER_URL"); url != "" {
		docker = &containers.Docker{URL: url}
		a.Checks = append(a.Checks, checks.Containers{List: docker.List})
	}
	if key := os.Getenv("GROQ_API_KEY"); key != "" && a.Sandbox != "" {
		a.Doctor = newDoctor(a, key, history, docker)
	}
	if *once {
		a.Tick(ctx)
		return nil
	}
	go a.Run(ctx)
	injector := faults.Client{BaseURL: env("FIELDMEDIC_INJECTOR_URL", "http://localhost:8081")}
	var hist web.History
	if db != nil {
		hist = db
	}
	return serve(ctx, env("FIELDMEDIC_ADDR", ":8080"), web.Handler(a, injector, hist), log)
}

// defaultModel supports tool calling on Groq.
const defaultModel = "openai/gpt-oss-20b"

// Investigation limits: enough steps to look at processes, files and logs, and a
// token cap so a confused model can't run up a bill.
const (
	maxSteps  = 12
	maxTokens = 60_000
)

func newDoctor(a *agent.Agent, key string, history *events.Log, docker *containers.Docker) *repair.Doctor {
	model := env("FIELDMEDIC_MODEL", defaultModel)
	groq := llm.Client{URL: llm.GroqURL, Key: key}
	machine := &host.Live{Root: env("FIELDMEDIC_HOST_ROOT", "/"), Sandbox: a.Sandbox, HostSandbox: os.Getenv("FIELDMEDIC_HOST_SANDBOX")}
	tools := harness.Tools(machine, os.Getpid())
	policy := safety.Policy{Sandbox: a.Sandbox}
	if docker != nil {
		tools = append(tools, harness.ContainerTools(docker)...)
		policy.Containers = docker
	}
	d := &repair.Doctor{
		Policy: policy,
		Model:  model,
		Record: a.Record,
		Opened: repair.LastIncident(history.Since(0)),
		Investigate: func(ctx context.Context, check, briefing string, record harness.RecordFunc) (harness.Decision, error) {
			return harness.Investigate(ctx, harness.Investigation{
				Chat: func(ctx context.Context, msgs []llm.Message, tools []llm.Tool) (llm.Message, llm.Usage, error) {
					return groq.Chat(ctx, model, msgs, tools)
				},
				Tools:     tools,
				First:     harness.FirstCall(check),
				Gate:      func(cmd string) error { _, err := policy.Check(cmd); return err },
				Restart:   docker != nil,
				Record:    record,
				MaxSteps:  maxSteps,
				MaxTokens: maxTokens,
			}, briefing)
		},
	}
	if url := os.Getenv("FIELDMEDIC_ALERT_WEBHOOK"); url != "" {
		hook := notify.Webhook{URL: url, Dashboard: os.Getenv("FIELDMEDIC_DASHBOARD_URL")}
		d.Notify = func(e repair.Escalation) {
			data := map[string]any{events.KeyIncident: e.Incident}
			if err := hook.Send(context.Background(), e); err != nil {
				data["err"] = err.Error()
				a.Record(events.Error, "Operator notification failed: "+err.Error(), data)
				return
			}
			a.Record(events.Notify, "Operator notified", data)
		}
	}
	return d
}

// retention is how long decisions stay in the store.
const retention = 90 * 24 * time.Hour

// openStore opens the database named by FIELDMEDIC_DB, if any. On first use it
// imports events.jsonl from the same directory, the audit log before the store.
func openStore(log *slog.Logger) (*store.Store, error) {
	path := os.Getenv("FIELDMEDIC_DB")
	if path == "" {
		return nil, nil
	}
	db, err := store.OpenStore(path)
	if err != nil {
		return nil, err
	}
	if f, err := os.Open(filepath.Join(filepath.Dir(path), "events.jsonl")); err == nil {
		if n, err := db.Import(f); err == nil {
			log.Info("imported the old audit log", "events", n)
		}
		f.Close()
	}
	if n, err := db.Prune(time.Now().Add(-retention)); err != nil {
		log.Warn("pruning the store failed", "err", err)
	} else if n > 0 {
		log.Info("pruned old events", "events", n)
	}
	return db, nil
}

func runInjector(ctx context.Context, _ []string) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	in := faults.NewInjector(faults.Defaults(env("FIELDMEDIC_SANDBOX", "/sandbox"))...)
	if err := in.StopAll(); err != nil {
		log.Warn("cleanup failed", "err", err)
	}
	defer in.StopAll()
	return serve(ctx, env("FIELDMEDIC_ADDR", ":8081"), faults.Handler(in, Version), log)
}

func runHealthcheck(ctx context.Context, _ []string) error {
	_, err := web.Client{BaseURL: "http://localhost" + env("FIELDMEDIC_ADDR", ":8080")}.Health(ctx)
	return err
}

func serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", addr, "version", Version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

func interval() time.Duration {
	if s, err := strconv.Atoi(os.Getenv("FIELDMEDIC_INTERVAL_SECONDS")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return time.Second
}
