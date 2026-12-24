package repocontract

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// A shift the calendar has cancelled keeps its row and its counts (the schedule keeps its assignments), and the row says
// so: the single read and the unfiltered listing flag it, the closed filter keeps it, and the open filter leaves it out
// because its gap is not one to act on. A shift this database does not hold is not cancelled.
func coverageReaderCancelledShift(t *testing.T, e Env) {
	ctx := context.Background()
	live := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	gone := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	closed := seedShift(t, e, 3, "WH1", "S3", "2027-01-14T08:00:00Z", "2027-01-14T16:00:00Z")
	ghost := id(4) // the calendar holds no such shift
	for i, s := range []struct {
		shift shared.ScheduledShiftId
		heads int
	}{{live.Id, 3}, {gone.Id, 3}, {closed.Id, 0}, {ghost, 3}} {
		p := plan(s.shift, "PICK", s.heads, 1)
		p.Key.ShiftId = []string{"A", "B", "C", "D"}[i]
		storePlan(t, e, p)
		refresh(t, e, "WH1", covAt, coverage.Key{Shift: s.shift, Path: "PICK"})
	}
	cancelShift(t, e, gone.Id)
	cancelShift(t, e, closed.Id)

	ids := func(f repository.CoverageFilter) (got []shared.ScheduledShiftId, flags []bool) {
		t.Helper()
		f.Limit = 100
		entries, err := e.CoverageRead.List(ctx, f)
		must(t, err)
		for _, en := range entries {
			got, flags = append(got, en.Key.Shift), append(flags, en.ShiftCancelled)
		}
		return got, flags
	}
	check := func(name string, f repository.CoverageFilter, want []shared.ScheduledShiftId, wantFlags []bool) {
		t.Helper()
		got, flags := ids(f)
		if len(got) != len(want) {
			t.Fatalf("%s: shifts %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] || flags[i] != wantFlags[i] {
				t.Fatalf("%s: shifts %v flags %v, want %v %v", name, got, flags, want, wantFlags)
			}
		}
	}
	check("open", repository.CoverageFilter{Gap: repository.GapOpen}, []shared.ScheduledShiftId{live.Id, ghost}, []bool{false, false})
	check("closed", repository.CoverageFilter{Gap: repository.GapClosed}, []shared.ScheduledShiftId{closed.Id}, []bool{true})
	check("all", repository.CoverageFilter{}, []shared.ScheduledShiftId{live.Id, gone.Id, closed.Id, ghost}, []bool{false, true, true, false})
	check("the cancelled shift by itself, open", repository.CoverageFilter{Gap: repository.GapOpen, Shift: gone.Id}, nil, nil)
	check("the cancelled shift by itself", repository.CoverageFilter{Shift: gone.Id}, []shared.ScheduledShiftId{gone.Id}, []bool{true})

	for shift, want := range map[shared.ScheduledShiftId]bool{live.Id: false, gone.Id: true, ghost: false} {
		got, err := e.CoverageRead.Get(ctx, coverage.Key{Shift: shift, Path: "PICK"})
		must(t, err)
		if got.ShiftCancelled != want {
			t.Fatalf("Get %s: ShiftCancelled = %v, want %v", shift, got.ShiftCancelled, want)
		}
	}
	// counted as it stands: the cancel did not touch the row
	if got := row(t, e, coverage.Key{Shift: gone.Id, Path: "PICK"}); got.Gap != 3 || got.Required != 3 || got.Version != 1 {
		t.Fatalf("the row of the cancelled shift = %+v, want it as the plan and the roster left it", got)
	}
}
