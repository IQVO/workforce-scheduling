//go:build integration

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const insertKey = `INSERT INTO idempotency_keys (key, fingerprint, status, content_type, body, created_at) VALUES ($1, 'fp', 201, '', ''::bytea, now() - $2::interval)`

// The purge loop runs in the booted process: it deletes the answers past the window and its grace,
// keeps the rest, counts what it deleted on /metrics, and stops with the process.
func TestThePurgeLoopRunsInTheBootedProcessAndStopsWithIt(t *testing.T) {
	dsn := pgtest.URL(t)
	pool := pgtest.Open(t, dsn)
	ctx := context.Background()
	b := boot(t, dsn, map[string]string{"IDEMPOTENCY_PURGE_INTERVAL": "50ms"})
	for key, age := range map[string]string{"old": "26 hours", "within-grace": "24 hours 1 minute", "recent": "23 hours", "new": "0 seconds"} {
		if _, err := pool.Exec(ctx, insertKey, key, age); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 15*time.Second, "the 26 hour row to be purged", func() bool { return rowsOf(t, pool, "old") == 0 })
	for _, key := range []string{"within-grace", "recent", "new"} {
		if rowsOf(t, pool, key) != 1 {
			t.Errorf("the purge removed %q, which is inside the window or its grace", key)
		}
	}
	waitFor(t, 5*time.Second, "the purged-rows counter to show the row", func() bool {
		_, _, body := b.call("GET", "/metrics", "", "")
		return strings.Contains(string(body), "workforce_scheduling_idempotency_purged_rows_total 1\n")
	})

	b.cancel()
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatalf("stop error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the api did not stop")
	}
	if _, err := pool.Exec(ctx, insertKey, "late", "48 hours"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if rowsOf(t, pool, "late") != 1 {
		t.Fatal("the purge loop kept running after the process stopped")
	}
}

func rowsOf(t *testing.T, pool *pgxpool.Pool, key string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM idempotency_keys WHERE key = $1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func waitFor(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
