//go:build integration

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

const (
	// bigRoster is the largest roster the aggregate takes.
	bigRoster = 5000
	// changed because: the wall-clock assertion on the publication (publishBound, 30 s) failed on a busy machine and on
	// develop alike and is gone; the time is logged and the work is asserted.
	//
	// drainBound is how long the test waits for the relay to deliver the events before it gives up: a guard against a hang,
	// not a statement about speed. The time a publication takes and the time the relay takes are LOGGED and never
	// asserted: a bound on them fails on a busy machine and on develop alike (a load average of 200 made the same
	// publication 40 s and 96 s). What the bound stood for is asserted in work units: the postgres package counts the
	// statements of a publication (TestPublishingFiveThousandAssignmentsSendsAFixedNumberOfStatements) and the relay
	// passes the drain takes (TestFiveThousandAssignmentEventsOnDistinctKeysLeaveTheOutboxInAFewPasses).
	drainBound = 5 * time.Minute
)

// seedBigRoster stores bigRoster draft assignments of one shift by SQL (the use cases would take as many requests), with
// a profile for each associate, and returns the shift.
func (r *roster) seedBigRoster(t *testing.T) {
	t.Helper()
	pool := r.outboxPool()
	if _, err := pool.Exec(t.Context(), `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, engagement_ends_on, registered_at, updated_at, version)
		SELECT 'BIG-' || lpad(g::text, 5, '0'), 'WH1', 'EMPLOYEE', 2400, NULL, now(), now(), 1 FROM generate_series(1, $1) g`, bigRoster); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT 'WH1', $1::date, $2::date, 'BIG-' || lpad(g::text, 5, '0'), s.id, '', s.shift_date, s.start_at, s.end_at
		FROM scheduled_shifts s, generate_series(1, $4) g WHERE s.id = $3::uuid`, day(2), day(40), r.a, bigRoster); err != nil {
		t.Fatal(err)
	}
}

// A publication of the largest roster is answered, writes one event row per assignment and the publication, and the relay
// delivers them all (the times are logged, not asserted): every assignment event has a key of its own (the
// schedule and the associate), so a batch holds many of them and the relay does not take a pass for each.
func TestAPublicationOfTheLargestRosterIsAnsweredAndDelivered(t *testing.T) {
	r := newRoster(t, nil)
	r.open(t)
	pool := r.outboxPool()
	eventually(t, "the setup events to be published", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	r.seedBigRoster(t)
	started := time.Now()
	code, _, body := r.call("POST", r.schedulePath+"/publications", "pub-big", "")
	answered := time.Since(started)
	t.Logf("publication of %d assignments: %d in %s", bigRoster, code, answered.Round(time.Millisecond))
	if code != 200 {
		t.Fatalf("publication = %d %s", code, body[:min(len(body), 300)])
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%schedule.%'`); n != bigRoster+1 {
		t.Fatalf("outbox rows = %d, want %d", n, bigRoster+1)
	}
	drained := time.Now()
	waitForTheOutboxToDrain(t, pool)
	t.Logf("relay delivered %d events in %s", bigRoster+1, time.Since(drained).Round(time.Millisecond))
	assertBigRosterMessages(t, decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, bigRoster+1, drainBound)))
}

// waitForTheOutboxToDrain waits for the relay to publish every row, logging the progress every five seconds.
func waitForTheOutboxToDrain(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	started, lastLog := time.Now(), time.Now()
	eventually(t, "the outbox to drain", drainBound, func() bool {
		left := unpublished(t, pool)
		if time.Since(lastLog) > 5*time.Second {
			lastLog = time.Now()
			t.Logf("%d of %d events still in the outbox after %s", left, bigRoster+1, time.Since(started).Round(time.Second))
		}
		return left == 0
	})
}

// assertBigRosterMessages checks the topic holds the publication once and one assignment event for each of the
// associates, each subjected by its key, so that no two of them share one.
func assertBigRosterMessages(t *testing.T, got []wireEvent) {
	t.Helper()
	published, seen := 0, map[string]bool{}
	for _, e := range got {
		switch e.Type {
		case schedulePublishedType:
			published++
			if e.Key != e.Subject || e.Data["assignment_count"] != float64(bigRoster) {
				t.Errorf("publication event = %+v", e)
			}
		case associateScheduledType:
			who, _ := e.Data["associate_id"].(string)
			if seen[who] || e.Key != e.Subject || !strings.HasSuffix(e.Key, "/"+who) {
				t.Errorf("assignment event of %q = %+v (seen before: %v)", who, e, seen[who])
			}
			seen[who] = true
		default:
			t.Errorf("unexpected event %s", e.Type)
		}
	}
	if published != 1 || len(seen) != bigRoster {
		t.Fatalf("%d publication events and %d distinct assignment events, want 1 and %d", published, len(seen), bigRoster)
	}
}
