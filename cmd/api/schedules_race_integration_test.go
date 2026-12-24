//go:build integration

package main

import (
	"fmt"
	"net/http"
	"testing"
)

// tallyOf counts the statuses of a batch of answers.
func tallyOf(codes []int) map[int]int {
	out := map[int]int{}
	for _, c := range codes {
		out[c]++
	}
	return out
}

// seedAssociates registers the profiles EMP-RACE-00.. and returns their ids.
func (r *roster) seedAssociates(t *testing.T, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("EMP-RACE-%02d", i)
		r.call2(t, "POST", "/work-profiles", "rp-"+ids[i], fmt.Sprintf(`{"associate_id":%q,"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`, ids[i]), 201)
	}
	return ids
}

func (r *roster) assignAll(who []string, key string) []int {
	codes := make([]int, len(who))
	done := make(chan struct{}, len(who))
	start := make(chan struct{})
	for i := range who {
		go func() {
			<-start
			codes[i], _, _ = r.call("POST", r.schedulePath+"/assignments", fmt.Sprintf("%s-%d", key, i), fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q}`, who[i], r.a))
			done <- struct{}{}
		}()
	}
	close(start)
	for range who {
		<-done
	}
	return codes
}

// Assignments of different associates to one schedule, sent all at once over HTTP, all succeed in turn and each moves
// the version by one: the use case holds the row of the schedule for its command. Without the lock the losers of the
// version guard would answer a conflict.
func TestSimultaneousAssignmentsOverHTTPAllSucceed(t *testing.T) {
	r := newRoster(t, nil)
	r.open(t)
	ids := r.seedAssociates(t, 12)
	if got := tallyOf(r.assignAll(ids, "race")); got[http.StatusCreated] != len(ids) {
		t.Fatalf("answers %v, want %d x 201", got, len(ids))
	}
	got := asMap(t, r.call2(t, "GET", r.schedulePath, "", "", 200))
	if got["version"] != float64(1+len(ids)) || got["assignment_count"] != float64(len(ids)) {
		t.Fatalf("schedule = version %v with %v assignments, want %d and %d", got["version"], got["assignment_count"], 1+len(ids), len(ids))
	}
}

// A publication and assignments sent at the same time lose nothing: every request is answered 2xx, and the topic's
// events agree with the rows (the publication once, an assignment event for every stored assignment).
func TestAPublicationRacingAssignmentsLosesNothing(t *testing.T) {
	r := newRoster(t, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	r.open(t)
	ids := r.seedAssociates(t, 10)
	r.assign(t, "seed", "EMP-1", r.a, 201)
	pub := make(chan int, 1)
	go func() { c, _, _ := r.call("POST", r.schedulePath+"/publications", "pub-race", ""); pub <- c }()
	codes := r.assignAll(ids, "pr")
	if c := <-pub; c != 200 {
		t.Fatalf("the publication answered %d", c)
	}
	if got := tallyOf(codes); got[http.StatusCreated] != len(ids) {
		t.Fatalf("assignments answered %v, want %d x 201", got, len(ids))
	}
	pool := r.outboxPool()
	stored := count(t, pool, `SELECT count(*) FROM work_schedule_assignments`)
	published := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%.SchedulePublished'`)
	scheduled := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%.AssociateScheduled'`)
	if stored != len(ids)+1 || published != 1 || scheduled != stored {
		t.Fatalf("%d assignments stored, %d publication events and %d assignment events, want %d, 1 and %d", stored, published, scheduled, len(ids)+1, len(ids)+1)
	}
}
