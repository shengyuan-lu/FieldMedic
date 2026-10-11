package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

type fakeMetrics struct {
	query      string
	start, end time.Time
	step       time.Duration
	pts        []host.Point
	err        error
}

func (f *fakeMetrics) Range(_ context.Context, q string, start, end time.Time, step time.Duration) ([]host.Point, error) {
	f.query, f.start, f.end, f.step = q, start, end, step
	return f.pts, f.err
}

func TestMetricHistory(t *testing.T) {
	now := time.Now()
	f := &fakeMetrics{pts: []host.Point{{Time: now.Add(-20 * time.Minute), Value: 0.1}, {Time: now.Add(-10 * time.Minute), Value: 2.98}, {Time: now, Value: 0.4}}}
	tool := MetricTools(f)[0]
	out, err := tool.Run(context.Background(), json.RawMessage(`{"metric":"load1"}`))
	if err != nil || f.query != "node_load1" || f.end.Sub(f.start) != 30*time.Minute || f.step != 90*time.Second {
		t.Fatalf("query %q over %v every %v: %v", f.query, f.end.Sub(f.start), f.step, err)
	}
	if !strings.Contains(out, "20m ago: 0.10\n") || !strings.Contains(out, "low 0.10, high 2.98 over 30m") {
		t.Fatalf("got %q", out)
	}
	if _, err := tool.Run(context.Background(), json.RawMessage(`{"metric":"load1","minutes":5}`)); err != nil || f.step != 15*time.Second {
		t.Fatalf("short span: step %v, %v", f.step, err)
	}
	if out, err := tool.Run(context.Background(), json.RawMessage(`{"metric":"nope"}`)); err == nil {
		t.Fatalf("unknown metric: %q", out)
	}
	f.err = errors.New("connection refused")
	if _, err := tool.Run(context.Background(), json.RawMessage(`{"metric":"cpu_busy_pct"}`)); err == nil {
		t.Fatal("want the Prometheus error")
	}
	f.err, f.pts = nil, nil
	if out, _ := tool.Run(context.Background(), json.RawMessage(`{"metric":"cpu_busy_pct"}`)); out != "(no data for that span)\n" {
		t.Fatalf("no data: %q", out)
	}
}

type fakeHistory []events.Incident

func (f fakeHistory) Incidents(int, int) ([]events.Incident, error) { return f, nil }

func TestPastIncidents(t *testing.T) {
	secs := 4.2
	h := fakeHistory{
		{ID: 3, Check: "disk", Status: events.StatusOpen, Start: time.Now()},
		{ID: 2, Check: "disk", Status: events.StatusRepaired, Seconds: &secs, Command: "rm /var/log/big.log", Diagnosis: "Log filled the disk", Start: time.Now().Add(-2 * time.Hour)},
		{ID: 1, Check: "load", Status: events.StatusResolved, Start: time.Now().Add(-3 * time.Hour)},
	}
	tool := HistoryTools(h)[0]
	out, _ := tool.Run(context.Background(), json.RawMessage(`{"check":"disk"}`))
	if out != "#2 2h ago check=disk outcome=repaired in 4s ran=\"rm /var/log/big.log\" diagnosis=\"Log filled the disk\"\n" {
		t.Fatalf("got %q", out)
	}
	if out, _ := tool.Run(context.Background(), json.RawMessage(`{}`)); strings.Count(out, "\n") != 2 || strings.Contains(out, "#3") {
		t.Fatalf("all checks, without the open one: %q", out)
	}
	if out, _ := tool.Run(context.Background(), json.RawMessage(`{"check":"cpu"}`)); out != "(no past incidents)\n" {
		t.Fatalf("got %q", out)
	}
}

// Every schema goes to the model API inside each request, so one invalid schema
// breaks every investigation.
func TestEveryToolSchemaIsValidJSON(t *testing.T) {
	all := slices.Concat(Tools(machine(), 950), ContainerTools(nil), MetricTools(&fakeMetrics{}), HistoryTools(fakeHistory{}))
	for _, tl := range all {
		var s struct {
			Type       string         `json:"type"`
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(tl.Params, &s); err != nil || s.Type != "object" {
			t.Errorf("%s: schema %s: %v", tl.Name, tl.Params, err)
		}
		if _, err := json.Marshal(llm.Tool{Name: tl.Name, Description: tl.Description, Parameters: tl.Params}); err != nil {
			t.Errorf("%s: %v", tl.Name, err)
		}
	}
}
