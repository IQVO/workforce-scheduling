package telemetry

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// KPIMetrics are the series of the two processes of the KPI data product (ADR 0021): the projector's counter of messages by
// outcome, the instant it last applied one and its stops nobody asked for, and the reports process's request counters. Each
// process owns a registry of its own, so a series that is not its own is never exposed. No label holds an associate, a shift or
// any text read from a message: outcomes are a closed set and routes are router patterns.
type KPIMetrics struct {
	registry    *prometheus.Registry
	messages    *prometheus.CounterVec
	lastApplied prometheus.Gauge
	stopped     prometheus.Counter
	requests    *prometheus.CounterVec
	durations   *prometheus.HistogramVec
}

// kpiOutcomes are the outcomes of the KPI consumer, the whole label set of its counter; anything else is counted as "other".
var kpiOutcomes = []string{"applied", "duplicate", "stale", "unknown", "poison", "retried", "other"}

// NewKPIMetrics builds the registry and registers every collector.
func NewKPIMetrics() (*KPIMetrics, error) {
	m := &KPIMetrics{
		registry: prometheus.NewRegistry(),
		messages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "workforce_scheduling_kpi_messages_total", Help: "Messages of the KPI projector by outcome (applied, duplicate, stale, unknown, poison, retried).",
		}, []string{"outcome"}),
		lastApplied: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "workforce_scheduling_kpi_last_applied_timestamp_seconds", Help: "When the KPI projection last changed (0 before the first).",
		}),
		stopped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_kpi_consumer_stopped_total", Help: "Times the KPI consumer ended on its own (a commit or a dead-letter write failed); the process exits right after, so the pod restarts.",
		}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "workforce_scheduling_reports_http_requests_total", Help: "Requests of the reports process by method, route pattern and status.",
		}, []string{"method", "route", "status"}),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "workforce_scheduling_reports_http_request_duration_seconds", Help: "Request duration of the reports process by method and route pattern.", Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
	}
	for _, c := range []prometheus.Collector{collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.messages, m.lastApplied, m.stopped, m.requests, m.durations} {
		if err := m.registry.Register(c); err != nil {
			return nil, err
		}
	}
	for _, outcome := range kpiOutcomes {
		m.messages.WithLabelValues(outcome)
	}
	return m, nil
}

// Handler is the GET /metrics scrape handler.
func (m *KPIMetrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// MessageHandled counts one message of the KPI consumer by outcome (one failed attempt is "retried").
func (m *KPIMetrics) MessageHandled(_ context.Context, outcome string) {
	if !slices.Contains(kpiOutcomes, outcome) {
		outcome = "other"
	}
	m.messages.WithLabelValues(outcome).Inc()
}

// Applied stamps the instant the projection last changed.
func (m *KPIMetrics) Applied(_ context.Context, at time.Time) {
	m.lastApplied.Set(float64(at.UnixNano()) / 1e9)
}

// ConsumerStopped counts one end of the KPI consumer that nobody asked for.
func (m *KPIMetrics) ConsumerStopped() { m.stopped.Inc() }

// ObserveHTTP records one finished request of the reports process; route is the router pattern, never the raw path.
func (m *KPIMetrics) ObserveHTTP(method, route string, status int, took time.Duration) {
	m.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	m.durations.WithLabelValues(method, route).Observe(took.Seconds())
}
