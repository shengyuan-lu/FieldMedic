package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

var version = "dev" // set via -ldflags

const addr = ":8080"

func main() {
	once := flag.Bool("once", false, "run a single tick and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe the local /healthz and exit")
	flag.Parse()

	if *healthcheck {
		os.Exit(probe("http://localhost" + addr + "/healthz"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a := newAgent(slog.New(slog.NewJSONHandler(os.Stdout, nil)), interval())
	a.heartbeatURL = os.Getenv("FIELDMEDIC_HEARTBEAT_URL")
	if *once {
		a.tick(ctx)
		return
	}
	go a.serve(ctx, addr)
	a.run(ctx)
}

func interval() time.Duration {
	if s, err := strconv.Atoi(os.Getenv("FIELDMEDIC_INTERVAL_SECONDS")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 30 * time.Second
}

func probe(url string) int {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
