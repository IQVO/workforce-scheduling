//go:build integration

package main

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const (
	schedulePublishedType   = "com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished"
	associateScheduledType  = "com.warehouse.wms.workforce-scheduling.schedule.AssociateScheduled"
	associateUnscheduledTyp = "com.warehouse.wms.workforce-scheduling.schedule.AssociateUnscheduled"
)

// day is today plus n days, written YYYY-MM-DD: the API runs on the system clock, so the dates of the flow move with it.
func day(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format("2006-01-02") }

// roster is a booted API with the work rules of WH1, two employees and three one-off shifts declared: A (day 10, 08:00-16:00 UTC),
// B (the same day, 12:00-20:00, which overlaps A) and C (the next day, 00:00-05:00, which leaves A's associate 8 hours of rest).
type roster struct {
	*booted
	schedulePath string
	a, bb, c     string
}

func (b *booted) call2(t *testing.T, method, path, key, doc string, want int) []byte {
	t.Helper()
	code, _, body := b.call(method, path, key, doc)
	if code != want {
		t.Fatalf("%s %s %s = %d %s, want %d", method, path, doc, code, body, want)
	}
	return body
}

func newRoster(t *testing.T, extra map[string]string) *roster {
	t.Helper()
	return newRosterWithClock(t, extra, system.Clock{})
}

// newRosterWithClock is newRoster on the clock given.
func newRosterWithClock(t *testing.T, extra map[string]string, clock ports.Clock) *roster {
	t.Helper()
	b := bootWithClock(t, pgtest.EmptyURL(t), extra, clock)
	r := &roster{booted: b}
	// the notice is the longest the policy allows, so every amendment of the flow is inside it: late
	b.call2(t, "PUT", "/sites/WH1/work-rules", "r-1", `{"max_shift_minutes":600,"min_rest_minutes":660,"max_weekly_minutes":2400,"max_consecutive_days":5,"publish_notice_days":60}`, 201)
	for _, id := range []string{"EMP-1", "EMP-2"} {
		b.call2(t, "POST", "/work-profiles", "p-"+id, fmt.Sprintf(`{"associate_id":%q,"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`, id), 201)
	}
	shift := func(code, date, start, end string) string {
		body := b.call2(t, "POST", "/sites/WH1/scheduled-shifts", "s-"+code,
			fmt.Sprintf(`{"code":%q,"date":%q,"start":"%sT%s:00Z","end":"%sT%s:00Z"}`, code, date, date, start, date, end), 201)
		return asMap(t, body)["scheduled_shift_id"].(string)
	}
	r.a = shift("A", day(10), "08:00", "16:00")
	r.bb = shift("B", day(10), "12:00", "20:00")
	r.c = shift("C", day(11), "00:00", "05:00")
	r.schedulePath = fmt.Sprintf("/sites/WH1/work-schedules/%s/%s", day(2), day(40))
	return r
}

func (r *roster) open(t *testing.T) {
	t.Helper()
	r.call2(t, "POST", "/sites/WH1/work-schedules", "o-1", fmt.Sprintf(`{"from":%q,"to":%q}`, day(2), day(40)), 201)
}

func (r *roster) assign(t *testing.T, key, who, shift string, want int) []byte {
	t.Helper()
	return r.call2(t, "POST", r.schedulePath+"/assignments", key, fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q}`, who, shift), want)
}

// A flow through HTTP over real Postgres and Kafka: a draft is built and refused for a double booking and a short rest
// without a trace on the topic, published all at once, amended inside the notice days, and the topic carries exactly the
// publication, one event per assignment and one per amendment, keyed and subjected by the schedule key (an assignment event by the schedule key and the associate), at the version
// each command produced, in order.
func TestTheRosterFlowIsAnnouncedOnceAndInOrder(t *testing.T) {
	r := newRoster(t, nil)
	pool := r.outboxPool()
	eventually(t, "the setup events to be published", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	r.open(t)

	r.assign(t, "a-1", "EMP-1", r.a, 201)
	if got := asMap(t, r.assign(t, "a-clash", "EMP-1", r.bb, 409))["type"]; got != "https://errors.workforce-scheduling.warehouse-systems.dev/associate-double-booked" {
		t.Fatalf("overlapping shifts = %v", got)
	}
	if got := asMap(t, r.assign(t, "a-rest", "EMP-1", r.c, 422))["type"]; got != "https://errors.workforce-scheduling.warehouse-systems.dev/rest-rule-broken" {
		t.Fatalf("a short rest = %v", got)
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%schedule.%'`); n != 0 {
		t.Fatalf("a draft raised %d events", n)
	}
	if got := asMap(t, r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)); got["status"] != "PUBLISHED" || got["version"] != 3.0 {
		t.Fatalf("publication = %v", got)
	}
	if code, _, _ := r.call("POST", r.schedulePath+"/publications", "pub-2", ""); code != 409 {
		t.Fatalf("a second publication = %d", code)
	}
	r.assign(t, "a-2", "EMP-2", r.a, 201)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "u-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.a), 200)

	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 4, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+4 {
		t.Fatalf("the topic grew by %d messages, want exactly 4: refusals and a draft announce nothing", end-mark)
	}
	assertRosterEvents(t, got, r.a)
}

func assertRosterEvents(t *testing.T, got []wireEvent, shift string) {
	t.Helper()
	key := fmt.Sprintf("WH1/%s/%s", day(2), day(40))
	type want struct {
		typ     string
		version float64
		who     string
		late    any
	}
	for i, w := range []want{
		{schedulePublishedType, 3, "", nil}, {associateScheduledType, 3, "EMP-1", false}, {associateScheduledType, 4, "EMP-2", true}, {associateUnscheduledTyp, 5, "EMP-1", true},
	} {
		e := got[i]
		wantKey := key // the publication is keyed by the schedule, an assignment event by the schedule and the associate
		if w.who != "" {
			wantKey = key + "/" + w.who
		}
		if e.Type != w.typ || e.Key != wantKey || e.Subject != wantKey || e.Data["version"] != w.version || e.Data["site"] != "WH1" || e.Source != "/warehouse/workforce-scheduling" ||
			e.Data["occurred_at"] != e.Time || e.SpecVersion != "1.0" {
			t.Errorf("message %d = %+v, want %s at version %v keyed %s", i, e, w.typ, w.version, wantKey)
		}
		if w.who == "" {
			continue
		}
		if e.Data["associate_id"] != w.who || e.Data["scheduled_shift_id"] != shift || e.Data["late"] != w.late {
			t.Errorf("message %d payload = %v, want %s on %s late=%v", i, e.Data, w.who, shift, w.late)
		}
	}
}

// Parallel opens of overlapping periods of one site, each a day later than the one before: exactly one is created and every other is
// refused as an overlap, never a deadlock and never a server error.
func TestParallelOpensOfOverlappingPeriodsAreOneCreationAndTheRestOverlaps(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	codes := make([]int, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = b.call("POST", "/sites/WH1/work-schedules", fmt.Sprintf("race-%d", i), fmt.Sprintf(`{"from":%q,"to":%q}`, day(2+i), day(30+i)))
		}()
	}
	wg.Wait()
	if got := tally(codes); got[http.StatusCreated] != 1 || got[http.StatusConflict] != racers-1 {
		t.Fatalf("answers %v, want one 201 and %d 409", got, racers-1)
	}
}

// Parallel assignments of one associate to shifts that overlap, to one schedule: exactly one is created and the rest are the double
// booking, whichever order they came in; the roster holds one assignment.
func TestParallelAssignmentsOfOneAssociateToOverlappingShiftsAreOneBooking(t *testing.T) {
	r := newRoster(t, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	r.open(t)
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		shift := []string{r.a, r.bb}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _, _ := r.call("POST", r.schedulePath+"/assignments", fmt.Sprintf("race-%d", i), fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, shift))
			codes[i] = code
		}()
	}
	wg.Wait()
	if got := tally(codes); got[http.StatusCreated] != 1 || got[http.StatusConflict] != len(codes)-1 {
		t.Fatalf("answers %v, want one 201 and %d 409", got, len(codes)-1)
	}
	if n := count(t, r.outboxPool(), `SELECT count(*) FROM work_schedule_assignments`); n != 1 {
		t.Fatalf("%d assignments stored, want one", n)
	}
}
