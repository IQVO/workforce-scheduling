//go:build integration

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// distinctIDs drops the duplicates of at-least-once delivery the way a consumer does: by CloudEvents id.
func distinctIDs(evs []wireEvent) map[string]wireEvent {
	out := map[string]wireEvent{}
	for _, e := range evs {
		out[e.ID] = e
	}
	return out
}

// readAll reads every message from mark to the end offset of the topic.
func readAll(t *testing.T, mark int64) []wireEvent {
	t.Helper()
	end := kafkatest.EndOffset(t, events.TopicEvents)
	if end == mark {
		return nil
	}
	return decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, int(end-mark), 60*time.Second))
}

// With the broker down the API keeps answering and the events wait in the outbox (the pending gauge
// says so); when the broker is back every event is published, none is lost, and what at-least-once
// delivery repeats carries the same id, so a consumer that dedupes on it sees each event once.
func TestABrokerOutageLosesNothing(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil)
	pool := b.outboxPool()
	b.definePattern()
	mark := kafkatest.EndOffset(t, events.TopicEvents)

	kafkatest.Stop(t)
	restarted := false
	t.Cleanup(func() {
		if !restarted {
			kafkatest.Start(t)
		}
	})
	ids := b.scheduleRange("range-1", "2027-03-01", "2027-03-05", nil)
	if code, _, _ := b.call("GET", "/readyz", "", ""); code != 200 {
		t.Fatalf("readyz with the broker down = %d, want 200: Kafka is not part of readiness", code)
	}
	if n := unpublished(t, pool); n != 5 {
		t.Fatalf("unpublished rows with the broker down = %d, want 5", n)
	}
	eventually(t, "the pending gauge to show the backlog", 20*time.Second, func() bool {
		_, _, body := b.call("GET", "/metrics", "", "")
		return strings.Contains(string(body), "workforce_scheduling_outbox_pending 5\n") && strings.Contains(string(body), "workforce_scheduling_outbox_failed_total")
	})

	kafkatest.Start(t)
	restarted = true
	eventually(t, "the outbox to drain after the broker came back", 120*time.Second, func() bool { return unpublished(t, pool) == 0 })
	got := readAll(t, mark)
	unique := distinctIDs(got)
	if len(unique) != 5 {
		t.Fatalf("%d distinct events on the topic (%d messages), want the 5 that were written", len(unique), len(got))
	}
	seen := map[string]bool{}
	for _, e := range unique {
		seen[e.Subject] = true
	}
	for _, id := range ids {
		if !seen[id] {
			t.Errorf("the schedule of shift %s never reached the topic", id)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events WHERE attempts < 1`); n != 0 {
		t.Fatalf("%d rows were published without an attempt on record", n)
	}
}

// Stopping the process while the broker is down finishes within the shutdown bounds, leaves every event
// in the outbox unpublished, and the next process publishes them.
func TestShuttingDownWithTheBrokerDownLosesNothing(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	first := boot(t, dsn, nil)
	first.definePattern()
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	kafkatest.Stop(t)
	restarted := false
	t.Cleanup(func() {
		if !restarted {
			kafkatest.Start(t)
		}
	})
	ids := first.scheduleRange("range-1", "2027-03-01", "2027-03-03", nil)
	pool0 := first.outboxPool()
	eventually(t, "the relay to try and fail", 60*time.Second, func() bool {
		return count(t, pool0, `SELECT coalesce(max(attempts), 0) FROM outbox_events`) >= 1
	})
	first.cancel()
	select {
	case err := <-first.done:
		if err != nil {
			t.Fatalf("the api stopped with %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the api did not stop with the broker down")
	}
	pool := pgtest.Open(t, dsn)
	if n := unpublished(t, pool); n != len(ids) {
		t.Fatalf("unpublished rows after the shutdown = %d, want %d", n, len(ids))
	}
	if n := count(t, pool, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction'`); n != 0 {
		t.Fatalf("%d transactions were left open by the shutdown", n)
	}
	kafkatest.Start(t)
	restarted = true
	_ = boot(t, dsn, nil)
	eventually(t, "the second process to publish what the first left", 120*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if got := distinctIDs(readAll(t, mark)); len(got) != len(ids) {
		t.Fatalf("%d distinct events on the topic, want %d", len(got), len(ids))
	}
}
