//go:build integration

package main

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

// The event rows of the roster exist if and only if the commit does. With nothing publishing (the rows stay as written) a refusal,
// a replay of a refusal, a replay of a success, a publication the rules refuse, a second publication and the losers of a race write
// no row and change no state; every committed command writes the rows of its events and no more.
func TestARosterEventIsWrittenIfAndOnlyIfTheCommitHappens(t *testing.T) {
	r := newRoster(t, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := r.outboxPool()
	rows := func() int {
		return count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%.schedule.%'`)
	}
	state := func() string {
		var s string
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(status || ':' || version || ':' || (SELECT count(*) FROM work_schedule_assignments)::text, ','), '') FROM work_schedules`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	r.open(t)
	if rows() != 0 {
		t.Fatalf("a draft wrote %d event rows", rows())
	}
	r.assign(t, "a-1", "EMP-1", r.a, 201)
	// refusals write nothing and change nothing, and a final refusal replayed is still nothing
	before := state()
	for i := range 2 {
		if code, _, body := r.call("POST", r.schedulePath+"/assignments", "a-clash", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.bb)); code != 409 {
			t.Fatalf("round %d: the double booking = %d %s", i, code, body)
		}
	}
	if rows() != 0 || state() != before {
		t.Fatalf("a refused assignment left %d rows and the state %q (was %q)", rows(), state(), before)
	}
	// a publication the rules refuse (the shift was cancelled) writes no row and changes no state
	r.call2(t, "POST", "/scheduled-shifts/"+r.c+"/cancellations", "c-1", `{"reason":"SITE_CLOSED"}`, 200)
	r.assign(t, "a-3", "EMP-2", r.c, 422)
	r.call2(t, "POST", "/scheduled-shifts/"+r.a+"/cancellations", "c-2", `{"reason":"SITE_CLOSED"}`, 200)
	before = state()
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-refused", "", 422)
	if rows() != 0 || state() != before {
		t.Fatalf("a refused publication left %d rows and the state %q (was %q)", rows(), state(), before)
	}
	r.call2(t, "POST", r.schedulePath+"/unassignments", "u-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.a), 200)
	if rows() != 0 {
		t.Fatalf("an unassignment from a draft wrote %d rows", rows())
	}
	// the publication of an empty roster commits one row; its replay and a second publication write none
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-ok", "", 200)
	if code, hdr, _ := r.call("POST", r.schedulePath+"/publications", "pub-ok", ""); code != 200 || hdr.Get("Idempotency-Replayed") != "true" || rows() != 1 {
		t.Fatalf("the replay = %d %v with %d rows, want a replay and 1 row", code, hdr, rows())
	}
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-again", "", 409)
	if rows() != 1 {
		t.Fatalf("a second publication left %d rows, want 1", rows())
	}
}

// Racers assign one associate to two overlapping shifts of a published roster under distinct keys: exactly one commits, with its one
// event row, and the losers leave neither a row nor an assignment.
func TestTheLosersOfARosterRaceWriteNoEventRow(t *testing.T) {
	r := newRoster(t, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := r.outboxPool()
	rows := func() int {
		return count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%.schedule.%'`)
	}
	r.open(t)
	r.call2(t, "POST", r.schedulePath+"/publications", "pub", "", 200)
	d := day(20)
	e1 := r.oneOffShift(t, "R1", d, "08:00", "16:00")
	e2 := r.oneOffShift(t, "R2", d, "12:00", "20:00")
	base := rows()
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = r.call("POST", r.schedulePath+"/assignments", fmt.Sprintf("race-%d", i), fmt.Sprintf(`{"associate_id":"EMP-2","scheduled_shift_id":%q}`, []string{e1, e2}[i%2]))
		}()
	}
	wg.Wait()
	if got := tally(codes); got[http.StatusCreated] != 1 || got[http.StatusConflict] != len(codes)-1 || rows() != base+1 {
		t.Fatalf("answers %v and %d new rows, want one 201, %d 409 and one row", got, rows()-base, len(codes)-1)
	}
	if n := count(t, pool, `SELECT count(*) FROM work_schedule_assignments`); n != 1 {
		t.Fatalf("%d assignments stored, want one", n)
	}
}

func (r *roster) oneOffShift(t *testing.T, code, date, start, end string) string {
	t.Helper()
	body := r.call2(t, "POST", "/sites/WH1/scheduled-shifts", "s-"+code,
		fmt.Sprintf(`{"code":%q,"date":%q,"start":"%sT%s:00Z","end":"%sT%s:00Z"}`, code, date, date, start, date, end), 201)
	return asMap(t, body)["scheduled_shift_id"].(string)
}
