package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/web"
)

var version = "dev" // set via -ldflags

const addr = ":8080"

func main() {
	once := flag.Bool("once", false, "run a single tick and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe the local agent and exit")
	flag.Parse()

	if *healthcheck {
		if err := web.Probe("http://localhost" + addr); err != nil {
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	a := &agent.Agent{
		Version:      version,
		Every:        interval(),
		HeartbeatURL: os.Getenv("FIELDMEDIC_HEARTBEAT_URL"),
		Checks:       checks.All(),
		Events:       events.NewLog(500),
		Log:          log,
	}
	if *once {
		a.Tick(ctx)
		return
	}
	go web.Serve(ctx, addr, web.Handler(a), log)
	a.Run(ctx)
}

func interval() time.Duration {
	if s, err := strconv.Atoi(os.Getenv("FIELDMEDIC_INTERVAL_SECONDS")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 30 * time.Second
}
