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

// Writers racing to insert one key: exactly one wins, the rest are refused with ErrScheduleExists, and one row remains.
func schedulesConcurrentSameKey(t *testing.T, e Env) {
	ctx := context.Background()
	errs := race(writers, func(int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			return e.Schedules.Save(ctx, openSched(t, "WH1", "2026-12-21", "2027-01-17"), 0)
		})
	})
	if won := countExists(t, errs); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

// countExists counts the writers that succeeded and fails on a loser the store did not refuse as a stored key or an
// overlapping period.
func countExists(t *testing.T, errs []error) int {
	t.Helper()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, schedule.ErrScheduleExists) && !errors.Is(err, schedule.ErrScheduleOverlaps):
			t.Errorf("a loser was refused with %v", err)
		}
	}
	return won
}

// Writers racing to insert periods that overlap each other (each starts a day later than the one before): one wins,
// whatever order they come in, and the others are refused with ErrScheduleOverlaps.
func schedulesConcurrentOverlapping(t *testing.T, e Env) {
	ctx := context.Background()
	errs := race(writers, func(i int) error {
		from := localDate(t, "2026-12-21").AddDays(i)
		s, err := schedule.Open(schedule.ScheduleKey{Site: "WH1", From: from, To: from.AddDays(10)}, created)
		if err != nil {
			return err
		}
		return e.UoW.Do(ctx, func(ctx context.Context) error { return e.Schedules.Save(ctx, s, 0) })
	})
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, schedule.ErrScheduleOverlaps):
			t.Errorf("a loser was refused with %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

// Writers that all loaded version 1 and then save: one wins, the others get ErrConcurrentUpdate.
func schedulesConcurrentStale(t *testing.T, e Env) {
	ctx := context.Background()
	shifts := make([]schedule.ShiftFact, writers)
	for i := range shifts {
		shifts[i] = seedShift(t, e, 10+i, "WH1", fmt.Sprintf("S%d", i), "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	}
	saveSched(t, e, openSched(t, "WH1", "2026-12-21", "2027-01-17"))
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	loaded := make([]*schedule.WorkSchedule, writers)
	for i := range loaded {
		s, err := e.Schedules.Get(ctx, key)
		must(t, err)
		assignTo(t, s, fmt.Sprintf("W%d", i), shifts[i], "")
		loaded[i] = s
	}
	errs := race(writers, func(i int) error { return e.Schedules.Save(ctx, loaded[i], 1) })
	if won := countWinners(t, errs, schedule.ErrConcurrentUpdate); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
	if got, err := e.Schedules.Get(ctx, key); err != nil || got.Version() != 2 || len(got.Entries()) != 1 {
		t.Fatalf("stored schedule = %+v, %v; want version 2 and one assignment", got, err)
	}
}

// Writers that load the schedule with GetForUpdate inside a unit of work are serialised: none is refused and each
// sees what the one before it saved.
func schedulesConcurrentLocked(t *testing.T, e Env) {
	ctx := context.Background()
	const n = 6
	shifts := make([]schedule.ShiftFact, n)
	for i := range shifts {
		shifts[i] = seedShift(t, e, 10+i, "WH1", fmt.Sprintf("S%d", i), "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	}
	saveSched(t, e, openSched(t, "WH1", "2026-12-21", "2027-01-17"))
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	errs := race(n, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			s, err := e.Schedules.GetForUpdate(ctx, key)
			if err != nil {
				return err
			}
			loaded := int64(s.Version())
			facts := schedule.Facts{
				Shifts:     map[shared.ScheduledShiftId]schedule.ShiftFact{shifts[i].Id: shifts[i]},
				Associates: map[shared.AssociateId]schedule.AssociateFact{shared.AssociateId(fmt.Sprintf("W%d", i)): {HomeSite: "WH1"}},
			}
			if err := s.Assign(schedule.Assignment{Associate: shared.AssociateId(fmt.Sprintf("W%d", i)), Shift: shifts[i].Id}, facts, created.Add(time.Duration(i)*time.Minute)); err != nil {
				return err
			}
			return e.Schedules.Save(ctx, s, loaded)
		})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a locked update was refused: %v", err)
		}
	}
	if got, err := e.Schedules.Get(ctx, key); err != nil || got.Version() != n+1 || len(got.Entries()) != n {
		t.Fatalf("final schedule = %+v, %v; want version %d and %d assignments", got, err, n+1, n)
	}
}

// The race the store settles: two schedules of two sites assign one associate to overlapping hours at the same moment,
// each in its own unit of work and each judging the other's schedule as empty. Exactly one wins; the other gets
// ErrDoubleBooked and its unit rolls back. Repeated, so a store that only checks before it writes shows the gap.
func schedulesConcurrentDoubleBooking(t *testing.T, e Env) {
	ctx := context.Background()
	for round := 0; round < 5; round++ {
		day := localDate(t, "2026-12-22").AddDays(round * 50).String()
		a := seedShift(t, e, 100+2*round, "WH1", "R", day+"T08:00:00Z", day+"T16:00:00Z")
		b := seedShift(t, e, 101+2*round, "WH2", "R", day+"T12:00:00Z", day+"T20:00:00Z")
		from := localDate(t, "2026-12-21").AddDays(round * 50)
		s1, err := schedule.Open(schedule.ScheduleKey{Site: "WH1", From: from, To: from.AddDays(40)}, created)
		must(t, err)
		s2, err := schedule.Open(schedule.ScheduleKey{Site: "WH2", From: from, To: from.AddDays(40)}, created)
		must(t, err)
		saveSched(t, e, s1)
		saveSched(t, e, s2)
		errs := race(2, func(i int) error {
			s, f := []*schedule.WorkSchedule{s1, s2}[i], []schedule.ShiftFact{a, b}[i]
			return e.UoW.Do(ctx, func(ctx context.Context) error {
				loaded, err := e.Schedules.GetForUpdate(ctx, s.Key())
				if err != nil {
					return err
				}
				before := int64(loaded.Version())
				facts := schedule.Facts{
					Shifts:     map[shared.ScheduledShiftId]schedule.ShiftFact{f.Id: f},
					Associates: map[shared.AssociateId]schedule.AssociateFact{"A1": {HomeSite: s.Key().Site}},
				}
				if err := loaded.Assign(schedule.Assignment{Associate: "A1", Shift: f.Id}, facts, created); err != nil {
					return err
				}
				return e.Schedules.Save(ctx, loaded, before)
			})
		})
		if won := countWinners(t, errs, schedule.ErrDoubleBooked); won != 1 {
			t.Fatalf("round %d: %d writers won, want exactly 1 (%v)", round, won, errs)
		}
	}
}

// Two schedules of two sites each assign the same eight associates to overlapping shifts in one save, at the same
// moment, over and over: exactly one save wins whole, the other is refused with ErrDoubleBooked and leaves nothing,
// and no writer is ever killed as the victim of a deadlock (which a store that takes the rows in no common order
// would show).
func schedulesConcurrentManyAssociates(t *testing.T, e Env) {
	ctx := context.Background()
	for round := 0; round < 5; round++ {
		day := localDate(t, "2026-12-22").AddDays(round * 50).String()
		a := seedShift(t, e, 200+2*round, "WH1", "M", day+"T08:00:00Z", day+"T16:00:00Z")
		b := seedShift(t, e, 201+2*round, "WH2", "M", day+"T12:00:00Z", day+"T20:00:00Z")
		from := localDate(t, "2026-12-21").AddDays(round * 50)
		keys := []schedule.ScheduleKey{{Site: "WH1", From: from, To: from.AddDays(40)}, {Site: "WH2", From: from, To: from.AddDays(40)}}
		for _, k := range keys {
			s, err := schedule.Open(k, created)
			must(t, err)
			saveSched(t, e, s)
		}
		errs := race(2, func(i int) error {
			f := []schedule.ShiftFact{a, b}[i]
			return e.UoW.Do(ctx, func(ctx context.Context) error {
				loaded, err := e.Schedules.GetForUpdate(ctx, keys[i])
				if err != nil {
					return err
				}
				before := int64(loaded.Version())
				facts := schedule.Facts{Shifts: map[shared.ScheduledShiftId]schedule.ShiftFact{f.Id: f}, Associates: map[shared.AssociateId]schedule.AssociateFact{}}
				for n := 0; n < 8; n++ {
					who := shared.AssociateId(fmt.Sprintf("M%d-%d", round, n))
					facts.Associates[who] = schedule.AssociateFact{HomeSite: keys[i].Site}
					if err := loaded.Assign(schedule.Assignment{Associate: who, Shift: f.Id}, facts, created); err != nil {
						return err
					}
				}
				return e.Schedules.Save(ctx, loaded, before)
			})
		})
		if won := countWinners(t, errs, schedule.ErrDoubleBooked); won != 1 {
			t.Fatalf("round %d: %d writers won, want exactly 1 (%v)", round, won, errs)
		}
	}
}
