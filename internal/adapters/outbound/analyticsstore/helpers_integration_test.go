//go:build integration

package analyticsstore_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// analyticalDB is a fresh database with the analytical migrations applied twice (a service runs them on every start, so the
// second run must be a no-op), and the pools of the two processes over it: the writer, and the reader pinned to read-only.
type analyticalDB struct {
	dsn    string
	writer *pgxpool.Pool
	reader *pgxpool.Pool
}

func newAnalyticalDB(t *testing.T) analyticalDB {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	for range 2 {
		if err := analyticsstore.Migrate(dsn); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	w, err := analyticsstore.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	r, err := analyticsstore.NewReadOnlyPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return analyticalDB{dsn: dsn, writer: w, reader: r}
}
