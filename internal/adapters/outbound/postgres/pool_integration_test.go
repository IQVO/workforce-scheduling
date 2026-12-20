//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

// Every connection of the pool carries the statement timeout, and the pool is the size the adapter
// declares.
func TestEveryPooledConnectionCarriesTheStatementTimeout(t *testing.T) {
	ctx := context.Background()
	pool := newLeakSafePool(t)
	held := make([]*pgxpool.Conn, 0, documentedMaxConns)
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for i := range documentedMaxConns { // all at once, so each is a distinct connection
		c, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
		var got string
		if err := c.QueryRow(ctx, `SHOW statement_timeout`).Scan(&got); err != nil || got != postgres.StatementTimeout {
			t.Fatalf("connection %d: statement_timeout = %q, %v; want %q", i, got, err, postgres.StatementTimeout)
		}
	}
}
