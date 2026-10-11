// Package agent is the doctor. Each tick it runs every check and records the
// readings. A check that stays over its limit opens an incident: the model
// investigates with read-only tools and proposes one command or escalates, the
// command runs if the safety check allows it, and the next readings verify it.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
)

type Agent struct {
	Version      string
	Every        time.Duration
	HeartbeatURL string // pinged while healthy so an off-box monitor notices if we stop
	HostRoot     string // where the host's filesystem is mounted; empty outside a container
	Checks       []checks.Check
	Events       *events.Log
	Metrics      *events.Metrics // optional
	Doctor       *Doctor         // optional; nil means observe only
	Log          *slog.Logger

	lastTick atomic.Int64      // unix nanos
	breached map[string]bool   // check/metric pairs over their limit; only Tick touches it
	failing  map[string]string // check -> its current error; only Tick touches it
	lastBeat time.Time         // only Tick touches it
}

func (a *Agent) Run(ctx context.Context) {
	a.Record(events.Start, "FieldMedic started", map[string]any{"version": a.Version, "interval": a.Every.String()})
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

// Tick runs every check at once (the CPU check alone samples for a second), then
// records the results in order.
func (a *Agent) Tick(ctx context.Context) {
	a.lastTick.Store(time.Now().UnixNano())
	results := make([]checks.Result, len(a.Checks))
	errs := make([]error, len(a.Checks))
	var wg sync.WaitGroup
	for i, c := range a.Checks {
		wg.Go(func() { results[i], errs[i] = runCheck(ctx, c) })
	}
	wg.Wait()
	for i, c := range a.Checks {
		if a.record(c.Name(), results[i], errs[i]) && a.Doctor != nil {
			a.Doctor.Step(ctx, c.Name(), results[i])
		}
	}
	if _, problems := a.Health(); a.HeartbeatURL != "" && len(problems) == 0 && time.Since(a.lastBeat) >= heartbeatEvery {
		a.lastBeat = time.Now()
		go a.heartbeat(ctx) // a slow monitor must not hold up the checks
	}
}

// heartbeatEvery spaces out pings: monitors expect one every few minutes, not one per tick.
const heartbeatEvery = time.Minute

// runCheck turns a panicking check into an error so one bad probe can't stop the loop.
func runCheck(ctx context.Context, c checks.Check) (r checks.Result, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return c.Run(ctx)
}

// record logs one check's outcome and alerts when it crosses a limit. It reports
// whether there was a reading.
func (a *Agent) record(name string, r checks.Result, err error) bool {
	if a.failing == nil {
		a.failing = map[string]string{}
	}
	if err != nil {
		if a.failing[name] != err.Error() { // once per new error, not every tick
			a.Record(events.Error, "Check "+name+" failed: "+err.Error(), map[string]any{events.KeyCheck: name, events.KeyError: err.Error()})
			a.failing[name] = err.Error()
		}
		return false
	}
	if _, ok := a.failing[name]; ok {
		delete(a.failing, name)
		a.Record(events.Recover, "Check "+name+" works again", map[string]any{events.KeyCheck: name})
	}
	data := map[string]any{events.KeyCheck: name}
	for k, v := range r.Data {
		data[k] = v
	}
	a.Record(events.Observe, r.Summary, data)
	if a.breached == nil {
		a.breached = map[string]bool{}
	}
	now := map[string]bool{}
	for _, b := range checks.Breaches(name, r) {
		key := name + "/" + b.Metric
		now[key] = true
		if !a.breached[key] { // alert once when the limit is crossed, not every tick
			a.Record(events.Alert, fmt.Sprintf("%s, over the %s limit", r.Summary, b.Threshold),
				map[string]any{events.KeyCheck: name, events.KeyMetric: b.Metric, events.KeyValue: b.Value, events.KeyMax: b.Max})
		}
	}
	for _, t := range checks.Thresholds[name] {
		key := name + "/" + t.Metric
		a.breached[key] = now[key]
	}
	return true
}

// Health returns the last tick time and anything that makes the agent unhealthy.
func (a *Agent) Health() (time.Time, []string) {
	last := time.Unix(0, a.lastTick.Load()).UTC()
	var problems []string
	if time.Since(last) > max(3*a.Every, time.Minute) {
		problems = append(problems, "no tick in the last minute")
	}
	if err := a.Events.Err(); err != nil {
		problems = append(problems, "event store: "+err.Error())
	}
	if a.HostRoot != "" {
		// An empty directory is the mount point left behind when the mount is missing.
		if empty, err := emptyDir(a.HostRoot); err != nil {
			problems = append(problems, "host filesystem: "+err.Error())
		} else if empty {
			problems = append(problems, "host filesystem: nothing mounted at "+a.HostRoot)
		}
	}
	return last, problems
}

// emptyDir reads one name, not the whole listing, since Health runs every tick.
func emptyDir(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

// Record adds an event to the dashboard feed and, except for readings (Prometheus
// keeps those), to the structured log.
func (a *Agent) Record(kind events.Kind, summary string, data map[string]any) {
	if r, n := utf8.DecodeRuneInString(summary); n > 0 {
		summary = string(unicode.ToUpper(r)) + summary[n:] // the model's diagnosis may start lowercase
	}
	a.Events.Add(kind, summary, data)
	a.Metrics.Record(kind, data)
	if kind != events.Observe {
		a.Log.Info(summary, "kind", kind, "data", data)
	}
}

func (a *Agent) heartbeat(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.HeartbeatURL, nil)
	if err == nil {
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	if err != nil {
		a.Log.Warn("heartbeat failed", "err", err)
	}
}
