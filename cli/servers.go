package cli

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/metrics"
	"github.com/shengyuan-lu/fieldmedic/repair"
	"github.com/shengyuan-lu/fieldmedic/web"
)

func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	once := fs.Bool("once", false, "run a single tick and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	var audit io.ReadWriter // nil: no audit log (local development)
	if path := os.Getenv("FIELDMEDIC_AUDIT_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		audit = f
	}
	history := events.NewLog(1000, audit)
	if audit != nil {
		if err := history.Load(audit); err != nil {
			log.Warn("audit log replay stopped early", "err", err)
		}
	}
	a := &agent.Agent{
		Version:      Version,
		Every:        interval(),
		HeartbeatURL: os.Getenv("FIELDMEDIC_HEARTBEAT_URL"),
		Sandbox:      os.Getenv("FIELDMEDIC_SANDBOX"),
		Checks:       checks.All(),
		Events:       history,
		Metrics:      metrics.New(),
		Log:          log,
	}
	if key := os.Getenv("GROQ_API_KEY"); key != "" && a.Sandbox != "" {
		model := env("FIELDMEDIC_MODEL", "openai/gpt-oss-20b") // supports strict JSON on Groq
		groq := llm.Client{URL: llm.GroqURL, Key: key}
		a.Doctor = &repair.Doctor{
			Sandbox: a.Sandbox,
			Model:   model,
			Sustain: 3,
			Record:  a.Record,
			Opened:  repair.LastIncident(history.Since(0)),
			Propose: func(ctx context.Context, evidence string) (llm.Action, llm.Usage, error) {
				return groq.Propose(ctx, model, evidence)
			},
		}
	}
	if *once {
		a.Tick(ctx)
		return nil
	}
	go a.Run(ctx)
	injector := faults.Client{BaseURL: env("FIELDMEDIC_INJECTOR_URL", "http://localhost:8081")}
	return serve(ctx, env("FIELDMEDIC_ADDR", ":8080"), web.Handler(a, injector), log)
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
