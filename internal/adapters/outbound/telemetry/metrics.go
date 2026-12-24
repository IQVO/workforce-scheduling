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

// Metrics owns a private Prometheus registry (the Go runtime and process collectors plus the HTTP
// request counters the REST adapter reports into) and serves it on GET /metrics.
type Metrics struct {
	registry  *prometheus.Registry
	requests  *prometheus.CounterVec
	durations *prometheus.HistogramVec
	purged    prometheus.Counter

	outboxPublished prometheus.Counter
	outboxFailed    prometheus.Counter
	outboxPurged    prometheus.Counter

	relayPasses       prometheus.Counter
	outboxPurgePasses prometheus.Counter

	labourPlanMessages    *prometheus.CounterVec
	labourPlanLastApplied prometheus.Gauge
	consumerStopped       prometheus.Counter

	attendance *attendanceMetrics
}

// NewMetrics builds the registry and registers every collector.
func NewMetrics() (*Metrics, error) {
	m := &Metrics{
		registry: prometheus.NewRegistry(), attendance: newAttendanceMetrics(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "workforce_scheduling_http_requests_total", Help: "HTTP requests by method, route pattern and status.",
		}, []string{"method", "route", "status"}),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "workforce_scheduling_http_request_duration_seconds", Help: "HTTP request duration by method and route pattern.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		purged: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_idempotency_purged_rows_total", Help: "Expired Idempotency-Key answers deleted by the purge.",
		}),
		outboxPublished: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_outbox_published_total", Help: "Outbox rows the relay published to Kafka.",
		}),
		outboxFailed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_outbox_failed_total", Help: "Sends of an outbox row to Kafka that failed.",
		}),
		outboxPurged: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_outbox_purged_rows_total", Help: "Published outbox rows deleted by the retention purge.",
		}),
		relayPasses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_outbox_relay_passes_total", Help: "Passes the outbox relay finished, empty or failed ones included: it moves while the loop is alive.",
		}),
		outboxPurgePasses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_outbox_purge_passes_total", Help: "Passes the outbox retention purge finished, empty or failed ones included.",
		}),
		labourPlanMessages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "workforce_scheduling_labour_plan_messages_total", Help: "Messages of the labour plan consumer by outcome (applied, unmatched, duplicate, stale, unknown, poison, retried).",
		}, []string{"outcome"}),
		consumerStopped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_labour_plan_consumer_stopped_total", Help: "Times the labour plan consumer ended on its own (a commit or a dead-letter write failed); the process exits right after, so the pod restarts.",
		}),
		labourPlanLastApplied: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "workforce_scheduling_labour_plan_last_applied_timestamp_seconds", Help: "When the local copy of the labour plans last changed (0 before the first).",
		}),
	}
	all := append([]prometheus.Collector{
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), m.requests, m.durations, m.purged,
		m.outboxPublished, m.outboxFailed, m.outboxPurged, m.relayPasses, m.outboxPurgePasses, m.labourPlanMessages, m.labourPlanLastApplied, m.consumerStopped,
	}, m.attendance.collectors()...)
	for _, c := range all {
		if err := m.registry.Register(c); err != nil {
			return nil, err
		}
	}
	for _, outcome := range labourPlanOutcomes {
		m.labourPlanMessages.WithLabelValues(outcome)
	}
	for _, outcome := range attendanceOutcomes {
		m.attendance.messages.WithLabelValues(outcome)
	}
	return m, nil
}

// Handler is the GET /metrics scrape handler.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ObserveHTTP records one finished request; route is the router pattern, never the raw path.
func (m *Metrics) ObserveHTTP(method, route string, status int, took time.Duration) {
	m.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	m.durations.WithLabelValues(method, route).Observe(took.Seconds())
}

// IdempotencyPurged adds the rows one purge batch deleted to the purged-rows counter.
func (m *Metrics) IdempotencyPurged(n int) { m.purged.Add(float64(n)) }

// OutboxPublished adds the rows the relay published in one pass.
func (m *Metrics) OutboxPublished(n int) { m.outboxPublished.Add(float64(n)) }

// OutboxFailed counts one failed send.
func (m *Metrics) OutboxFailed() { m.outboxFailed.Inc() }

// OutboxPurged adds the rows one retention-purge batch deleted.
func (m *Metrics) OutboxPurged(n int) { m.outboxPurged.Add(float64(n)) }

// OutboxRelayPass counts one finished relay pass.
func (m *Metrics) OutboxRelayPass() { m.relayPasses.Inc() }

// OutboxPurgePass counts one finished retention-purge pass.
func (m *Metrics) OutboxPurgePass() { m.outboxPurgePasses.Inc() }

// labourPlanOutcomes are the outcomes the consumer reports, the whole label set of its counter; each is exposed from
// the start, and anything else is counted as "other".
var labourPlanOutcomes = []string{"applied", "unmatched", "duplicate", "stale", "unknown", "poison", "retried", "other"}

// MessageHandled counts one message of the labour plan consumer by outcome (one failed attempt is "retried").
func (m *Metrics) MessageHandled(_ context.Context, outcome string) {
	if !slices.Contains(labourPlanOutcomes, outcome) {
		outcome = "other"
	}
	m.labourPlanMessages.WithLabelValues(outcome).Inc()
}

// Applied stamps the instant the local copy of the labour plans last changed.
func (m *Metrics) Applied(_ context.Context, at time.Time) {
	m.labourPlanLastApplied.Set(float64(at.UnixNano()) / 1e9)
}

// ConsumerStopped counts one end of the labour plan consumer that nobody asked for.
func (m *Metrics) ConsumerStopped() { m.consumerStopped.Inc() }
