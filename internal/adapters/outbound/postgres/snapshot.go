package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
)

// SnapshotReader is the pgx-backed ports.ReadSnapshot: ONE read-only REPEATABLE READ transaction, so every read inside it
// sees the state one moment committed and none of them can write, wait for a lock or fail to serialise. It carries the
// transaction in the ctx like the UnitOfWork does, so the repositories join it.
type SnapshotReader struct {
	pool *pgxpool.Pool
}

// NewSnapshotReader constructs a SnapshotReader over pool.
func NewSnapshotReader(pool *pgxpool.Pool) *SnapshotReader { return &SnapshotReader{pool: pool} }

// ReadSnapshot implements ports.ReadSnapshot. When ctx already carries a transaction fn joins it.
func (r *SnapshotReader) ReadSnapshot(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := pgtx.From(ctx); ok {
		return fn(ctx)
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin read snapshot: %w", err)
	}
	defer rollbackUnit(ctx, tx)
	if err := fn(pgtx.With(ctx, tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("end read snapshot: %w", err)
	}
	return nil
}
