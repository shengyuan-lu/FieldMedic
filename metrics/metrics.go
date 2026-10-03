// Package metrics exposes FieldMedic's state in Prometheus format at /metrics.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	reg    *prometheus.Registry
	value  *prometheus.GaugeVec
	events *prometheus.CounterVec
}

func New() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		value: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "fieldmedic_check_value",
			Help: "Latest numeric value reported by a check.",
		}, []string{"check", "metric"}),
		events: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fieldmedic_events_total",
			Help: "Events recorded by the agent, by kind.",
		}, []string{"kind"}),
	}
	m.reg.MustRegister(m.value, m.events, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Record counts an event and, for check results, exports each numeric field.
// A nil *Metrics ignores all calls.
func (m *Metrics) Record(kind string, data map[string]any) {
	if m == nil {
		return
	}
	m.events.WithLabelValues(kind).Inc()
	check, _ := data["check"].(string)
	if kind != "observe" || check == "" {
		return
	}
	for k, v := range data {
		if f, ok := v.(float64); ok {
			m.value.WithLabelValues(check, k).Set(f)
		}
	}
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
