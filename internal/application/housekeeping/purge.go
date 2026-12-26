// Package housekeeping holds the background maintenance the service runs on its own: the bounded
// purge of expired Idempotency-Key answers and the bounded purge of published outbox rows.
package housekeeping

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
)

const (
	// DefaultBatch is how many rows one delete removes at most.
	DefaultBatch = 500
	// DefaultMaxBatches bounds the batches of one pass, so a large backlog is worked off over
	// several passes instead of holding the connection for one long one.
	DefaultMaxBatches = 100
	// DefaultGrace is how long past the window a row is kept before it is purged. The age check on
	// read already refuses an answer older than the window; the grace keeps a purge from racing a
	// request that is replaying a row at the edge of it.
	DefaultGrace = 5 * time.Minute
)

// PurgeObserver is told how many rows each batch deleted (the purged-rows counter).
type PurgeObserver interface {
	IdempotencyPurged(n int)
}

// IdempotencyPurger deletes the answers older than the idempotency window plus a grace, in bounded
// batches.
type IdempotencyPurger struct {
	Store    ports.IdempotencyStore
	Clock    ports.Clock
	Observer PurgeObserver // nil observes nothing
	Logger   *slog.Logger  // nil logs through slog's default

	Batch      int
	MaxBatches int
	Grace      time.Duration
}

// NewIdempotencyPurger returns a purger with the default batch, bound and grace.
func NewIdempotencyPurger(store ports.IdempotencyStore, clock ports.Clock, observer PurgeObserver) *IdempotencyPurger {
	return &IdempotencyPurger{Store: store, Clock: clock, Observer: observer, Batch: DefaultBatch, MaxBatches: DefaultMaxBatches, Grace: DefaultGrace}
}

// Pass runs one pass: batches of at most Batch rows, at most MaxBatches of them, stopping early on
// the first short batch, an error or a cancelled context. It returns the rows deleted; the
// observer hears of every batch as it completes, so a failure part way still counts what it removed.
func (p *IdempotencyPurger) Pass(ctx context.Context) (int, error) {
	cutoff := p.Clock.Now().Add(-repository.IdempotencyWindow - p.Grace)
	total := 0
	for i := 0; i < p.MaxBatches; i++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := p.Store.Purge(ctx, cutoff, p.Batch)
		if n > 0 && p.Observer != nil {
			p.Observer.IdempotencyPurged(n)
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

// Run passes at once and then every interval until ctx is cancelled. It returns only after a pass
// in flight has finished, so the caller can close the connection pool right after it. A failed
// pass is logged and the loop goes on.
func (p *IdempotencyPurger) Run(ctx context.Context, interval time.Duration) {
	runEvery(ctx, interval, p.logPass)
}

// runEvery calls pass at once and then every interval until ctx is cancelled; it returns after the
// pass in flight.
func runEvery(ctx context.Context, interval time.Duration, pass func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *IdempotencyPurger) logPass(ctx context.Context) {
	logger := p.Logger
	if logger == nil {
		logger = slog.Default()
	}
	n, err := p.Pass(ctx)
	logPurge(ctx, logger, "idempotency purge", n, err)
}

// logPurge logs one pass: a failure at WARN unless the context ended it, a purge that deleted rows at INFO.
func logPurge(ctx context.Context, logger *slog.Logger, what string, n int, err error) {
	switch {
	case err != nil && ctx.Err() == nil:
		logger.WarnContext(ctx, what+" failed", "purged", n, "error", errdesc.Describe(err))
	case n > 0:
		logger.InfoContext(ctx, what, "purged", n)
	}
}

// abandoned reports a pass the context cut short before it did anything: it deleted or judged nothing and failed with the
// context's own error. Such a pass is not a finished one, so the loops do not report it to their observer (the pass
// counter would count a pass the store was never asked for, or one the shutdown aborted). A pass that did something,
// answered, or failed for a reason of its own is finished however the context ended meanwhile.
func abandoned(ctx context.Context, n int, err error) bool {
	ctxErr := ctx.Err()
	return n == 0 && ctxErr != nil && errors.Is(err, ctxErr)
}
