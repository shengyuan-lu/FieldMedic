package metrics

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
