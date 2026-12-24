package repocontract

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunScheduleRepoContract runs the contract of ports.ScheduleRepo and ports.RosterFacts against fresh
// implementations. Run calls it, so every adapter of the ports passes it.
func RunScheduleRepoContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"schedules-miss": schedulesMiss, "schedules-round-trip": schedulesRoundTrip, "schedules-both-bounds": schedulesBothBounds,
		"schedules-duplicate-insert": schedulesDuplicateInsert, "schedules-overlapping-periods": schedulesOverlappingPeriods,
		"schedules-version-guard": schedulesVersionGuard, "schedules-lost-update": schedulesLostUpdate,
		"schedules-changes-persist": schedulesChangesPersist, "schedules-instants-keep-microseconds": schedulesMicroseconds,
		"schedules-sites-compare-exactly": schedulesSitesCompareExactly, "schedules-unit-of-work-rollback": schedulesRollback,
		"schedules-paging": schedulesPaging, "schedules-paging-with-inserts": schedulesPagingWithInserts, "schedules-filters": schedulesFilters,
		"schedules-invalid-filters": schedulesInvalidFilters, "schedules-byte-order-of-many-sites": schedulesManySites,
		"schedules-double-booking": schedulesDoubleBooking, "schedules-double-booking-touching": schedulesTouchingIsNotDoubleBooking,
		"schedules-double-booking-in-one-schedule": schedulesDoubleBookingInOne, "schedules-double-booking-after-a-window-moves": schedulesWindowMoves,
		"schedules-refused-save-changes-nothing": schedulesRefusedSaveChangesNothing, "schedules-assignment-freed-by-unassign": schedulesFreedByUnassign,
		"schedules-concurrent-same-key": schedulesConcurrentSameKey, "schedules-concurrent-overlapping-periods": schedulesConcurrentOverlapping,
		"schedules-concurrent-stale-updates": schedulesConcurrentStale, "schedules-concurrent-locked-updates": schedulesConcurrentLocked,
		"schedules-concurrent-double-booking": schedulesConcurrentDoubleBooking, "schedules-concurrent-many-associates": schedulesConcurrentManyAssociates,
		"roster-shifts": rosterShifts, "roster-bookings": rosterBookings, "roster-cancelled-assignments": rosterCancelled,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

// scheduleDiff describes how two schedules differ, "" when they are the same. The instants are compared as
// instants: a store that keeps UTC loses the zone, not the moment.
func scheduleDiff(got, want *schedule.WorkSchedule) string {
	g, w := got.Snapshot(), want.Snapshot()
	if !g.OpenedAt.Equal(w.OpenedAt) || !g.UpdatedAt.Equal(w.UpdatedAt) || !g.PublishedAt.Equal(w.PublishedAt) || len(g.Assignments) != len(w.Assignments) {
		return fmt.Sprintf("instants or size: %+v vs %+v", g, w)
	}
	for i := range g.Assignments {
		a, b := g.Assignments[i], w.Assignments[i]
		if !a.ShiftStart.Equal(b.ShiftStart) || !a.ShiftEnd.Equal(b.ShiftEnd) {
			return fmt.Sprintf("assignment %d window %v - %v vs %v - %v", i, a.ShiftStart, a.ShiftEnd, b.ShiftStart, b.ShiftEnd)
		}
		g.Assignments[i].ShiftStart, g.Assignments[i].ShiftEnd, w.Assignments[i].ShiftStart, w.Assignments[i].ShiftEnd = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	}
	g.OpenedAt, g.UpdatedAt, g.PublishedAt, w.OpenedAt, w.UpdatedAt, w.PublishedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if !reflect.DeepEqual(g, w) {
		return fmt.Sprintf("%+v vs %+v", g, w)
	}
	return ""
}

func schedulesMiss(t *testing.T, e Env) {
	ctx := context.Background()
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	if _, err := e.Schedules.Get(ctx, key); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing schedule: %v", err)
	}
	if _, err := e.Schedules.GetForUpdate(ctx, key); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of a missing schedule: %v", err)
	}
	if got, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 5}); err != nil || len(got) != 0 {
		t.Fatalf("List of an empty store = %v, %v", got, err)
	}
}

// A saved schedule comes back whole: the assignments with their windows (written in a zone the store may
// drop), the intended path, the version, the late counter and the three instants, nothing pending.
func schedulesRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	night := seedShift(t, e, 1, "WH1", "NIGHT", "2027-01-12T22:00:00-03:00", "2027-01-13T06:00:00-03:00")
	day := seedShift(t, e, 2, "WH1", "DAY", "2027-01-14T08:00:00+05:30", "2027-01-14T16:00:00+05:30")
	s := openSched(t, "WH1", "2026-12-21", "2027-01-17")
	assignTo(t, s, "EMP-2", night, "PICK")
	assignTo(t, s, "EMP-1", day, "")
	assignTo(t, s, "EMP-1", night, "")
	facts := factsOf(s, night, day)
	facts.Associates["EMP-2"] = schedule.AssociateFact{HomeSite: "WH1", Qualifications: held(t, "PICK")}
	publishedAt(t, s, facts, "2026-12-02T08:00:00-03:00")
	saveSched(t, e, s)
	other := openSched(t, "WH2", "2026-12-21", "2027-01-17")
	saveSched(t, e, other)
	for _, want := range []*schedule.WorkSchedule{s, other} {
		byGet, err := e.Schedules.Get(ctx, want.Key())
		must(t, err)
		locked, err := e.Schedules.GetForUpdate(ctx, want.Key())
		must(t, err)
		for _, got := range []*schedule.WorkSchedule{byGet, locked} {
			if diff := scheduleDiff(got, want); diff != "" {
				t.Fatalf("stored schedule differs: %s", diff)
			}
			if got.PullEvents() != nil {
				t.Fatal("a loaded schedule carries pending events")
			}
			if loc := got.OpenedAt().Location(); loc != time.UTC {
				t.Fatalf("instants are read back in %v, want UTC", loc)
			}
		}
	}
	listed, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 5})
	must(t, err)
	if len(listed) != 2 || listed[0].Key.Site != "WH1" || listed[0].AssignmentCount != 3 || listed[0].Status != schedule.StatusPublished ||
		listed[0].Version != int64(s.Version()) || listed[1].AssignmentCount != 0 || listed[1].Status != schedule.StatusDraft || !listed[0].PublishedAt.Equal(s.PublishedAt()) {
		t.Fatalf("listing = %+v", listed)
	}
}

// The shortest period (one day) and the longest (42 days) are stored as written.
func schedulesBothBounds(t *testing.T, e Env) {
	ctx := context.Background()
	for site, to := range map[shared.SiteCode]string{"ONE": "2026-12-21", "LONG": "2027-01-31"} {
		saveSched(t, e, openSched(t, site, "2026-12-21", to))
		got, err := e.Schedules.Get(ctx, schedKey(t, site, "2026-12-21", to))
		must(t, err)
		if got.Key().To != localDate(t, to) {
			t.Fatalf("%s: stored period %v", site, got.Key())
		}
	}
}

// A second insert of a key never overwrites; the refusal is ErrScheduleExists, also for the stored schedule again.
func schedulesDuplicateInsert(t *testing.T, e Env) {
	ctx := context.Background()
	first := openSched(t, "WH1", "2026-12-21", "2027-01-17")
	saveSched(t, e, first)
	if err := e.Schedules.Save(ctx, openSched(t, "WH1", "2026-12-21", "2027-01-17"), 0); !errors.Is(err, schedule.ErrScheduleExists) {
		t.Fatalf("a second insert of the same key: %v", err)
	}
	if err := e.Schedules.Save(ctx, first, 0); !errors.Is(err, schedule.ErrScheduleExists) {
		t.Fatalf("an insert of the stored schedule again: %v", err)
	}
	if kept, err := e.Schedules.Get(ctx, first.Key()); err != nil || scheduleDiff(kept, first) != "" {
		t.Fatalf("a refused insert changed the stored schedule: %v", err)
	}
}

// Two schedules of one site never share a day: a partial overlap, a period inside, around, or sharing the first or
// the last day is ErrScheduleOverlaps; the next day, another site and the very same days of another site are fine.
func schedulesOverlappingPeriods(t *testing.T, e Env) {
	ctx := context.Background()
	saveSched(t, e, openSched(t, "WH1", "2026-12-21", "2027-01-17"))
	for name, tc := range map[string]struct{ from, to string }{
		"partial overlap": {"2027-01-10", "2027-02-10"}, "inside": {"2026-12-25", "2026-12-26"}, "around": {"2026-12-15", "2027-01-25"},
		"sharing the first day": {"2026-12-10", "2026-12-21"}, "sharing the last day": {"2027-01-17", "2027-01-20"},
		"the same days as a longer one": {"2026-12-21", "2027-01-18"},
	} {
		if err := e.Schedules.Save(ctx, openSched(t, "WH1", tc.from, tc.to), 0); !errors.Is(err, schedule.ErrScheduleOverlaps) {
			t.Errorf("%s: %v, want ErrScheduleOverlaps", name, err)
		}
	}
	for name, s := range map[string]*schedule.WorkSchedule{
		"the day before": openSched(t, "WH1", "2026-12-01", "2026-12-20"), "the day after": openSched(t, "WH1", "2027-01-18", "2027-01-18"),
		"another site, the same days": openSched(t, "WH2", "2026-12-21", "2027-01-17"),
	} {
		if err := e.Schedules.Save(ctx, s, 0); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 10}); err != nil || len(got) != 4 {
		t.Fatalf("stored %d schedules, %v; want 4", len(got), err)
	}
}

// An update applies only over the version the caller loaded: a stale loser and a schedule that was never stored are
// ErrConcurrentUpdate and none changes the stored row. A schedule that took two commands since it was loaded is
// saved over the version it loaded.
func schedulesVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	sh := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	saveSched(t, e, openSched(t, "WH1", "2026-12-21", "2027-01-17"))
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	first, err := e.Schedules.GetForUpdate(ctx, key)
	must(t, err)
	second, err := e.Schedules.GetForUpdate(ctx, key)
	must(t, err)
	assignTo(t, first, "A1", sh, "")
	must(t, e.Schedules.Save(ctx, first, 1))
	assignTo(t, second, "A2", sh, "")
	if err := e.Schedules.Save(ctx, second, 1); !errors.Is(err, schedule.ErrConcurrentUpdate) {
		t.Fatalf("a stale update: %v", err)
	}
	ghost := openSched(t, "WH9", "2026-12-21", "2027-01-17")
	assignTo(t, ghost, "A1", seedShift(t, e, 2, "WH9", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z"), "")
	if err := e.Schedules.Save(ctx, ghost, 1); !errors.Is(err, schedule.ErrConcurrentUpdate) {
		t.Fatalf("an update of a schedule that was never stored: %v", err)
	}
	if _, err := e.Schedules.Get(ctx, ghost.Key()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a refused update stored the schedule: %v", err)
	}
	if err := e.Schedules.Save(ctx, first, 5); !errors.Is(err, schedule.ErrConcurrentUpdate) {
		t.Fatalf("an update over a version that was never stored: %v", err)
	}
	stored, err := e.Schedules.Get(ctx, key)
	must(t, err)
	if stored.Version() != 2 || !stored.Has("A1", sh.Id) || stored.Has("A2", sh.Id) {
		t.Fatalf("a refused update changed the stored schedule: %+v", stored.Snapshot())
	}
}

// A schedule that took two commands since it was loaded is refused over a row another writer moved by exactly one
// version: its own version minus one equals the stored one, and the other writer's change must not be lost.
func schedulesLostUpdate(t *testing.T, e Env) {
	ctx := context.Background()
	s1 := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	s2 := seedShift(t, e, 2, "WH1", "S2", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	saveSched(t, e, openSched(t, "WH1", "2026-12-21", "2027-01-17"))
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	slow, err := e.Schedules.Get(ctx, key)
	must(t, err)
	fast, err := e.Schedules.Get(ctx, key)
	must(t, err)
	assignTo(t, fast, "A1", s1, "")
	must(t, e.Schedules.Save(ctx, fast, 1))
	assignTo(t, slow, "A2", s1, "")
	assignTo(t, slow, "A2", s2, "")
	if err := e.Schedules.Save(ctx, slow, 1); !errors.Is(err, schedule.ErrConcurrentUpdate) {
		t.Fatalf("a two-command schedule over a row another writer moved: %v", err)
	}
	if got, err := e.Schedules.Get(ctx, key); err != nil || got.Version() != 2 || !got.Has("A1", s1.Id) || len(got.Entries()) != 1 {
		t.Fatalf("the other writer's change was lost: %v, %+v", err, got)
	}
	again, err := e.Schedules.Get(ctx, key)
	must(t, err)
	assignTo(t, again, "A2", s1, "")
	assignTo(t, again, "A2", s2, "")
	must(t, e.Schedules.Save(ctx, again, 2))
	if got, err := e.Schedules.Get(ctx, key); err != nil || got.Version() != 4 || len(got.Entries()) != 3 {
		t.Fatalf("stored %v, %v; want version 4 and three assignments", got, err)
	}
}
