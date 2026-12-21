package telemetry

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// backlogTimeout bounds the read of the backlog a scrape triggers.
const backlogTimeout = 2 * time.Second

// BacklogFunc reads the unpublished part of the outbox: how many rows wait and how old the oldest is.
type BacklogFunc func(ctx context.Context) (pending int64, oldest time.Duration, err error)

// backlogCollector exposes the backlog as two gauges read at scrape time. When the read fails it
// exposes nothing, so the series going missing is the signal and /metrics keeps answering.
type backlogCollector struct {
	read    BacklogFunc
	pending *prometheus.Desc
	oldest  *prometheus.Desc
}

func newBacklogCollector(read BacklogFunc) *backlogCollector {
	return &backlogCollector{
		read: read,
		pending: prometheus.NewDesc("workforce_scheduling_outbox_pending",
			"Outbox rows not yet published, rows past the attempt cap included.", nil, nil),
		oldest: prometheus.NewDesc("workforce_scheduling_outbox_oldest_unpublished_age_seconds",
			"Age in seconds of the oldest unpublished outbox row; 0 when the outbox is drained.", nil, nil),
	}
}

func (c *backlogCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.pending
	ch <- c.oldest
}

func (c *backlogCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), backlogTimeout)
	defer cancel()
	pending, oldest, err := c.read(ctx)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.pending, prometheus.GaugeValue, float64(pending))
	ch <- prometheus.MustNewConstMetric(c.oldest, prometheus.GaugeValue, oldest.Seconds())
}

// WatchOutbox registers the pending and the oldest-unpublished-age gauges, read through read at
// every scrape.
func (m *Metrics) WatchOutbox(read BacklogFunc) error {
	return m.registry.Register(newBacklogCollector(read))
}
