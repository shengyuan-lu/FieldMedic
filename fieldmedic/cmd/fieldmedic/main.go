// Command fieldmedic is the on-box agent. Placeholder loop until the
// metrics, agent, and safety packages land.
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

var version = "dev" // overridden at build time via -ldflags

func main() {
	once := flag.Bool("once", false, "run a single tick and exit")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, slog.New(slog.NewJSONHandler(os.Stdout, nil)), interval(), *once); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func interval() time.Duration {
	if s, err := strconv.Atoi(os.Getenv("FIELDMEDIC_INTERVAL_SECONDS")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 30 * time.Second
}

func run(ctx context.Context, log *slog.Logger, every time.Duration, once bool) error {
	log.Info("starting", "version", version, "interval", every.String())

	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		log.Info("tick")
		if once {
			return nil
		}
		select {
		case <-ctx.Done():
			log.Info("shutting down")
			return nil
		case <-ticker.C:
		}
	}
}
