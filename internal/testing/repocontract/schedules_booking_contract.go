package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// One associate is never on two shifts that overlap, in any two schedules of any sites: the store refuses the second
// one whatever the aggregate said, by one minute of overlap as by a whole shift, and leaves the first untouched.
func schedulesDoubleBooking(t *testing.T, e Env) {
	ctx := context.Background()
	morning := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	saveSched(t, e, withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", morning))
	n := 100
	for name, tc := range map[string]struct{ start, end string }{
		"one minute of overlap": {"2026-12-22T15:59:00Z", "2026-12-22T20:00:00Z"}, "the same hours": {"2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z"},
		"inside": {"2026-12-22T10:00:00Z", "2026-12-22T11:00:00Z"}, "around": {"2026-12-22T06:00:00Z", "2026-12-22T20:00:00Z"},
		"the same instants in another zone": {"2026-12-22T05:00:00-03:00", "2026-12-22T13:00:00-03:00"},
	} {
		n++
		other := seedShift(t, e, n, "WH2", fmt.Sprintf("S%d", n), tc.start, tc.end)
		s := withAssignment(t, openSched(t, "WH2", "2026-12-21", "2027-01-17"), "A1", other)
		if err := e.Schedules.Save(ctx, s, 0); !errors.Is(err, schedule.ErrDoubleBooked) {
			t.Errorf("%s: %v, want ErrDoubleBooked", name, err)
		}
		if _, err := e.Schedules.Get(ctx, s.Key()); err == nil {
			t.Errorf("%s: the refused schedule is stored", name)
		}
	}
	// Another associate on the same hours is fine.
	free := seedShift(t, e, 300, "WH2", "FREE", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	must(t, e.Schedules.Save(ctx, withAssignment(t, openSched(t, "WH2", "2026-12-21", "2027-01-17"), "A2", free), 0))
}

func withAssignment(t *testing.T, s *schedule.WorkSchedule, associate string, f schedule.ShiftFact) *schedule.WorkSchedule {
	t.Helper()
	assignTo(t, s, associate, f, "")
	return s
}

// A shift that ends when the next one starts does not overlap it: the window of an assignment is half open.
func schedulesTouchingIsNotDoubleBooking(t *testing.T, e Env) {
	ctx := context.Background()
	morning := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	evening := seedShift(t, e, 2, "WH2", "S2", "2026-12-22T16:00:00Z", "2026-12-22T20:00:00Z")
	before := seedShift(t, e, 3, "WH2", "S3", "2026-12-22T04:00:00Z", "2026-12-22T08:00:00Z")
	saveSched(t, e, withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", morning))
	s := withAssignment(t, withAssignment(t, openSched(t, "WH2", "2026-12-21", "2027-01-17"), "A1", evening), "A1", before)
	must(t, e.Schedules.Save(ctx, s, 0))
}

// Even a snapshot that holds two overlapping assignments of one associate (one the aggregate would never build)
// is refused by the store: the rule is the store's own, not only the aggregate's.
func schedulesDoubleBookingInOne(t *testing.T, e Env) {
	ctx := context.Background()
	one := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	two := seedShift(t, e, 2, "WH1", "S2", "2026-12-22T15:00:00Z", "2026-12-22T20:00:00Z")
	s := withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", one)
	snap := s.Snapshot()
	snap.Assignments = append(snap.Assignments, schedule.AssignmentSnapshot{
		AssociateId: "A1", ScheduledShiftId: two.Id.String(), Date: "2026-12-22", ShiftStart: two.Window.Start, ShiftEnd: two.Window.End,
	})
	bad, err := schedule.Restore(snap)
	must(t, err)
	if err := e.Schedules.Save(ctx, bad, 0); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("two overlapping assignments of one associate in one schedule: %v", err)
	}
}

// A publication takes the window of a shift as the calendar has it now: when the calendar moved the shift over
// the hours another schedule holds the associate for, saving the publication is ErrDoubleBooked.
func schedulesWindowMoves(t *testing.T, e Env) {
	ctx := context.Background()
	a := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T12:00:00Z")
	b := seedShift(t, e, 2, "WH2", "S2", "2026-12-22T13:00:00Z", "2026-12-22T17:00:00Z")
	first := withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", a)
	saveSched(t, e, first)
	saveSched(t, e, withAssignment(t, openSched(t, "WH2", "2026-12-21", "2027-01-17"), "A1", b))
	moved := a
	moved.Window = schedule.Window{Start: a.Window.Start.Add(2 * time.Hour), End: a.Window.End.Add(2 * time.Hour)} // now until 14:00
	loaded, err := e.Schedules.GetForUpdate(ctx, first.Key())
	must(t, err)
	facts := factsOf(loaded, moved)
	facts.Rules = nil
	must(t, loaded.Publish(facts, created.Add(time.Hour)))
	if err := e.Schedules.Save(ctx, loaded, 2); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("a publication over a window that moved into another schedule: %v", err)
	}
	if got, err := e.Schedules.Get(ctx, first.Key()); err != nil || got.Status() != schedule.StatusDraft || got.Version() != 2 {
		t.Fatalf("the refused save changed the stored schedule: %v, %+v", err, got)
	}
}

// A refused save changes nothing, not even the assignments it wrote before it failed: a store that applies the
// schedule row and then the assignments must undo the one when the other is refused.
func schedulesRefusedSaveChangesNothing(t *testing.T, e Env) {
	ctx := context.Background()
	held := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	free := seedShift(t, e, 2, "WH2", "S2", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	clash := seedShift(t, e, 3, "WH2", "S3", "2026-12-22T12:00:00Z", "2026-12-22T20:00:00Z")
	saveSched(t, e, withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", held))
	s := openSched(t, "WH2", "2026-12-21", "2027-01-17")
	saveSched(t, e, s)
	loaded, err := e.Schedules.GetForUpdate(ctx, s.Key())
	must(t, err)
	assignTo(t, loaded, "A2", free, "")
	assignTo(t, loaded, "A1", clash, "")
	if err := e.Schedules.Save(ctx, loaded, 1); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("Save = %v", err)
	}
	got, err := e.Schedules.Get(ctx, s.Key())
	must(t, err)
	if got.Version() != 1 || len(got.Entries()) != 0 {
		t.Fatalf("the refused save left %+v", got.Snapshot())
	}
	if rows, err := e.Roster.Bookings(ctx, []shared.AssociateId{"A2"}, localDate(t, "2026-12-01"), localDate(t, "2027-01-30"), s.Key()); err != nil || len(rows["A2"]) != 0 {
		t.Fatalf("the refused save left bookings: %v, %v", rows, err)
	}
}

// Taking the associate off a shift frees the hours: another schedule can take them at once.
func schedulesFreedByUnassign(t *testing.T, e Env) {
	ctx := context.Background()
	one := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	two := seedShift(t, e, 2, "WH2", "S2", "2026-12-22T10:00:00Z", "2026-12-22T14:00:00Z")
	first := withAssignment(t, openSched(t, "WH1", "2026-12-21", "2027-01-17"), "A1", one)
	saveSched(t, e, first)
	second := withAssignment(t, openSched(t, "WH2", "2026-12-21", "2027-01-17"), "A1", two)
	if err := e.Schedules.Save(ctx, second, 0); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("Save = %v", err)
	}
	must(t, first.Unassign("A1", one.Id, schedule.Facts{}, created))
	must(t, e.Schedules.Save(ctx, first, 2))
	must(t, e.Schedules.Save(ctx, second, 0))
}
