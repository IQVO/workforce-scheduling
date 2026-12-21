//go:build integration

package main

import (
	"net/http"
	"sync"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A range of N dates writes N outbox rows in the same commit as the N shifts: the rows share the
// transaction's timestamp (now() is the start of the transaction) with the shifts.
func TestARangeWritesOneOutboxRowPerShiftInTheCommitOfTheShifts(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"}) // nothing publishes: the rows stay as written
	pool := b.outboxPool()
	b.definePattern()
	if n := count(t, pool, `SELECT count(*) FROM outbox_events`); n != 0 {
		t.Fatalf("defining a pattern wrote %d outbox rows, a pattern raises no event", n)
	}
	ids := b.scheduleRange("range-1", "2027-03-01", "2027-03-14", nil)
	if len(ids) != 10 {
		t.Fatalf("range created %d shifts, want 10", len(ids))
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events`); n != 10 {
		t.Fatalf("outbox rows = %d, want one per shift (10)", n)
	}
	if n := count(t, pool, `SELECT count(DISTINCT created_at) FROM (SELECT created_at FROM outbox_events UNION ALL SELECT created_at FROM scheduled_shifts) t`); n != 1 {
		t.Fatalf("the shifts and their outbox rows carry %d transaction timestamps, want one commit", n)
	}
}

// A replayed request, and a refused one, write no second row.
func TestAReplayOrARefusalWritesNoSecondRow(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := b.outboxPool()
	b.definePattern()
	ids := b.scheduleRange("range-1", "2027-03-01", "2027-03-03", nil)
	before := count(t, pool, `SELECT count(*) FROM outbox_events`)
	if before != 3 {
		t.Fatalf("outbox rows = %d, want 3", before)
	}
	code, hdr, _ := b.call("POST", "/sites/WH1/shift-patterns/DAY/schedulings", "range-1", `{"from":"2027-03-01","to":"2027-03-03"}`)
	if code != http.StatusCreated || hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay = %d %v", code, hdr)
	}
	if code, _, _ := b.call("POST", "/scheduled-shifts/"+ids[0]+"/cancellations", "cancel-1", `{"reason":"SITE_CLOSED"}`); code != 200 {
		t.Fatalf("cancel = %d", code)
	}
	after := count(t, pool, `SELECT count(*) FROM outbox_events`)
	if code, _, _ := b.call("POST", "/scheduled-shifts/"+ids[0]+"/reschedules", "re-1", `{"start":"2027-03-01T08:00:00Z","end":"2027-03-01T16:00:00Z"}`); code != 409 {
		t.Fatalf("reschedule of a cancelled shift = %d, want 409", code)
	}
	if code, _, _ := b.call("POST", "/scheduled-shifts/"+ids[0]+"/cancellations", "cancel-1", `{"reason":"SITE_CLOSED"}`); code != 200 {
		t.Fatalf("replayed cancel = %d", code)
	}
	if after != before+1 || count(t, pool, `SELECT count(*) FROM outbox_events`) != after {
		t.Fatalf("outbox rows before %d, after the cancel %d, after a refusal and a replay %d: only the cancel may add one", before, after, count(t, pool, `SELECT count(*) FROM outbox_events`))
	}
}

// Parallel requests with one key are one run and the rest replays: exactly one set of rows, whoever
// wins the race, and the losers' work, rolled back, leaves nothing behind.
func TestParallelRequestsWithOneKeyWriteOneSetOfRows(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := b.outboxPool()
	b.definePattern()
	const racers = 8
	var wg sync.WaitGroup
	codes := make([]int, racers)
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = b.call("POST", "/sites/WH1/shift-patterns/DAY/schedulings", "race-1", `{"from":"2027-03-01","to":"2027-03-05"}`)
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Errorf("racer %d answered %d, want 201 (the run or a replay)", i, c)
		}
	}
	if n, shifts := count(t, pool, `SELECT count(*) FROM outbox_events`), count(t, pool, `SELECT count(*) FROM scheduled_shifts`); n != 5 || shifts != 5 {
		t.Fatalf("outbox rows %d, shifts %d, want one set of 5 each", n, shifts)
	}
	if n := count(t, pool, `SELECT count(DISTINCT event_id) FROM outbox_events`); n != 5 {
		t.Fatalf("distinct event ids = %d, want 5", n)
	}
}
