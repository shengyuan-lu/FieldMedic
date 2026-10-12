package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
	"github.com/shengyuan-lu/fieldmedic/web"
)

// startQuiet is how long a fresh agent waits before opening incidents.
const startQuiet = time.Minute

// defaultAddr is where the agent serves its API and dashboard.
const defaultAddr = ":7700"

func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	once := fs.Bool("once", false, "run a single tick and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	root := os.Getenv("FIELDMEDIC_HOST_ROOT")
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
		HostRoot:     root,
		Checks:       checks.All(root),
		Events:       history,
		Metrics:      events.NewMetrics(),
		Log:          log,
	}
	var docker *host.Docker // nil: containers aren't watched
	if url := os.Getenv("FIELDMEDIC_DOCKER_URL"); url != "" {
		docker = &host.Docker{URL: url}
		a.Checks = append(a.Checks, checks.Containers{List: docker.List})
	}
	for _, c := range a.Checks {
		a.Metrics.Watch(c.Name())
	}
	// Repairs only where the host's filesystem is mounted for them, never on a
	// developer's laptop.
	key := os.Getenv("GROQ_API_KEY")
	if key != "" && root != "" {
		opened := 0 // without a store, numbering starts over
		if db != nil {
			if opened, err = db.LastIncident(); err != nil {
				return err
			}
		}
		a.Doctor = newDoctor(a, key, root, opened, docker, db)
		a.Doctor.Quiet(time.Now().Add(startQuiet), "FieldMedic just started, and starting loads the machine")
	}
	if db != nil {
		if err := closeUnfinished(db, a.Record); err != nil {
			return err
		}
	}
	if *once {
		a.Tick(ctx)
		return nil
	}
	if db != nil {
		go pruneDaily(ctx, db, log)
	}
	go a.Run(ctx)
	injector := faults.Client{BaseURL: env("FIELDMEDIC_INJECTOR_URL", "http://localhost:7701")}
	var hist web.History
	if db != nil {
		hist = db
	}
	return serve(ctx, env("FIELDMEDIC_ADDR", defaultAddr), web.Handler(a, injector, hist, web.ParseUsers(os.Getenv("FIELDMEDIC_DASHBOARD_USERS"))), log)
}

// defaultModels call tools on Groq, each with its own free-tier quota. Low effort
// keeps their thinking, most of their output tokens, short. defaultFast
// investigates first.
const (
	defaultModels = "openai/gpt-oss-120b,openai/gpt-oss-20b,qwen/qwen3.8-27b"
	defaultFast   = "openai/gpt-oss-20b"
	defaultEffort = "low"
)

func models() []string {
	var list []string
	for _, m := range strings.Split(env("FIELDMEDIC_MODELS", defaultModels), ",") {
		if m = strings.TrimSpace(m); m != "" {
			list = append(list, m)
		}
	}
	return list
}

func fastModel() string {
	if m := strings.TrimSpace(env("FIELDMEDIC_FAST_MODEL", defaultFast)); m != "none" {
		return m
	}
	return ""
}

func allModels() []string {
	return (&agent.Doctor{Models: models(), Fast: fastModel()}).All()
}

func groqChat(key, model, effort string) agent.ChatFunc {
	groq := llm.Client{URL: llm.GroqURL, Key: key, ReasoningEffort: effort}
	return func(ctx context.Context, msgs []llm.Message, tools []llm.Tool) (llm.Message, llm.Usage, error) {
		return groq.Chat(ctx, model, msgs, tools)
	}
}

// newDoctor sets up repairs; opened is the last incident number used. docker
// and db may be nil.
func newDoctor(a *agent.Agent, key, root string, opened int, docker *host.Docker, db *events.Store) *agent.Doctor {
	chats := map[string]agent.ChatFunc{}
	for _, m := range allModels() {
		chats[m] = groqChat(key, m, env("FIELDMEDIC_REASONING_EFFORT", defaultEffort))
	}
	machine := &host.Live{Root: root}
	tools := agent.Tools(machine, os.Getpid())
	policy := safety.Policy{Root: root}
	if docker != nil {
		tools = append(tools, agent.ContainerTools(docker)...)
		policy.Containers = docker
	}
	if url := os.Getenv("FIELDMEDIC_PROMETHEUS_URL"); url != "" {
		tools = append(tools, agent.MetricTools(host.Prometheus{URL: url})...)
	}
	if db != nil {
		tools = append(tools, agent.HistoryTools(db)...)
	}
	d := &agent.Doctor{
		Policy:  policy,
		Models:  models(),
		Fast:    fastModel(),
		Version: a.Version,
		Record:  a.Record,
		Opened:  opened,
		Investigate: func(ctx context.Context, model, check, briefing string, record agent.RecordFunc) (agent.Decision, error) {
			return agent.Investigate(ctx, agent.Investigation{
				Chat:      chats[model],
				Tools:     tools,
				First:     agent.FirstCall(check),
				Gate:      func(cmd string) error { _, err := policy.Check(cmd); return err },
				Explain:   policy.Explain,
				Restart:   docker != nil,
				Record:    record,
				MaxSteps:  agent.MaxSteps,
				MaxTokens: agent.MaxTokens,
			}, briefing)
		},
	}
	if n := notifiers(); len(n) > 0 {
		d.Notify = agent.NotifyAll(n, a.Record)
	}
	if os.Getenv("FIELDMEDIC_ROUTING") == "risk" {
		d.Assess = func(ctx context.Context, command string) (agent.Risk, string) {
			return agent.AssessRisk(ctx, machine, command)
		}
	}
	return d
}

// notifiers are the ways to reach a person that the environment configures.
func notifiers() []agent.Channel {
	dashboard := os.Getenv("FIELDMEDIC_DASHBOARD_URL")
	var list []agent.Channel
	if key, to := os.Getenv("FIELDMEDIC_RESEND_KEY"), os.Getenv("FIELDMEDIC_EMAIL_TO"); key != "" && to != "" {
		from := env("FIELDMEDIC_EMAIL_FROM", "FieldMedic <onboarding@resend.dev>")
		list = append(list, agent.Channel{Name: "email", Notifier: agent.Email{Key: key, From: from, To: to, Dashboard: dashboard}})
	}
	if url := os.Getenv("FIELDMEDIC_ALERT_WEBHOOK"); url != "" {
		list = append(list, agent.Channel{Name: "webhook", Notifier: agent.Webhook{URL: url, Dashboard: dashboard}})
	}
	return list
}

// closeUnfinished closes the incidents an earlier run left open or escalated, which
// this run doesn't know about; a problem still there opens a new one.
func closeUnfinished(db *events.Store, record agent.RecordFunc) error {
	list, err := db.Unfinished()
	for _, inc := range list {
		record(events.Resolve, "Closed when FieldMedic restarted; a new incident opens if the problem is still there",
			map[string]any{events.KeyIncident: inc.ID, events.KeyCheck: inc.Check, events.KeyRestart: true})
	}
	return err
}

// retention is how long decisions stay in the store.
const retention = 90 * 24 * time.Hour

// openStore opens the database named by FIELDMEDIC_DB, if any, and prunes it.
func openStore(log *slog.Logger) (*events.Store, error) {
	path := os.Getenv("FIELDMEDIC_DB")
	if path == "" {
		return nil, nil
	}
	db, err := events.OpenStore(path)
	if err != nil {
		return nil, err
	}
	prune(db, log)
	return db, nil
}

// pruneDaily keeps a long-running agent's store within retention.
func pruneDaily(ctx context.Context, db *events.Store, log *slog.Logger) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune(db, log)
		}
	}
}

func prune(db *events.Store, log *slog.Logger) {
	if n, err := db.Prune(time.Now().Add(-retention)); err != nil {
		log.Warn("pruning the store failed", "err", err)
	} else if n > 0 {
		log.Info("pruned old events", "events", n)
	}
}

func runInjector(ctx context.Context, _ []string) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	self, err := os.Executable()
	if err != nil {
		return err
	}
	in := faults.NewInjector(faults.Defaults(env("FIELDMEDIC_FAULT_DIR", "/faults"), self)...)
	if err := in.StopAll(); err != nil {
		log.Warn("cleanup failed", "err", err)
	}
	defer in.StopAll()
	return serve(ctx, env("FIELDMEDIC_ADDR", ":7701"), faults.Handler(in, Version), log)
}

// runFault is one fault process: it runs until the injector or the agent stops it.
func runFault(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "cpu":
		faults.BurnCPU(ctx)
	case len(args) == 1 && args[0] == "memory":
		faults.HoldMemory(ctx, faults.MemoryTargetPct, faults.MemoryMaxBytes)
	case len(args) == 1 && args[0] == "oom":
		return faults.ExhaustMemory(ctx)
	case len(args) == 2 && args[0] == "log":
		return faults.WriteLog(ctx, args[1])
	case len(args) == 0:
		return errors.New("usage: fieldmedic fault <cpu|memory|oom|log PATH>")
	default:
		return fmt.Errorf("%w: %s", faults.ErrUnknown, args[0])
	}
	return nil
}

// runHealthcheck backs the HEALTHCHECK, which leaves out -model so a Groq outage doesn't mark the agent unhealthy.
func runHealthcheck(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	model := fs.Bool("model", false, "also check the model API: key, network, and each model")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := (web.Client{BaseURL: "http://localhost" + env("FIELDMEDIC_ADDR", defaultAddr)}).Health(ctx); err != nil || !*model {
		return err
	}
	key := os.Getenv("GROQ_API_KEY")
	if key == "" {
		return errors.New("GROQ_API_KEY is not set, so repairs are off")
	}
	// Check them all, so one bad name doesn't hide another.
	var errs []error
	for _, name := range allModels() {
		if err := (llm.Client{URL: llm.GroqURL, Key: key}).CheckModel(ctx, name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		fmt.Fprintf(stdout, "model API ok: %s\n", name)
	}
	return errors.Join(errs...)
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
