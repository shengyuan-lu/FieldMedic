package events

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Incident outcomes as metric labels. An escalated incident that later clears
// counts as escalated and then resolved.
const (
	OutcomeRepaired  = "repaired"
	OutcomeEscalated = "escalated"
	OutcomeResolved  = "resolved"
)

var outcomeOf = map[Kind]string{Verify: OutcomeRepaired, Escalate: OutcomeEscalated, Resolve: OutcomeResolved}

type Metrics struct {
	reg      *prometheus.Registry
	value    *prometheus.GaugeVec
	events   *prometheus.CounterVec
	tokens   *prometheus.CounterVec
	opened   *prometheus.CounterVec
	outcomes *prometheus.CounterVec
	repair   *prometheus.HistogramVec
	failures *prometheus.CounterVec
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
		opened: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fieldmedic_incidents_opened_total",
			Help: "Incidents opened, by check.",
		}, []string{"check"}),
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fieldmedic_incident_outcomes_total",
			Help: "How incidents ended: repaired, escalated to a person, or resolved on their own.",
		}, []string{"check", "outcome"}),
		repair: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "fieldmedic_repair_seconds",
			Help:    "Time from an incident opening to its check back under the limit after a repair.",
			Buckets: []float64{2, 5, 10, 20, 30, 60, 120, 300},
		}, []string{"check"}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fieldmedic_investigation_failures_total",
			Help: "Investigations that ended without a decision, by reason.",
		}, []string{"reason"}),
	}
	m.reg.MustRegister(m.value, m.events, m.tokens, m.opened, m.outcomes, m.repair, m.failures,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	for _, r := range Failures {
		m.failures.WithLabelValues(r)
	}
	return m
}

// Watch starts the incident series of each check at zero: increase() can't see
// the first event of a series that doesn't exist yet, so the first escalation
// would never alert. A nil *Metrics ignores it.
func (m *Metrics) Watch(checks ...string) {
	if m == nil {
		return
	}
	for _, c := range checks {
		m.opened.WithLabelValues(c)
		for _, o := range outcomeOf {
			m.outcomes.WithLabelValues(c, o)
		}
	}
}

// Record counts an event, adds up model tokens, follows incidents, and exports
// each numeric field of a check result. A nil *Metrics ignores all calls.
func (m *Metrics) Record(kind Kind, data map[string]any) {
	if m == nil {
		return
	}
	m.events.WithLabelValues(string(kind)).Inc()
	if model, ok := data[KeyModel].(string); ok {
		in, _ := data[KeyInputTokens].(int)
		out, _ := data[KeyOutputTokens].(int)
		m.tokens.WithLabelValues(model, "input").Add(float64(in))
		m.tokens.WithLabelValues(model, "output").Add(float64(out))
	}
	check, _ := data[KeyCheck].(string)
	if _, ok := data[KeyIncident]; ok {
		switch kind {
		case Detect:
			m.opened.WithLabelValues(check).Inc()
		case Verify, Escalate, Resolve:
			m.outcomes.WithLabelValues(check, outcomeOf[kind]).Inc()
		}
		if s, ok := data[KeySeconds].(float64); ok && kind == Verify {
			m.repair.WithLabelValues(check).Observe(s)
		}
		if f, ok := data[KeyFailure].(string); ok {
			m.failures.WithLabelValues(f).Inc()
		}
	}
	if kind != Observe || check == "" {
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
