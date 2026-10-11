package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
)

// MetricReader reads metric history; host.Prometheus is one.
type MetricReader interface {
	Range(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]host.Point, error)
}

// metrics are the series metric_history offers, as Node Exporter names them.
var metrics = map[string]string{
	"cpu_busy_pct":    `100 * (1 - avg(rate(node_cpu_seconds_total{mode=~"idle|iowait"}[1m])))`,
	"cpu_iowait_pct":  `100 * avg(rate(node_cpu_seconds_total{mode="iowait"}[1m]))`,
	"load1":           `node_load1`,
	"tasks_running":   `node_procs_running`,
	"tasks_blocked":   `node_procs_blocked`,
	"memory_used_pct": `100 * (1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)`,
	"swap_used_pct":   `100 * (1 - node_memory_SwapFree_bytes / node_memory_SwapTotal_bytes)`,
	"disk_used_pct":   `100 * (1 - node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes{mountpoint="/"})`,
}

const (
	defaultHistoryMinutes = 30
	maxHistoryMinutes     = 24 * 60
	historyPoints         = 20
)

func MetricTools(r MetricReader) []Tool {
	names := slices.Sorted(maps.Keys(metrics))
	enum, _ := json.Marshal(names)
	return []Tool{{
		Name: "metric_history",
		Description: "How a host metric moved over the last minutes (30 by default): about 20 evenly spaced readings, " +
			"oldest first, with the low and high. Use it to tell a brief spike from a steady climb.",
		Params: schema(fmt.Sprintf(`"metric": {"type": "string", "enum": %s}, "minutes": {"type": "integer"}`, enum), "metric"),
		Run: withArgs(func(ctx context.Context, a struct {
			Metric  string
			Minutes int
		}) (string, error) {
			q, ok := metrics[a.Metric]
			if !ok {
				return "", fmt.Errorf("no metric %q; choose one of %s", a.Metric, strings.Join(names, ", "))
			}
			span := time.Duration(min(cmp.Or(a.Minutes, defaultHistoryMinutes), maxHistoryMinutes)) * time.Minute
			end := time.Now()
			pts, err := r.Range(ctx, q, end.Add(-span), end, max(span/historyPoints, 15*time.Second))
			if err != nil {
				return "", err
			}
			if len(pts) == 0 {
				return "(no data for that span)\n", nil
			}
			var b strings.Builder
			lo, hi := pts[0].Value, pts[0].Value
			for _, p := range pts {
				lo, hi = min(lo, p.Value), max(hi, p.Value)
				fmt.Fprintf(&b, "%s ago: %.2f\n", humanAge(end.Sub(p.Time).Seconds()), p.Value)
			}
			fmt.Fprintf(&b, "low %.2f, high %.2f over %s\n", lo, hi, humanAge(span.Seconds()))
			return b.String(), nil
		}),
	}}
}

// IncidentHistory lists past incidents, newest first; events.Store is one.
type IncidentHistory interface {
	Incidents(limit, offset int) ([]events.Incident, error)
}

const pastIncidents = 10

func HistoryTools(h IncidentHistory) []Tool {
	return []Tool{{
		Name: "past_incidents",
		Description: "This machine's most recent finished incidents, optionally for one check: what was wrong, " +
			"what FieldMedic ran, and how it ended. Use it to see whether this has happened before.",
		Params: schema(`"check": {"type": "string"}`),
		Run: withArgs(func(_ context.Context, a struct{ Check string }) (string, error) {
			list, err := h.Incidents(100, 0)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			n := 0
			for _, inc := range list {
				if inc.Status == events.StatusOpen || a.Check != "" && inc.Check != a.Check {
					continue
				}
				fmt.Fprintf(&b, "#%d %s ago check=%s outcome=%s", inc.ID, humanAge(time.Since(inc.Start).Seconds()), inc.Check, inc.Status)
				if inc.Seconds != nil {
					fmt.Fprintf(&b, " in %.0fs", *inc.Seconds)
				}
				if inc.Command != "" {
					fmt.Fprintf(&b, " ran=%q", inc.Command)
				}
				if inc.Diagnosis != "" {
					fmt.Fprintf(&b, " diagnosis=%q", inc.Diagnosis)
				}
				b.WriteString("\n")
				if n++; n == pastIncidents {
					break
				}
			}
			if n == 0 {
				return "(no past incidents)\n", nil
			}
			return b.String(), nil
		}),
	}}
}
