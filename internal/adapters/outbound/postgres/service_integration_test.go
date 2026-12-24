//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// now is "now" of the flow tests: Sunday 2026-12-20 at noon UTC. The 21st, a Monday, is ahead.
var now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// wired is the use cases over the Postgres adapters, with a recording sink and the test doubles
// for the clock and the ids (the only ports that are not storage).
type wired struct {
	pool *pgxpool.Pool
	sink *recordingSink
	svc  *usecases.Service
}

func newWired(t *testing.T) *wired {
	t.Helper()
	return wire(t, pgtest.NewPool(t))
}

func wire(t *testing.T, pool *pgxpool.Pool) *wired {
	t.Helper()
	sink := newRecordingSink(t, pool)
	svc := usecases.NewService(usecases.Deps{
		Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), UoW: watched(t, pool),
		Clock: memory.NewFixedClock(now), Ids: memory.NewSeqIds(), Events: sink,
	})
	return &wired{pool: pool, sink: sink, svc: svc}
}

func lisbonDays() usecases.PatternSpec {
	return usecases.PatternSpec{
		Name: "Day", Zone: "Europe/Lisbon", Weekdays: []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday"},
		Start: "06:00", End: "14:00", Breaks: []usecases.BreakInput{{OffsetMinutes: 240, Minutes: 30}},
	}
}

func (w *wired) define(t *testing.T, code string, spec usecases.PatternSpec) {
	t.Helper()
	if _, err := w.svc.DefinePattern(context.Background(), usecases.DefinePatternCmd{Site: "WH1", Code: code, PatternSpec: spec}); err != nil {
		t.Fatal(err)
	}
}

// storedShifts returns (id, date, status, version) of every shift row in listing order.
func storedShifts(t *testing.T, pool *pgxpool.Pool) [][4]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id::text, to_char(shift_date, 'YYYY-MM-DD'), status, version::text FROM scheduled_shifts ORDER BY shift_date, start_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][4]string
	for rows.Next() {
		var r [4]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3]); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// One representative flow through the use cases on the real adapters: define a pattern, schedule
// a range, reschedule a shift, cancel another, list the calendar; the events and the rows agree.
func TestTheShiftCalendarFlowOnPostgres(t *testing.T) {
	ctx := context.Background()
	w := newWired(t)
	w.define(t, "DAY", lisbonDays())
	created := w.scheduleWeek(t)
	monday, tuesday := created[0], created[1]
	w.changeTwo(t, monday.Id, tuesday.Id)
	w.checkListings(t, monday.Id)

	wantEvents := []recordedEvent{
		{"ShiftScheduled", created[0].Id, 1}, {"ShiftScheduled", created[1].Id, 1}, {"ShiftScheduled", created[2].Id, 1},
		{"ShiftScheduled", created[3].Id, 1}, {"ShiftScheduled", created[4].Id, 1},
		{"ShiftScheduled", monday.Id, 2}, {"ShiftCancelled", tuesday.Id, 2},
	}
	if got := w.sink.events(t); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("recorded events:\n%v\nwant\n%v", got, wantEvents)
	}
	wantRows := [][4]string{
		{monday.Id, "2026-12-21", "SCHEDULED", "2"}, {tuesday.Id, "2026-12-22", "CANCELLED", "2"}, {created[2].Id, "2026-12-23", "SCHEDULED", "1"},
		{created[3].Id, "2026-12-24", "SCHEDULED", "1"}, {created[4].Id, "2026-12-25", "SCHEDULED", "1"},
	}
	if got := storedShifts(t, w.pool); !reflect.DeepEqual(got, wantRows) {
		t.Fatalf("stored rows:\n%v\nwant\n%v", got, wantRows)
	}
	if shift, err := w.svc.GetShift(ctx, monday.Id); err != nil || shift.Start != "2026-12-21T07:00:00Z" || shift.Version != 2 {
		t.Fatalf("GetShift = %+v, %v", shift, err)
	}
}

// scheduleWeek schedules the week of the 21st, then the first three days again: the second
// range skips them all.
func (w *wired) scheduleWeek(t *testing.T) []views.ShiftView {
	t.Helper()
	ctx := context.Background()
	rng, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", "2026-12-21", "2026-12-27")
	if err != nil || len(rng.Created) != 5 || len(rng.Skipped) != 0 {
		t.Fatalf("ScheduleRange = %+v, %v; want the five weekdays", rng, err)
	}
	again, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", "2026-12-21", "2026-12-23")
	if err != nil || len(again.Created) != 0 || !reflect.DeepEqual(again.Skipped, []string{"2026-12-21", "2026-12-22", "2026-12-23"}) {
		t.Fatalf("a second range over the same dates = %+v, %v; want them skipped", again, err)
	}
	return rng.Created
}

// changeTwo reschedules the first shift and cancels the second.
func (w *wired) changeTwo(t *testing.T, rescheduleID, cancelID string) {
	t.Helper()
	ctx := context.Background()
	moved, err := w.svc.RescheduleShift(ctx, rescheduleID, usecases.WindowInput{Start: "2026-12-21T07:00:00Z", End: "2026-12-21T15:00:00Z"}, nil)
	if err != nil || moved.Version != 2 || moved.Start != "2026-12-21T07:00:00Z" || len(moved.Breaks) != 0 {
		t.Fatalf("RescheduleShift = %+v, %v", moved, err)
	}
	cancelled, err := w.svc.CancelShift(ctx, cancelID, "SITE_CLOSED")
	if err != nil || cancelled.Status != "CANCELLED" || cancelled.Version != 2 {
		t.Fatalf("CancelShift = %+v, %v", cancelled, err)
	}
}

// checkListings pages through the calendar and filters it.
func (w *wired) checkListings(t *testing.T, firstID string) {
	t.Helper()
	ctx := context.Background()
	page, err := w.svc.ListShifts(ctx, usecases.ShiftQuery{Site: "WH1", Limit: 3})
	if err != nil || len(page.Items) != 3 || page.NextCursor == "" {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	rest, err := w.svc.ListShifts(ctx, usecases.ShiftQuery{Site: "WH1", Limit: 3, Cursor: page.NextCursor})
	if err != nil || len(rest.Items) != 2 || rest.NextCursor != "" {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
	if page.Items[0].Id != firstID || page.Items[0].Version != 2 || page.Items[1].Status != "CANCELLED" || page.Items[1].CancelReason != "SITE_CLOSED" {
		t.Fatalf("the listing does not show the changes: %+v", page.Items[:2])
	}
	open, err := w.svc.ListShifts(ctx, usecases.ShiftQuery{Site: "WH1", Status: "SCHEDULED", From: "2026-12-22", To: "2026-12-24", Limit: 10})
	if err != nil || len(open.Items) != 2 {
		t.Fatalf("scheduled shifts from the 22nd to the 24th = %+v, %v; want the 23rd and the 24th", open, err)
	}
}

// A command the aggregate refuses, and a range one date of which cannot be built, leave neither
// a row nor an event behind: the unit of work rolls the whole command back.
func TestARefusedCommandLeavesNoRowAndNoEventOnPostgres(t *testing.T) {
	ctx := context.Background()
	w := newWired(t)
	w.define(t, "DAY", lisbonDays())
	rng, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", "2026-12-21", "2026-12-21")
	if err != nil || len(rng.Created) != 1 {
		t.Fatalf("ScheduleRange = %+v, %v", rng, err)
	}
	same := usecases.WindowInput{Start: rng.Created[0].Start, End: rng.Created[0].End}
	if _, err := w.svc.RescheduleShift(ctx, rng.Created[0].Id, same, []usecases.BreakInput{{OffsetMinutes: 240, Minutes: 30}}); err == nil {
		t.Fatal("a reschedule to the window and breaks the shift already has must be refused")
	}
	// 2027-03-28 is the day the clocks go forward in Lisbon: 01:00 does not exist.
	skip := lisbonDays()
	skip.Weekdays, skip.Start, skip.End = []string{"Sunday"}, "01:30", "09:30"
	w.define(t, "GAP", skip)
	// The 21st is built and saved before the 28th is refused: the rollback takes it down.
	if _, err := w.svc.ScheduleRange(ctx, "WH1", "GAP", "2027-03-21", "2027-03-28"); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Fatalf("a range with a date the pattern cannot produce: %v, want ErrInvalidWindow", err)
	}
	if got := len(storedShifts(t, w.pool)); got != 1 {
		t.Fatalf("%d shift rows, want only the first shift", got)
	}
	if got := w.sink.names(t); !reflect.DeepEqual(got, []string{"ShiftScheduled"}) {
		t.Fatalf("recorded events = %v", got)
	}
}
