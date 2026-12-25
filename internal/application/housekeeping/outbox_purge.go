package housekeeping

import (
	"context"
	"log/slog"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
)

// DefaultOutboxRetention is how long a published outbox row is kept: long enough to look a message up
// or re-send it by hand after an incident.
const DefaultOutboxRetention = 7 * 24 * time.Hour

// OutboxPurgeObserver is told how many rows each batch deleted (the purged-rows counter) and when a pass of
// the loop finished.
type OutboxPurgeObserver interface {
	OutboxPurged(n int)
	OutboxPurgePass()
}

// OutboxPurger deletes the PUBLISHED outbox rows published before the retention, in bounded
// batches. A row the relay has not published is never touched.
type OutboxPurger struct {
	Store    ports.OutboxRetention
	Clock    ports.Clock
	Observer OutboxPurgeObserver // nil observes nothing
	Logger   *slog.Logger        // nil logs through slog's default

	Retention  time.Duration
	Batch      int
	MaxBatches int
}

// NewOutboxPurger returns a purger with the default batch and bound and the given retention.
func NewOutboxPurger(store ports.OutboxRetention, clock ports.Clock, retention time.Duration, observer OutboxPurgeObserver) *OutboxPurger {
	return &OutboxPurger{Store: store, Clock: clock, Observer: observer, Retention: retention, Batch: DefaultBatch, MaxBatches: DefaultMaxBatches}
}

// Pass runs one pass: batches of at most Batch rows, at most MaxBatches of them, stopping at the
// first short batch, an error or a cancelled context. The observer hears of every batch as it
// completes.
func (p *OutboxPurger) Pass(ctx context.Context) (int, error) {
	cutoff := p.Clock.Now().Add(-p.Retention)
	total := 0
	for i := 0; i < p.MaxBatches; i++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := p.Store.PurgePublished(ctx, cutoff, p.Batch)
		if n > 0 && p.Observer != nil {
			p.Observer.OutboxPurged(n)
		}
		total += n
		if err != nil {
			return total, err
		}
		if n < p.Batch {
			break
		}
	}
	return total, nil
}

// Run passes at once and then every interval until ctx is cancelled, returning after the pass in
// flight. A failed pass is logged and the loop goes on. The observer hears of every pass except one
// the context ended before it deleted anything.
func (p *OutboxPurger) Run(ctx context.Context, interval time.Duration) {
	runEvery(ctx, interval, func(ctx context.Context) {
		logger := p.Logger
		if logger == nil {
			logger = slog.Default()
		}
		n, err := p.Pass(ctx)
		logPurge(ctx, logger, "outbox purge", n, err)
		if p.Observer != nil && !abandoned(ctx, n, err) {
			p.Observer.OutboxPurgePass()
		}
	})
}
