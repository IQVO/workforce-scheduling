//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// setPublished marks the row of tag published at the instant.
func setPublished(t *testing.T, pool *pgxpool.Pool, tag string, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET published_at = $2 WHERE event_id = $1`, tag, at); err != nil {
		t.Fatal(err)
	}
}

func exists(t *testing.T, pool *pgxpool.Pool, tag string) bool {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_events WHERE event_id = $1`, tag).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

var purgeCutoff = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// The purge deletes published rows published strictly before the cutoff, and nothing else: not a
// row published at the cutoff, after it, nor an unpublished row however old.
func TestPurgePublishedDeletesOnlyPublishedRowsOlderThanTheCutoff(t *testing.T) {
	pool := newLeakSafePool(t)
	for _, tag := range []string{"old", "at", "new", "never"} {
		insertRow(t, pool, "k-"+tag, tag)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET created_at = $1`, purgeCutoff.Add(-90*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	setPublished(t, pool, "old", purgeCutoff.Add(-time.Second))
	setPublished(t, pool, "at", purgeCutoff)
	setPublished(t, pool, "new", purgeCutoff.Add(time.Second))
	n, err := postgres.NewOutboxStore(pool).PurgePublished(context.Background(), purgeCutoff, 10)
	if err != nil || n != 1 {
		t.Fatalf("PurgePublished = %d, %v, want 1", n, err)
	}
	if exists(t, pool, "old") || !exists(t, pool, "at") || !exists(t, pool, "new") || !exists(t, pool, "never") {
		t.Fatal("the purge deleted a row it must keep, or kept the old published one")
	}
}

// One call deletes at most limit rows, the oldest publications first.
func TestPurgePublishedIsBoundedAndOldestFirst(t *testing.T) {
	pool := newLeakSafePool(t)
	for i, tag := range []string{"p1", "p2", "p3", "p4"} {
		insertRow(t, pool, "k-"+tag, tag)
		setPublished(t, pool, tag, purgeCutoff.Add(-time.Duration(10-i)*time.Hour)) // p1 is the oldest
	}
	store := postgres.NewOutboxStore(pool)
	if n, err := store.PurgePublished(context.Background(), purgeCutoff, 3); err != nil || n != 3 {
		t.Fatalf("first call = %d, %v, want 3", n, err)
	}
	if exists(t, pool, "p1") || exists(t, pool, "p2") || exists(t, pool, "p3") || !exists(t, pool, "p4") {
		t.Fatal("the three oldest publications go first and the newest stays")
	}
	if n, err := store.PurgePublished(context.Background(), purgeCutoff, 3); err != nil || n != 1 {
		t.Fatalf("second call = %d, %v, want the last one", n, err)
	}
}

func TestPurgePublishedRefusesALimitBelowOne(t *testing.T) {
	store := postgres.NewOutboxStore(newLeakSafePool(t))
	for _, limit := range []int{0, -1} {
		if _, err := store.PurgePublished(context.Background(), purgeCutoff, limit); !errors.Is(err, repository.ErrInvalidPurgeLimit) {
			t.Fatalf("limit %d: error = %v", limit, err)
		}
	}
}

func TestBacklogCountsTheUnpublishedRowsAndTheAgeOfTheOldest(t *testing.T) {
	pool := newLeakSafePool(t)
	store := postgres.NewOutboxStore(pool)
	if b, err := store.Backlog(context.Background(), 0); err != nil || b.Pending != 0 || b.OldestAge != 0 {
		t.Fatalf("an empty outbox: %+v, %v", b, err)
	}
	insertRow(t, pool, "a", "a")
	insertRow(t, pool, "b", "b")
	insertRow(t, pool, "c", "c")
	setPublished(t, pool, "c", purgeCutoff)
	if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET created_at = now() - interval '2 hours' WHERE event_id = 'a'`); err != nil {
		t.Fatal(err)
	}
	b, err := store.Backlog(context.Background(), 0)
	if err != nil || b.Pending != 2 || b.OldestAge < 2*time.Hour || b.OldestAge > 2*time.Hour+time.Minute {
		t.Fatalf("Backlog = %+v, %v, want two pending rows, the oldest two hours old", b, err)
	}
}

// Parked rows are the unpublished rows at or past the cap: published rows never count, a row below the cap
// does not, and with the cap off (zero) none is parked.
func TestBacklogCountsTheParkedRows(t *testing.T) {
	pool := newLeakSafePool(t)
	for _, c := range []struct {
		tag      string
		attempts int
	}{{"fresh", 0}, {"retrying", 4}, {"at-cap", 5}, {"past-cap", 99}} {
		insertRow(t, pool, c.tag, c.tag)
		if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET attempts = $2 WHERE event_id = $1`, c.tag, c.attempts); err != nil {
			t.Fatal(err)
		}
	}
	insertRow(t, pool, "done", "done")
	if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET attempts = 5, published_at = now() WHERE event_id = 'done'`); err != nil {
		t.Fatal(err)
	}
	store := postgres.NewOutboxStore(pool)
	for cap, want := range map[int]int64{5: 2, 6: 1, 100: 0, 0: 0, -1: 0} {
		b, err := store.Backlog(context.Background(), cap)
		if err != nil || b.Pending != 4 || b.Parked != want {
			t.Fatalf("Backlog(cap %d) = %+v, %v, want 4 pending and %d parked", cap, b, err, want)
		}
	}
}
