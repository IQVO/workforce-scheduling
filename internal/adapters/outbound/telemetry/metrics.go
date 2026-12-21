package telemetry

import (
	"net/http"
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
}

// NewMetrics builds the registry and registers every collector.
func NewMetrics() (*Metrics, error) {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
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
	}
	for _, c := range []prometheus.Collector{
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), m.requests, m.durations, m.purged,
		m.outboxPublished, m.outboxFailed, m.outboxPurged,
	} {
		if err := m.registry.Register(c); err != nil {
			return nil, err
		}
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
