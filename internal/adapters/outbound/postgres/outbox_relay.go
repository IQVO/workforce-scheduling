package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
)

// Defaults of the relay.
const (
	defaultRelayInterval = 500 * time.Millisecond
	defaultRelayBatch    = 100
	// MaxRelayBackoff caps the wait between passes while sends keep failing.
	MaxRelayBackoff = 30 * time.Second
)

// Sink is where the relay forwards the rows it claimed: in production the Kafka sink, in tests a
// recorder.
type Sink interface {
	Send(ctx context.Context, m events.Message) error
}

// RelayObserver is told what the relay did (the published and failed counters, and every finished pass).
type RelayObserver interface {
	OutboxPublished(n int)
	OutboxFailed()
	OutboxRelayPass()
}

// OutboxRelay publishes the unpublished rows of outbox_events to a Sink, oldest first, and marks
// each row published only after its send returned nil.
//
// Delivery is at-least-once: a crash between a successful send and the mark republishes the row
// with the same CloudEvents id, and consumers dedupe on it. Order per key is kept: a row is claimed
// only while no earlier unpublished row of its key exists (so two relays, or one relay and a
// restarting one, never publish a shift's second event before its first), the claim takes the
// oldest such rows with FOR UPDATE SKIP LOCKED (two relays claim disjoint rows), and a pass stops
// at the first failed send. The claim transaction spans the sends, as in the fleet's other relays.
//
// A row that failed maxAttempts times is no longer claimed (the cap, see WithMaxAttempts): it
// stays with its attempts and last_error, and the later rows of its key overtake it.
type OutboxRelay struct {
	pool        *pgxpool.Pool
	sink        Sink
	logger      *slog.Logger
	observer    RelayObserver
	interval    time.Duration
	batchSize   int
	maxAttempts int
}

// RelayOption customises an OutboxRelay.
type RelayOption func(*OutboxRelay)

// WithInterval sets the wait between passes that found nothing; values at or below zero keep the
// default of 500ms.
func WithInterval(d time.Duration) RelayOption {
	return func(r *OutboxRelay) {
		if d > 0 {
			r.interval = d
		}
	}
}

// WithBatchSize caps the rows one pass claims; values below one keep the default of 100.
func WithBatchSize(n int) RelayOption {
	return func(r *OutboxRelay) {
		if n > 0 {
			r.batchSize = n
		}
	}
}

// WithMaxAttempts caps the failed sends of one row: from that many attempts on the relay stops
// claiming it, logs it once at ERROR with its id, topic and type, and an operator re-arms it
// with `UPDATE outbox_events SET attempts = 0 WHERE id = ...`. Zero or less means unlimited. Every
// composition root passes it (TestOutboxRelaysPassAttemptCap).
func WithMaxAttempts(n int) RelayOption { return func(r *OutboxRelay) { r.maxAttempts = n } }

// WithObserver reports each pass to o.
func WithObserver(o RelayObserver) RelayOption { return func(r *OutboxRelay) { r.observer = o } }

// BatchSize is the number of rows one pass claims at most.
func (r *OutboxRelay) BatchSize() int { return r.batchSize }

// Interval is the wait between passes that found nothing.
func (r *OutboxRelay) Interval() time.Duration { return r.interval }

// MaxAttempts is the cap of failed sends after which a row is no longer claimed; zero or less is unlimited.
func (r *OutboxRelay) MaxAttempts() int { return r.maxAttempts }

// Observer is the observer the relay reports to, nil when there is none.
func (r *OutboxRelay) Observer() RelayObserver { return r.observer }

// NewOutboxRelay returns a relay draining pool into sink.
func NewOutboxRelay(pool *pgxpool.Pool, sink Sink, logger *slog.Logger, opts ...RelayOption) *OutboxRelay {
	if logger == nil {
		logger = slog.Default()
	}
	r := &OutboxRelay{pool: pool, sink: sink, logger: logger, interval: defaultRelayInterval, batchSize: defaultRelayBatch}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Backoff is the wait after the n-th consecutive failed pass: the interval doubled for every
// failure after the first, never above MaxRelayBackoff.
func Backoff(interval time.Duration, failures int) time.Duration {
	d := interval
	for i := 1; i < failures && d < MaxRelayBackoff; i++ {
		d *= 2
	}
	return min(d, MaxRelayBackoff)
}

// Run relays until ctx is cancelled. A full batch is followed at once by another pass; an empty one
// waits the interval; a failed one waits with exponential backoff. Cancelling ctx stops the claiming
// of new rows: the send in flight finishes and its row is marked before Run returns, so the pool
// can be closed right after.
func (r *OutboxRelay) Run(ctx context.Context) error {
	failures := 0
	for ctx.Err() == nil {
		n, err := r.RelayOnce(ctx)
		if r.observer != nil {
			r.observer.OutboxRelayPass()
		}
		wait := r.interval
		switch {
		case err != nil:
			failures++
			wait = Backoff(r.interval, failures)
			r.logger.ErrorContext(ctx, "outbox relay pass failed", "error", errdesc.Describe(err), "published", n, "retry_in", wait.String())
		case n >= r.batchSize:
			failures, wait = 0, 0
		default:
			failures = 0
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}
	return ctx.Err()
}

// pendingRow is one claimed row.
type pendingRow struct {
	id  int64
	msg events.Message
}

// claimSQL selects the oldest unpublished rows that have no earlier unpublished row of the same
// key and have not reached the attempt cap, and locks them, skipping rows another relay holds.
const claimSQL = `
	SELECT o.id, o.event_id, o.topic, o.event_type, o.key, o.value, o.headers
	FROM outbox_events o
	WHERE o.published_at IS NULL
	  AND ($2::int <= 0 OR o.attempts < $2::int)
	  AND NOT EXISTS (
		SELECT 1 FROM outbox_events p
		WHERE p.key = o.key AND p.id < o.id AND p.published_at IS NULL AND ($2::int <= 0 OR p.attempts < $2::int))
	ORDER BY o.id
	LIMIT $1
	FOR UPDATE OF o SKIP LOCKED`

// RelayOnce runs one pass and returns how many rows it published. The database and the sink are
// driven by a context that ignores the cancellation of ctx, which only ends the pass at the next row
// boundary: a row whose send began is marked.
func (r *OutboxRelay) RelayOnce(ctx context.Context) (int, error) {
	work := context.WithoutCancel(ctx)
	tx, err := r.pool.Begin(work)
	if err != nil {
		return 0, fmt.Errorf("outbox relay: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(work) }()
	batch, err := r.claim(work, tx)
	if err != nil {
		return 0, err
	}
	published, err := r.flush(ctx, work, tx, batch)
	if r.observer != nil && published > 0 {
		r.observer.OutboxPublished(published)
	}
	return published, err
}

func (r *OutboxRelay) claim(ctx context.Context, tx pgx.Tx) ([]pendingRow, error) {
	rows, err := tx.Query(ctx, claimSQL, r.batchSize, r.maxAttempts)
	if err != nil {
		return nil, fmt.Errorf("outbox relay: claim: %w", err)
	}
	defer rows.Close()
	var batch []pendingRow
	for rows.Next() {
		var p pendingRow
		var headers []byte
		if err := rows.Scan(&p.id, &p.msg.EventID, &p.msg.Topic, &p.msg.EventType, &p.msg.Key, &p.msg.Value, &headers); err != nil {
			return nil, fmt.Errorf("outbox relay: scan: %w", err)
		}
		if p.msg.Headers, err = unmarshalHeaders(headers); err != nil {
			return nil, fmt.Errorf("outbox relay: headers of row %d: %w", p.id, err)
		}
		batch = append(batch, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("outbox relay: read: %w", err)
	}
	return batch, nil
}

// flush sends the rows in id order, marking each one published after its send. A stop between two
// rows commits what was sent and leaves the rest unpublished. The first failed send is recorded on
// its row, the pass is committed and the error returned: a broker that is away would otherwise cost
// the send deadline once per row. A send the broker refuses for good (events.ErrUndeliverable) is
// different: with a cap, the row is parked at once and the pass goes on with the other keys, which
// are not affected (the batch holds at most one row of a key).
func (r *OutboxRelay) flush(stop, work context.Context, tx pgx.Tx, batch []pendingRow) (int, error) {
	published := 0
	for i, p := range batch {
		if i > 0 && stop.Err() != nil {
			break
		}
		if err := r.sink.Send(work, p.msg); err != nil {
			if r.maxAttempts > 0 && errors.Is(err, events.ErrUndeliverable) {
				if perr := r.park(work, tx, p, err); perr != nil {
					return published, perr
				}
				continue
			}
			return published, r.fail(work, tx, p, err)
		}
		if _, err := tx.Exec(work, `UPDATE outbox_events SET published_at = now(), attempts = attempts + 1, last_error = NULL WHERE id = $1`, p.id); err != nil {
			return published, fmt.Errorf("outbox relay: mark row %d published: %w", p.id, err)
		}
		published++
	}
	if err := tx.Commit(work); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return published, fmt.Errorf("outbox relay: commit: %w", err)
	}
	return published, nil
}

// park records a send the broker refuses for good: the row is put at the cap with the error on it, so
// it is no longer claimed and the later rows of its key go ahead, and it is logged at ERROR. The
// transaction stays open: the pass goes on with the rows after it.
func (r *OutboxRelay) park(ctx context.Context, tx pgx.Tx, p pendingRow, sendErr error) error {
	var attempts int
	if err := tx.QueryRow(ctx, `UPDATE outbox_events SET attempts = GREATEST(attempts + 1, $3), last_error = $2 WHERE id = $1 RETURNING attempts`,
		p.id, sendErr.Error(), r.maxAttempts).Scan(&attempts); err != nil {
		return errors.Join(fmt.Errorf("outbox relay: send %s (row %d): %w", p.msg.EventType, p.id, sendErr), fmt.Errorf("outbox relay: park: %w", err))
	}
	r.logger.ErrorContext(ctx, "outbox relay: row is undeliverable, parked at the attempt cap and no longer claimed",
		"outbox_id", p.id, "topic", p.msg.Topic, "event_type", p.msg.EventType,
		"attempts", attempts, "max_attempts", r.maxAttempts, "error", errdesc.Describe(sendErr),
		"rearm", "UPDATE outbox_events SET attempts = 0 WHERE id = <outbox_id>")
	if r.observer != nil {
		r.observer.OutboxFailed()
	}
	return nil
}

// fail records err on the row, commits the pass (rows already sent stay published) and returns the
// send error. A row that just reached the cap is reported once at ERROR.
func (r *OutboxRelay) fail(ctx context.Context, tx pgx.Tx, p pendingRow, sendErr error) error {
	err := fmt.Errorf("outbox relay: send %s (row %d): %w", p.msg.EventType, p.id, sendErr)
	attempts := 0
	if uerr := tx.QueryRow(ctx, `UPDATE outbox_events SET attempts = attempts + 1, last_error = $2 WHERE id = $1 RETURNING attempts`,
		p.id, sendErr.Error()).Scan(&attempts); uerr != nil {
		err = errors.Join(err, fmt.Errorf("outbox relay: record failure: %w", uerr))
	}
	if cerr := tx.Commit(ctx); cerr != nil {
		err = errors.Join(err, fmt.Errorf("outbox relay: commit: %w", cerr))
	} else if r.maxAttempts > 0 && attempts >= r.maxAttempts {
		r.logger.ErrorContext(ctx, "outbox relay: row reached the attempt cap and is no longer claimed",
			"outbox_id", p.id, "topic", p.msg.Topic, "event_type", p.msg.EventType,
			"attempts", attempts, "max_attempts", r.maxAttempts, "error", errdesc.Describe(sendErr),
			"rearm", "UPDATE outbox_events SET attempts = 0 WHERE id = <outbox_id>")
	}
	if r.observer != nil {
		r.observer.OutboxFailed()
	}
	return err
}
