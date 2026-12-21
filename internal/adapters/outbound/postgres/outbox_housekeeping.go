package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// OutboxStore is the pgx-backed ports.OutboxRetention and the reader of the backlog figures: the
// housekeeping side of outbox_events.
type OutboxStore struct{ pool *pgxpool.Pool }

// NewOutboxStore returns an OutboxStore over pool.
func NewOutboxStore(pool *pgxpool.Pool) *OutboxStore { return &OutboxStore{pool: pool} }

// PurgePublished deletes at most limit PUBLISHED rows whose published_at is strictly before
// cutoff, oldest first, and returns how many. An unpublished row is never deleted, whatever its age.
// The inner select skips rows another transaction holds, so a purge never waits on the relay.
func (s *OutboxStore) PurgePublished(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if limit < 1 {
		return 0, repository.ErrInvalidPurgeLimit
	}
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM outbox_events WHERE id IN (
			SELECT id FROM outbox_events WHERE published_at IS NOT NULL AND published_at < $1
			ORDER BY published_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
	`, cutoff.UTC(), limit)
	if err != nil {
		return 0, fmt.Errorf("purge outbox: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// Backlog is the unpublished part of the outbox.
type Backlog struct {
	// Pending is the number of unpublished rows, rows past the attempt cap included.
	Pending int64
	// OldestAge is the age of the oldest unpublished row, zero when there is none.
	OldestAge time.Duration
}

// Backlog reads the pending count and the age of the oldest unpublished row.
func (s *OutboxStore) Backlog(ctx context.Context) (Backlog, error) {
	var b Backlog
	var seconds float64
	err := s.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(EXTRACT(EPOCH FROM (now() - min(created_at))), 0)::float8
		FROM outbox_events WHERE published_at IS NULL
	`).Scan(&b.Pending, &seconds)
	if err != nil {
		return Backlog{}, fmt.Errorf("read outbox backlog: %w", err)
	}
	b.OldestAge = time.Duration(seconds * float64(time.Second))
	return b, nil
}
