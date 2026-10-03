package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestRunOnce(t *testing.T) {
	var buf bytes.Buffer
	if err := run(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)), time.Hour, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"msg":"tick"`) {
		t.Fatalf("expected a tick log line, got %q", buf.String())
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, slog.New(slog.DiscardHandler), time.Hour, false); err != nil {
		t.Fatal(err)
	}
}

func TestInterval(t *testing.T) {
	t.Setenv("FIELDMEDIC_INTERVAL_SECONDS", "5")
	if got := interval(); got != 5*time.Second {
		t.Fatalf("got %v", got)
	}
	t.Setenv("FIELDMEDIC_INTERVAL_SECONDS", "junk")
	if got := interval(); got != 30*time.Second {
		t.Fatalf("got %v", got)
	}
}
