package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
)

// RollbackTimeout bounds how long the rollback of a unit may take. The rollback does not depend on
// the request context (a cancelled request must still roll back), so it needs a deadline of its own.
const RollbackTimeout = 5 * time.Second

// UnitOfWork is the pgx-backed ports.UnitOfWork. Do begins one transaction and carries it in
// the ctx handed to fn (see package pgtx). It commits when fn returns nil, and rolls back when
// fn returns an error or panics (the panic then goes on to the caller). When ctx already carries
// a transaction, Do joins it: the outermost Do owns the commit and the rollback.
type UnitOfWork struct {
	pool *pgxpool.Pool
}

// NewUnitOfWork constructs a UnitOfWork over pool.
func NewUnitOfWork(pool *pgxpool.Pool) *UnitOfWork {
	return &UnitOfWork{pool: pool}
}

// Do implements ports.UnitOfWork.
func (u *UnitOfWork) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := pgtx.From(ctx); ok {
		return fn(ctx)
	}
	tx, err := u.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin unit of work: %w", err)
	}
	// Rollback after a successful Commit is a harmless pgx.ErrTxClosed; it is what undoes the
	// work when fn panics. It runs on a context that outlives ctx, so a cancelled request still
	// rolls back, and that has its own deadline, so a connection that no longer answers cannot
	// pin the request.
	defer rollbackUnit(ctx, tx)
	if err := fn(pgtx.With(ctx, tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit unit of work: %w", err)
	}
	return nil
}

// rollbackUnit rolls the transaction back on a context that outlives ctx and has a deadline of its own.
func rollbackUnit(ctx context.Context, tx pgx.Tx) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RollbackTimeout)
	defer cancel()
	_ = tx.Rollback(rollbackCtx)
}
