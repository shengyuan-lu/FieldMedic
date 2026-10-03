// Package agent runs the FieldMedic loop: run every check, record what it saw.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
)

type Agent struct {
	Version      string
	Every        time.Duration
	HeartbeatURL string // pinged each tick so an off-box monitor notices if we stop
	Checks       []checks.Check
	Events       *events.Log
	Log          *slog.Logger

	lastTick atomic.Int64 // unix nanos
}

func (a *Agent) Run(ctx context.Context) {
	a.record("start", "fieldmedic started", map[string]any{"version": a.Version, "interval": a.Every.String()})
	t := time.NewTicker(a.Every)
	defer t.Stop()
	for {
		a.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *Agent) Tick(ctx context.Context) {
	a.lastTick.Store(time.Now().UnixNano())
	for _, c := range a.Checks {
		r, err := c.Run(ctx)
		if err != nil {
			a.record("error", c.Name()+" check failed", map[string]any{"check": c.Name(), "err": err.Error()})
			continue
		}
		data := map[string]any{"check": c.Name()}
		for k, v := range r.Data {
			data[k] = v
		}
		a.record("observe", r.Summary, data)
		for _, b := range checks.Breaches(c.Name(), r) {
			a.record("alert", fmt.Sprintf("%s %s %.1f >= %.1f", c.Name(), b.Metric, b.Value, b.Max),
				map[string]any{"check": c.Name(), "metric": b.Metric, "value": b.Value, "max": b.Max})
		}
	}
	a.heartbeat()
}

// Healthy reports whether the loop has ticked within the last three intervals.
func (a *Agent) Healthy() (bool, time.Time) {
	last := time.Unix(0, a.lastTick.Load()).UTC()
	return time.Since(last) <= 3*a.Every, last
}

func (a *Agent) record(kind, summary string, data map[string]any) {
	a.Events.Add(kind, summary, data)
	a.Log.Info(summary, "kind", kind, "data", data)
}

func (a *Agent) heartbeat() {
	if a.HeartbeatURL == "" {
		return
	}
	c := http.Client{Timeout: 10 * time.Second}
	resp, err := c.Get(a.HeartbeatURL)
	if err != nil {
		a.Log.Warn("heartbeat failed", "err", err)
		return
	}
	resp.Body.Close()
}
