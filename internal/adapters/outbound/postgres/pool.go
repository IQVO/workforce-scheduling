// Package postgres provides the pgx-backed implementations of the outbound ports (the shift
// pattern and scheduled shift repositories and the unit of work) plus a golang-migrate runner
// over the SQL migrations embedded in the top-level migrations package, so the binary needs
// no migrations directory on disk.
package postgres

import (
	"context"
	"fmt"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxConns is this adapter's per-process connection ceiling.
const MaxConns = 10

// StatementTimeout bounds how long one statement may run, and so how long it may wait for a row
// lock. It is 10s where the fleet's other services use 5s: a ScheduleRange of up to 92 dates is
// about two hundred statements in one transaction that holds the pattern lock, and every writer
// of that pattern queues behind it, the wait counting against the statement that waits. Revisit
// with measured latency once the HTTP surface exists (it may prefer lock_timeout and a mapped
// retryable error).
const StatementTimeout = "10s"

// NewPool opens a connection pool against databaseURL with MaxConns and StatementTimeout
// applied to every connection. It sets no time zone: nothing this adapter reads or writes
// depends on the session's.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	config.MaxConns = MaxConns
	config.ConnConfig.Tracer = newTracer()
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET statement_timeout = '"+StatementTimeout+"'")
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	if err := otelpgx.RecordStats(pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pool stats: %w", err)
	}
	return pool, nil
}
