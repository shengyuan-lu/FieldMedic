package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"syscall"
	"time"
)

type agent struct {
	log          *slog.Logger
	events       *eventLog
	every        time.Duration
	heartbeatURL string
	lastTick     atomic.Int64 // unix nanos
}

func newAgent(log *slog.Logger, every time.Duration) *agent {
	return &agent{log: log, events: newEventLog(500), every: every}
}

func (a *agent) run(ctx context.Context) {
	a.record("start", "fieldmedic started", map[string]any{"version": version, "interval": a.every.String()})
	t := time.NewTicker(a.every)
	defer t.Stop()
	for {
		a.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *agent) tick(ctx context.Context) {
	a.lastTick.Store(time.Now().UnixNano())
	if pct, err := diskUsedPct("/"); err != nil {
		a.record("error", "disk stat failed", map[string]any{"err": err.Error()})
	} else {
		a.record("observe", fmt.Sprintf("disk / %.1f%% used", pct), map[string]any{"disk_used_pct": pct})
	}
	a.heartbeat(ctx)
}

// record appends to the dashboard feed and the structured log.
func (a *agent) record(kind, summary string, data map[string]any) {
	a.events.add(kind, summary, data)
	a.log.Info(summary, "kind", kind, "data", data)
}

// heartbeat pings an off-box monitor so it can alert when pings stop.
func (a *agent) heartbeat(ctx context.Context) {
	if a.heartbeatURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.heartbeatURL, nil)
	if err == nil {
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	if err != nil {
		a.log.Warn("heartbeat failed", "err", err)
	}
}

func diskUsedPct(path string) (float64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	used := st.Blocks - st.Bfree
	return float64(used) / float64(used+st.Bavail) * 100, nil
}
