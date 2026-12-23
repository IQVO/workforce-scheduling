//go:build integration

package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const putPublished = `INSERT INTO outbox_events (event_id, topic, event_type, key, value, created_at, published_at, attempts)
	VALUES ($1, 't', 'x', '\x6b', '\x6b', now() - $2::interval, now() - $2::interval, 1)`

// OUTBOX_RETENTION reaches the purge: with a one hour retention a row published two hours ago is purged and one
// published 30 minutes ago stays (the default of seven days would keep both).
func TestTheOutboxRetentionVariableReachesThePurge(t *testing.T) {
	dsn := pgtest.URL(t)
	pool := pgtest.Open(t, dsn)
	for id, age := range map[string]string{"old": "2 hours", "recent": "30 minutes"} {
		if _, err := pool.Exec(context.Background(), putPublished, id, age); err != nil {
			t.Fatal(err)
		}
	}
	_ = boot(t, dsn, map[string]string{"OUTBOX_RETENTION": "1h", "IDEMPOTENCY_PURGE_INTERVAL": "50ms"})
	eventually(t, "the two hour old published row to be purged", 15*time.Second, func() bool {
		return count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_id = 'old'`) == 0
	})
	if n := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_id = 'recent'`); n != 1 {
		t.Fatalf("the row published 30 minutes ago is inside the one hour retention, rows = %d", n)
	}
}

// IDEMPOTENCY_PURGE_INTERVAL paces the outbox purge too: a row that becomes purgeable after the boot is purged within
// a few intervals, not after the default hour.
func TestTheOutboxPurgeRunsOnThePurgeInterval(t *testing.T) {
	dsn := pgtest.URL(t)
	pool := pgtest.Open(t, dsn)
	b := boot(t, dsn, map[string]string{"OUTBOX_RETENTION": "1h", "IDEMPOTENCY_PURGE_INTERVAL": "50ms"})
	b.waitForPasses(purgePasses, 1) // the first pass at boot found nothing: the row is written after it
	if _, err := pool.Exec(context.Background(), putPublished, "late", "2 hours"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the row to be purged by a later pass", 15*time.Second, func() bool {
		return count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_id = 'late'`) == 0
	})
}

// OUTBOX_MAX_ATTEMPTS reaches the relay: with the broker unreachable and a cap of two, the row stops being retried
// at two attempts (the default cap of twenty keeps retrying with growing backoff).
func TestTheAttemptCapVariableReachesTheRelay(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1", "OUTBOX_MAX_ATTEMPTS": "2", "OUTBOX_RELAY_INTERVAL": "20ms"})
	pool := b.outboxPool()
	b.definePattern()
	b.scheduleRange("r", "2027-03-01", "2027-03-01", nil)
	eventually(t, "the row to reach two attempts", 60*time.Second, func() bool {
		return count(t, pool, `SELECT coalesce(max(attempts), 0) FROM outbox_events`) >= 2
	})
	// The relay keeps passing (every 20ms) and the capped row is no longer claimed: three more passes, no third attempt.
	b.waitForPasses(relayPasses, int(b.metric(relayPasses))+3)
	if n := count(t, pool, `SELECT max(attempts) FROM outbox_events`); n != 2 {
		t.Fatalf("attempts after three more passes = %d, want the cap of 2", n)
	}
}

// OUTBOX_RELAY_INTERVAL reaches the relay: with a one minute interval the first pass (at boot, empty) is followed by
// a wait, so a row written afterwards is still unpublished three seconds later (the default of 500ms would have published it).
func TestTheRelayIntervalVariableReachesTheRelay(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, map[string]string{"OUTBOX_RELAY_INTERVAL": "1m"})
	pool := b.outboxPool()
	b.waitForPasses(relayPasses, 1) // the first pass at boot found nothing: the row is written after it
	b.definePattern()
	b.scheduleRange("r", "2027-03-01", "2027-03-01", nil)
	time.Sleep(3 * time.Second) // what is observed is an absence: no second pass within the configured minute
	if n := b.metric(relayPasses); n != 1 {
		t.Fatalf("relay passes after three seconds = %v, want only the one at boot: the relay waits the configured minute", n)
	}
	if n := unpublished(t, pool); n != 1 {
		t.Fatalf("unpublished rows after three seconds = %d, want 1: the relay waits the configured minute", n)
	}
}

// A row that reached OUTBOX_MAX_ATTEMPTS shows on the parked gauge of /metrics: with the broker unreachable and
// a cap of two, the one event of the range is parked after two attempts, and the gauge counts it against
// that cap (a cap left at the default would count none).
func TestAParkedRowShowsOnTheParkedGauge(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1", "OUTBOX_MAX_ATTEMPTS": "2", "OUTBOX_RELAY_INTERVAL": "20ms"})
	b.definePattern()
	b.scheduleRange("r", "2027-03-01", "2027-03-01", nil)
	eventually(t, "the parked gauge to show the row", 60*time.Second, func() bool {
		_, _, body := b.call("GET", "/metrics", "", "")
		return strings.Contains(string(body), "workforce_scheduling_outbox_parked 1\n") &&
			strings.Contains(string(body), "workforce_scheduling_outbox_pending 1\n")
	})
}

// metric reads one unlabelled sample of /metrics.
func (b *booted) metric(name string) float64 {
	b.t.Helper()
	_, _, body := b.call("GET", "/metrics", "", "")
	for _, line := range strings.Split(string(body), "\n") {
		if v, ok := strings.CutPrefix(line, name+" "); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				b.t.Fatalf("metric %s = %q: %v", name, v, err)
			}
			return f
		}
	}
	b.t.Fatalf("metric %s is not exposed", name)
	return 0
}

// waitForPasses waits until a background loop has finished at least n passes, read from its counter on /metrics.
// A test that writes a row and relies on "the first pass at boot found nothing" must not sleep for that: on a
// slow runner the first pass runs after the write and takes the row.
func (b *booted) waitForPasses(counter string, n int) {
	b.t.Helper()
	eventually(b.t, fmt.Sprintf("%s to reach %d", counter, n), 60*time.Second, func() bool { return b.metric(counter) >= float64(n) })
}

const (
	relayPasses = "workforce_scheduling_outbox_relay_passes_total"
	purgePasses = "workforce_scheduling_outbox_purge_passes_total"
)
