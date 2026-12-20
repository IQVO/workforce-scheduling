// Package postgres provides the pgx-backed implementations of the outbound ports (the shift
// pattern and scheduled shift repositories and the unit of work) plus a golang-migrate runner
// over the SQL migrations embedded in the top-level migrations package, so the binary needs
// no migrations directory on disk.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxConns is this adapter's per-process connection ceiling.
const MaxConns = 10

// StatementTimeout bounds how long one statement may hold a connection: every statement here
// is a single-row read or write, a row lock or one bounded page.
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
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET statement_timeout = '"+StatementTimeout+"'")
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	return pool, nil
}
