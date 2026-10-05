package events

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecordExportsCheckValues(t *testing.T) {
	m := NewMetrics()
	m.Record("observe", map[string]any{"check": "disk", "used_pct": 42.5, "path": "/"})
	m.Record("alert", map[string]any{"check": "disk"})

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	for _, want := range []string{
		`fieldmedic_check_value{check="disk",metric="used_pct"} 42.5`,
		`fieldmedic_events_total{kind="alert"} 1`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestNilMetricsIsNoop(t *testing.T) {
	var m *Metrics
	m.Record("observe", map[string]any{"check": "disk", "used_pct": 1.0})
}

func TestIncidentMetrics(t *testing.T) {
	m := NewMetrics()
	m.Watch("disk", "cpu")
	m.Record(Detect, map[string]any{KeyIncident: 1, KeyCheck: "disk"})
	m.Record(Verify, map[string]any{KeyIncident: 1, KeyCheck: "disk", KeySeconds: 4.0})
	m.Record(Detect, map[string]any{KeyIncident: 2, KeyCheck: "cpu"})
	m.Record(Error, map[string]any{KeyIncident: 2, KeyCheck: "cpu", KeyFailure: FailureRateLimited})
	m.Record(Escalate, map[string]any{KeyIncident: 2, KeyCheck: "cpu"})

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	for _, want := range []string{
		`fieldmedic_incidents_opened_total{check="disk"} 1`,
		`fieldmedic_incident_outcomes_total{check="disk",outcome="repaired"} 1`,
		`fieldmedic_incident_outcomes_total{check="cpu",outcome="escalated"} 1`,
		`fieldmedic_incident_outcomes_total{check="cpu",outcome="resolved"} 0`, // watched, so it exists before the first one
		`fieldmedic_repair_seconds_bucket{check="disk",le="5"} 1`,
		`fieldmedic_investigation_failures_total{reason="rate_limited"} 1`,
		`fieldmedic_investigation_failures_total{reason="timeout"} 0`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %s", want)
		}
	}
}
