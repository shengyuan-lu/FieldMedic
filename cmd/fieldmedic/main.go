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
)

var version = "dev" // set via -ldflags

func main() {
	once := flag.Bool("once", false, "run a single tick and exit")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	run(ctx, slog.New(slog.NewJSONHandler(os.Stdout, nil)), interval(), *once)
}

func interval() time.Duration {
	if s, err := strconv.Atoi(os.Getenv("FIELDMEDIC_INTERVAL_SECONDS")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 30 * time.Second
}

func run(ctx context.Context, log *slog.Logger, every time.Duration, once bool) {
	log.Info("starting", "version", version, "interval", every.String())

	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		log.Info("tick")
		if once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
