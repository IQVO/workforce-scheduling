package telemetry

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// backlogTimeout bounds the read of the backlog a scrape triggers.
const backlogTimeout = 2 * time.Second

// Backlog is the unpublished part of the outbox.
type Backlog struct {
	// Pending is how many rows wait, parked ones included.
	Pending int64
	// Parked is how many of them reached the attempt cap and are no longer claimed.
	Parked int64
	// OldestAge is the age of the oldest unpublished row, zero when there is none.
	OldestAge time.Duration
}

// BacklogFunc reads the unpublished part of the outbox.
type BacklogFunc func(ctx context.Context) (Backlog, error)

// backlogCollector exposes the backlog as two gauges read at scrape time. When the read fails it
// exposes nothing, so the series going missing is the signal and /metrics keeps answering.
type backlogCollector struct {
	read    BacklogFunc
	pending *prometheus.Desc
	parked  *prometheus.Desc
	oldest  *prometheus.Desc
}

func newBacklogCollector(read BacklogFunc) *backlogCollector {
	return &backlogCollector{
		read: read,
		pending: prometheus.NewDesc("workforce_scheduling_outbox_pending",
			"Outbox rows not yet published, rows past the attempt cap included.", nil, nil),
		parked: prometheus.NewDesc("workforce_scheduling_outbox_parked",
			"Unpublished outbox rows at the attempt cap: no longer claimed, re-armed only by an operator.", nil, nil),
		oldest: prometheus.NewDesc("workforce_scheduling_outbox_oldest_unpublished_age_seconds",
			"Age in seconds of the oldest unpublished outbox row; 0 when the outbox is drained.", nil, nil),
	}
}

func (c *backlogCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.pending
	ch <- c.parked
	ch <- c.oldest
}

func (c *backlogCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), backlogTimeout)
	defer cancel()
	b, err := c.read(ctx)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.pending, prometheus.GaugeValue, float64(b.Pending))
	ch <- prometheus.MustNewConstMetric(c.parked, prometheus.GaugeValue, float64(b.Parked))
	ch <- prometheus.MustNewConstMetric(c.oldest, prometheus.GaugeValue, b.OldestAge.Seconds())
}

// WatchOutbox registers the pending, parked and oldest-unpublished-age gauges, read through read at
// every scrape.
func (m *Metrics) WatchOutbox(read BacklogFunc) error {
	return m.registry.Register(newBacklogCollector(read))
}
