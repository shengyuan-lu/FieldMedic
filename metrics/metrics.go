// Package metrics exposes FieldMedic's state in Prometheus format at /metrics.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/shengyuan-lu/fieldmedic/events"
)

type Metrics struct {
	reg    *prometheus.Registry
	value  *prometheus.GaugeVec
	events *prometheus.CounterVec
	tokens *prometheus.CounterVec
}

func NewMetrics() *Metrics {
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
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fieldmedic_llm_tokens_total",
			Help: "Tokens sent to and received from the model.",
		}, []string{"model", "direction"}),
	}
	m.reg.MustRegister(m.value, m.events, m.tokens, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Record counts an event, adds up model tokens, and exports each numeric field of a check result.
// A nil *Metrics ignores all calls.
func (m *Metrics) Record(kind events.Kind, data map[string]any) {
	if m == nil {
		return
	}
	m.events.WithLabelValues(string(kind)).Inc()
	if model, ok := data[events.KeyModel].(string); ok {
		in, _ := data[events.KeyInputTokens].(int)
		out, _ := data[events.KeyOutputTokens].(int)
		m.tokens.WithLabelValues(model, "input").Add(float64(in))
		m.tokens.WithLabelValues(model, "output").Add(float64(out))
	}
	check, _ := data[events.KeyCheck].(string)
	if kind != events.Observe || check == "" {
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
