package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// IdempotencyStore is the pgx-backed ports.IdempotencyStore over the idempotency_keys table
// (migration 0002). Every statement runs on the transaction carried by ctx when one is open (the
// request's unit of work) and on the pool otherwise.
type IdempotencyStore struct {
	pool *pgxpool.Pool
}

// NewIdempotencyStore constructs an IdempotencyStore over pool.
func NewIdempotencyStore(pool *pgxpool.Pool) *IdempotencyStore {
	return &IdempotencyStore{pool: pool}
}

// Lookup implements ports.IdempotencyStore. A row older than the window reads as absent.
func (s *IdempotencyStore) Lookup(ctx context.Context, key string, now time.Time) (repository.IdempotencyRecord, bool, error) {
	rec := repository.IdempotencyRecord{Key: key}
	err := queryFor(ctx, s.pool).QueryRow(ctx, `
		SELECT fingerprint, status, content_type, body, created_at
		FROM idempotency_keys WHERE key = $1 AND created_at > $2
	`, key, now.UTC().Add(-repository.IdempotencyWindow)).Scan(&rec.Fingerprint, &rec.Status, &rec.ContentType, &rec.Body, &rec.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.IdempotencyRecord{}, false, nil
	}
	if err != nil {
		return repository.IdempotencyRecord{}, false, fmt.Errorf("lookup idempotency key: %w", err)
	}
	rec.CreatedAt = rec.CreatedAt.UTC()
	return rec, true, nil
}

// Save implements ports.IdempotencyStore. The first writer of a key wins: under Postgres a
// concurrent Save of the same key blocks on the primary key until the other transaction ends, so
// the re-read after it sees the committed winner. A row outside the window is overwritten.
func (s *IdempotencyStore) Save(ctx context.Context, rec repository.IdempotencyRecord) error {
	at := rec.CreatedAt.UTC()
	_, err := queryFor(ctx, s.pool).Exec(ctx, `
		INSERT INTO idempotency_keys (key, fingerprint, status, content_type, body, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (key) DO UPDATE SET fingerprint = EXCLUDED.fingerprint, status = EXCLUDED.status,
			content_type = EXCLUDED.content_type, body = EXCLUDED.body, created_at = EXCLUDED.created_at
		WHERE idempotency_keys.created_at <= $7
	`, rec.Key, rec.Fingerprint, rec.Status, rec.ContentType, nonNilBytes(rec.Body), at, at.Add(-repository.IdempotencyWindow))
	if err != nil {
		return fmt.Errorf("save idempotency key: %w", err)
	}
	return nil
}

// Purge implements ports.IdempotencyStore: one bounded batch, oldest first. The inner select skips
// rows another transaction holds (a writer replacing an expired answer of the same key), so a
// purge never waits on a request.
func (s *IdempotencyStore) Purge(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if limit < 1 {
		return 0, repository.ErrInvalidPurgeLimit
	}
	tag, err := queryFor(ctx, s.pool).Exec(ctx, `
		DELETE FROM idempotency_keys WHERE key IN (
			SELECT key FROM idempotency_keys WHERE created_at < $1
			ORDER BY created_at, key LIMIT $2 FOR UPDATE SKIP LOCKED)
	`, cutoff.UTC(), limit)
	if err != nil {
		return 0, fmt.Errorf("purge idempotency keys: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// nonNilBytes keeps a nil body from becoming SQL NULL (the column is NOT NULL).
func nonNilBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}
