//go:build integration

// The repo's half of the replay-class test (templates/idempotency): it wires the production
// middleware over a real Postgres. The verbatim half is idempotency_replay_classes_integration_test.go.
package http_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// newReplayOps returns the six operations over ONE clean database per call.
func newReplayOps(t *testing.T) replayOps {
	t.Helper()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(context.Background(), `CREATE TABLE replay_probe (tag TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	count := func(t *testing.T, query string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	uow, store := postgres.NewUnitOfWork(pool), postgres.NewIdempotencyStore(pool)
	catalogue := inboundhttp.Catalogue()
	return replayOps{
		Catalogue: func() []problemEntry {
			out := make([]problemEntry, 0, len(catalogue))
			for _, e := range catalogue {
				out = append(out, problemEntry{Slug: e.Slug, Status: e.Status, Class: e.Class})
			}
			return out
		},
		Middleware: func(_ *testing.T, next http.Handler) http.Handler {
			return inboundhttp.KeyMiddleware(store, uow, time.Now)(next)
		},
		Refuse: func(w http.ResponseWriter, r *http.Request, e problemEntry) {
			for _, c := range catalogue {
				if c.Slug == e.Slug {
					inboundhttp.Refuse(w, r, c.Err)
					return
				}
			}
			http.Error(w, "no catalogue entry "+e.Slug, http.StatusInternalServerError)
		},
		Write: func(ctx context.Context, tag string) error {
			tx, ok := pgtx.From(ctx)
			if !ok {
				return http.ErrNotSupported
			}
			_, err := tx.Exec(ctx, `INSERT INTO replay_probe (tag) VALUES ($1)`, tag)
			return err
		},
		Committed: func(t *testing.T, tag string) int {
			return count(t, `SELECT count(*) FROM replay_probe WHERE tag = $1`, tag)
		},
		KeyRows: func(t *testing.T, key string) int {
			return count(t, `SELECT count(*) FROM idempotency_keys WHERE key = $1`, key)
		},
	}
}
