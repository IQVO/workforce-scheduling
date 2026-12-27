package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunProposalContract runs the contract of the reads a schedule proposal is computed from (ports.ProposalReader) and of the
// snapshot it reads them in (ports.ReadSnapshot) against fresh implementations.
func RunProposalContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"proposal-schedules-overlapping": proposalSchedulesOverlapping, "proposal-open-gaps": proposalOpenGaps,
		"proposal-open-gaps-order-and-limit": proposalOpenGapsOrderAndLimit, "proposal-candidates": proposalCandidates,
		"proposal-candidates-order-and-cut": proposalCandidatesOrderAndCut, "proposal-invalid-queries": proposalInvalidQueries,
		"proposal-snapshot-passes-the-error-and-joins": proposalSnapshot, "proposal-minutes": proposalMinutes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func proposalSchedulesOverlapping(t *testing.T, e Env) {
	ctx := context.Background()
	for _, k := range []schedule.ScheduleKey{
		schedKey(t, "WH1", "2026-12-21", "2027-01-03"), schedKey(t, "WH1", "2027-01-04", "2027-01-17"), schedKey(t, "WH2", "2027-01-01", "2027-01-31"),
	} {
		saveSched(t, e, openSched(t, k.Site, k.From.String(), k.To.String()))
	}
	for _, c := range []struct {
		name     string
		from, to string
		limit    int
		want     []string
	}{
		{"inside the first", "2026-12-22", "2026-12-23", 5, []string{"2026-12-21"}},
		{"both ends of the first", "2026-12-21", "2027-01-03", 5, []string{"2026-12-21"}},
		{"across the two", "2027-01-02", "2027-01-05", 5, []string{"2026-12-21", "2027-01-04"}},
		{"one day of the second", "2027-01-04", "2027-01-04", 5, []string{"2027-01-04"}},
		{"cut by the limit, the first day first", "2027-01-02", "2027-01-05", 1, []string{"2026-12-21"}},
		{"before them all", "2026-12-01", "2026-12-20", 5, nil},
		{"after them all", "2027-01-18", "2027-02-01", 5, nil},
		{"starts the day before", "2026-12-20", "2026-12-21", 5, []string{"2026-12-21"}},
	} {
		got, err := e.Proposals.SchedulesOverlapping(ctx, "WH1", localDate(t, c.from), localDate(t, c.to), c.limit)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var days []string
		for _, k := range got {
			if k.Site != "WH1" {
				t.Fatalf("%s: a schedule of %s", c.name, k.Site)
			}
			days = append(days, k.From.String())
		}
		if fmt.Sprint(days) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", c.name, days, c.want)
		}
	}
	if got, err := e.Proposals.SchedulesOverlapping(ctx, "WH3", localDate(t, "2027-01-01"), localDate(t, "2027-01-02"), 2); err != nil || len(got) != 0 {
		t.Fatalf("a site with none: %v %v", got, err)
	}
}

// gapFixture is a site with shifts and plans: S1 (needs 3: two on a draft roster, one published elsewhere is not possible, so
// two drafts), S2 (needs 2, has none), S3 cancelled, S4 another site's, S5 planned by another site, S6 over-covered.
func proposalOpenGaps(t *testing.T, e Env) {
	s1 := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	s2 := seedShift(t, e, 2, "WH1", "S2", "2027-01-12T14:00:00Z", "2027-01-12T22:00:00Z")
	s3 := seedShift(t, e, 3, "WH1", "S3", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	s4 := seedShift(t, e, 4, "WH2", "S4", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	s5 := seedShift(t, e, 5, "WH1", "S5", "2027-01-14T08:00:00Z", "2027-01-14T16:00:00Z")
	s6 := seedShift(t, e, 6, "WH1", "S6", "2027-01-14T14:00:00Z", "2027-01-14T22:00:00Z")
	roster(t, e, false, seat{"A1", "PICK", s1}, seat{"A2", "PICK", s1}, seat{"A3", "PICK", s6}, seat{"A4", "PICK", s6})
	storePlan(t, e, planFor(s1.Id, "PICK", 3, 1))
	storePlan(t, e, planFor(s1.Id, "PACK", 1, 2))
	storePlan(t, e, planFor(s2.Id, "PICK", 2, 3))
	storePlan(t, e, planFor(s3.Id, "PICK", 2, 4))
	forWH2 := planFor(s4.Id, "PICK", 2, 5)
	forWH2.Key.Site = "WH2"
	storePlan(t, e, forWH2)
	storePlan(t, e, planFor(s6.Id, "PICK", 1, 6))
	other := planFor(s5.Id, "PICK", 2, 7)
	other.Key.Site = "WH2" // a plan of another site for a shift of WH1: kept, never a gap
	storePlan(t, e, other)
	for _, k := range []struct {
		site shared.SiteCode
		key  coverage.Key
	}{
		{"WH1", coverage.Key{Shift: s1.Id, Path: "PICK"}}, {"WH1", coverage.Key{Shift: s1.Id, Path: "PACK"}}, {"WH1", coverage.Key{Shift: s2.Id, Path: "PICK"}},
		{"WH1", coverage.Key{Shift: s3.Id, Path: "PICK"}}, {"WH2", coverage.Key{Shift: s4.Id, Path: "PICK"}}, {"WH1", coverage.Key{Shift: s6.Id, Path: "PICK"}},
		{"WH2", coverage.Key{Shift: s5.Id, Path: "PICK"}},
	} {
		refresh(t, e, k.site, covAt, k.key)
	}
	cancelShift(t, e, s3.Id)
	ctx := context.Background()
	q := repository.GapQuery{Site: "WH1", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-14"), Limit: 50}
	got, err := e.Proposals.OpenGaps(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []proposal.Gap{{Shift: s1.Id, Path: "PACK", Missing: 1}, {Shift: s1.Id, Path: "PICK", Missing: 1}, {Shift: s2.Id, Path: "PICK", Missing: 2}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the gaps are the plan less the heads of both rosters, of the site, of shifts not cancelled:\n got %v\nwant %v", got, want)
	}
	q.Paths = []shared.QualificationName{"PICK", "NONE"}
	if got, _ = e.Proposals.OpenGaps(ctx, q); len(got) != 2 || got[0].Path != "PICK" || got[1].Shift != s2.Id {
		t.Fatalf("narrowed to PICK: %v", got)
	}
	q.Paths = nil
	q.To = localDate(t, "2027-01-12")
	if got, _ = e.Proposals.OpenGaps(ctx, q); len(got) != 3 {
		t.Fatalf("the last day is included: %v", got)
	}
	q.From, q.To = localDate(t, "2027-01-13"), localDate(t, "2027-01-14")
	if got, _ = e.Proposals.OpenGaps(ctx, q); len(got) != 0 {
		t.Fatalf("a cancelled shift, a plan of another site and an over-covered shift are no gaps: %v", got)
	}
	if got, _ = e.Proposals.OpenGaps(ctx, repository.GapQuery{Site: "WH2", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-14"), Limit: 5}); len(got) != 1 || got[0].Shift != s4.Id {
		t.Fatalf("the other site: %v", got)
	}
}

func proposalOpenGapsOrderAndLimit(t *testing.T, e Env) {
	var want []proposal.Gap
	// declared out of order: the later shift first, and two paths on the same shift
	late := seedShift(t, e, 1, "WH1", "L", "2027-01-12T20:00:00Z", "2027-01-13T04:00:00Z")
	early := seedShift(t, e, 2, "WH1", "E", "2027-01-12T06:00:00Z", "2027-01-12T14:00:00Z")
	next := seedShift(t, e, 3, "WH1", "N", "2027-01-13T06:00:00Z", "2027-01-13T14:00:00Z")
	for i, s := range []schedule.ShiftFact{late, next, early} {
		for j, path := range []shared.QualificationName{"PICK", "PACK"} {
			storePlan(t, e, planFor(s.Id, path, 1+j, int64(10+i*2+j)))
			refresh(t, e, "WH1", covAt, coverage.Key{Shift: s.Id, Path: path})
		}
	}
	for _, s := range []schedule.ShiftFact{early, late, next} {
		want = append(want, proposal.Gap{Shift: s.Id, Path: "PACK", Missing: 2}, proposal.Gap{Shift: s.Id, Path: "PICK", Missing: 1})
	}
	ctx := context.Background()
	q := repository.GapQuery{Site: "WH1", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-13"), Limit: 50}
	got, err := e.Proposals.OpenGaps(ctx, q)
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("by day, start, shift and path:\n got %v (%v)\nwant %v", got, err, want)
	}
	q.Limit = 4
	if got, _ = e.Proposals.OpenGaps(ctx, q); fmt.Sprint(got) != fmt.Sprint(want[:4]) {
		t.Fatalf("the first four: %v", got)
	}
}

func proposalCandidates(t *testing.T, e Env) {
	mk := func(n int, site shared.SiteCode, quals ...[3]string) {
		p := newProfile(t, profileAssociate(n), site, "")
		for _, q := range quals {
			grantQualification(t, p, q[0], q[1], q[2])
		}
		saveProfile(t, e, p)
	}
	mk(1, "WH1", [3]string{"PICK", "2026-12-01", ""})
	mk(2, "WH1", [3]string{"PACK", "2026-12-01", ""})
	mk(3, "WH2", [3]string{"PICK", "2026-12-01", ""})
	mk(4, "WH1", [3]string{"PICK", "2026-12-01", "2027-01-11"}) // expires the day before the window
	mk(5, "WH1", [3]string{"PICK", "2027-01-20", ""})           // starts after the window
	mk(6, "WH1", [3]string{"PICK", "2027-01-12", "2027-01-12"}) // valid one day of the window
	mk(7, "WH1")                                                // holds nothing
	mk(8, "WH1", [3]string{"PICK", "2026-12-01", "2027-01-12"}) // expires on the first day: inclusive
	ctx := context.Background()
	q := repository.CandidateQuery{Site: "WH1", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-14"), Paths: []shared.QualificationName{"PICK"}, Limit: 50}
	pool, err := e.Proposals.Candidates(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []shared.AssociateId{profileAssociate(1), profileAssociate(6), profileAssociate(8)}
	if fmt.Sprint(pool.Associates) != fmt.Sprint(want) || pool.Cut || !pool.SiteHasAssociates {
		t.Fatalf("based at the site, holding PICK on a day of the window: %v cut %v site %v, want %v", pool.Associates, pool.Cut, pool.SiteHasAssociates, want)
	}
	q.Paths = []shared.QualificationName{"PACK", "PICK"}
	if pool, _ = e.Proposals.Candidates(ctx, q); len(pool.Associates) != 4 {
		t.Fatalf("either path: %v", pool.Associates)
	}
	q.Paths = nil
	if pool, _ = e.Proposals.Candidates(ctx, q); len(pool.Associates) != 7 {
		t.Fatalf("no path named: everyone at the site: %v", pool.Associates)
	}
	q.Paths = []shared.QualificationName{"FORKLIFT"}
	if pool, _ = e.Proposals.Candidates(ctx, q); len(pool.Associates) != 0 || pool.Cut || !pool.SiteHasAssociates {
		t.Fatalf("a site with associates and none qualified: %+v", pool)
	}
	q.Site = "WH9"
	if pool, _ = e.Proposals.Candidates(ctx, q); len(pool.Associates) != 0 || pool.SiteHasAssociates {
		t.Fatalf("a site with no associate: %+v", pool)
	}
}

func proposalCandidatesOrderAndCut(t *testing.T, e Env) {
	// byte order, not the order of a locale: upper case before lower case, and a number before a letter
	for _, id := range []shared.AssociateId{"b2", "B1", "a3", "A4", "10", "9"} {
		p := newProfile(t, id, "WH1", "")
		grantQualification(t, p, "PICK", "2026-12-01", "")
		saveProfile(t, e, p)
	}
	ctx := context.Background()
	q := repository.CandidateQuery{Site: "WH1", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-12"), Paths: []shared.QualificationName{"PICK"}, Limit: 6}
	pool, err := e.Proposals.Candidates(ctx, q)
	if want := []shared.AssociateId{"10", "9", "A4", "B1", "a3", "b2"}; err != nil || fmt.Sprint(pool.Associates) != fmt.Sprint(want) || pool.Cut {
		t.Fatalf("%v cut %v (%v), want %v", pool.Associates, pool.Cut, err, want)
	}
	q.Limit = 4
	if pool, _ = e.Proposals.Candidates(ctx, q); fmt.Sprint(pool.Associates) != fmt.Sprint([]shared.AssociateId{"10", "9", "A4", "B1"}) || !pool.Cut {
		t.Fatalf("the first four by id, and more behind them: %v cut %v", pool.Associates, pool.Cut)
	}
	q.Limit = 5
	if pool, _ = e.Proposals.Candidates(ctx, q); len(pool.Associates) != 5 || !pool.Cut {
		t.Fatalf("%v cut %v", pool.Associates, pool.Cut)
	}
}

func proposalInvalidQueries(t *testing.T, e Env) {
	ctx := context.Background()
	day, later := localDate(t, "2027-01-12"), localDate(t, "2027-01-13")
	for name, err := range map[string]error{
		"overlapping, no limit":      second(e.Proposals.SchedulesOverlapping(ctx, "WH1", day, later, 0)),
		"overlapping, no site":       second(e.Proposals.SchedulesOverlapping(ctx, "", day, later, 1)),
		"overlapping, end first":     second(e.Proposals.SchedulesOverlapping(ctx, "WH1", later, day, 1)),
		"overlapping, no date":       second(e.Proposals.SchedulesOverlapping(ctx, "WH1", shared.LocalDate{}, day, 1)),
		"gaps, no limit":             second(e.Proposals.OpenGaps(ctx, repository.GapQuery{Site: "WH1", From: day, To: later})),
		"gaps, no site":              second(e.Proposals.OpenGaps(ctx, repository.GapQuery{From: day, To: later, Limit: 1})),
		"gaps, end first":            second(e.Proposals.OpenGaps(ctx, repository.GapQuery{Site: "WH1", From: later, To: day, Limit: 1})),
		"candidates, no limit":       second(e.Proposals.Candidates(ctx, repository.CandidateQuery{Site: "WH1", From: day, To: later})),
		"candidates, no site":        second(e.Proposals.Candidates(ctx, repository.CandidateQuery{From: day, To: later, Limit: 1})),
		"candidates, end first":      second(e.Proposals.Candidates(ctx, repository.CandidateQuery{Site: "WH1", From: later, To: day, Limit: 1})),
		"candidates, no date at all": second(e.Proposals.Candidates(ctx, repository.CandidateQuery{Site: "WH1", Limit: 1})),
	} {
		if !errors.Is(err, repository.ErrInvalidProposalQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func proposalSnapshot(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	if err := e.Snapshot.ReadSnapshot(ctx, func(context.Context) error { return boom }); err != boom {
		t.Fatalf("the error of the function is returned unchanged: %v", err)
	}
	ran := 0
	err := e.Snapshot.ReadSnapshot(ctx, func(ctx context.Context) error {
		ran++
		// a read of a repository inside joins the snapshot, and a snapshot inside a snapshot joins the first
		if _, err := e.Proposals.OpenGaps(ctx, repository.GapQuery{Site: "WH1", From: localDate(t, "2027-01-12"), To: localDate(t, "2027-01-12"), Limit: 1}); err != nil {
			return err
		}
		return e.Snapshot.ReadSnapshot(ctx, func(context.Context) error { ran++; return nil })
	})
	if err != nil || ran != 2 {
		t.Fatalf("ran %d times: %v", ran, err)
	}
}

// planFor is plan with a shift id of its own: the producer keys a plan by (site, shift id, path), so two shifts planned by one
// shift id and path are one plan, the later version replacing the first.
func planFor(shift shared.ScheduledShiftId, path shared.QualificationName, heads int, version int64) coverage.Requirement {
	r := plan(shift, path, heads, version)
	r.Key.ShiftId = "PLAN-" + shift.String()
	return r
}

// Minutes sums, for the associates asked about, the whole minutes of the assignments in every schedule of every site whose shift
// starts on a day of the range (both ends included): a shift before it, after it, or of another associate is not counted, a
// shift that starts on the last day and ends on the next counts whole, an associate with none is missing, and the ids come in
// any order, with repeats.
func proposalMinutes(t *testing.T, e Env) {
	ctx := context.Background()
	s20 := seedShift(t, e, 1, "WH1", "S20", "2026-12-20T08:00:00Z", "2026-12-20T16:00:00Z")
	s22 := seedShift(t, e, 2, "WH1", "S22", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	s23 := seedShift(t, e, 3, "WH1", "S23", "2026-12-23T08:00:00Z", "2026-12-23T09:30:00Z")
	night := seedShift(t, e, 4, "WH1", "NIGHT", "2026-12-24T22:00:00Z", "2026-12-25T06:00:00Z")
	s30 := seedShift(t, e, 5, "WH1", "S30", "2026-12-30T08:00:00Z", "2026-12-30T16:00:00Z")
	w23 := seedShift(t, e, 6, "WH2", "W23", "2026-12-23T14:00:00Z", "2026-12-23T20:00:00Z")
	mine := openSched(t, "WH1", "2026-12-14", "2027-01-24")
	for _, a := range []struct {
		who string
		f   schedule.ShiftFact
	}{{"A1", s20}, {"A1", s22}, {"A1", night}, {"A1", s30}, {"A2", s22}, {"A2", s23}} {
		assignTo(t, mine, a.who, a.f, "")
	}
	saveSched(t, e, mine)
	other := openSched(t, "WH2", "2026-12-14", "2027-01-24")
	assignTo(t, other, "A1", w23, "")
	saveSched(t, e, other)
	from, to := localDate(t, "2026-12-22"), localDate(t, "2026-12-24")
	got, err := e.Proposals.Minutes(ctx, []shared.AssociateId{"A3", "A2", "A1", "A9", "A1"}, from, to)
	want := map[shared.AssociateId]int{"A1": 480 + 360 + 480, "A2": 480 + 90}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Minutes = %v (%v), want %v: A1 holds a shift of 8 h, one of 6 h at another site and a night shift that starts on the last day; the shifts of the 20th and the 30th are out, A3 and A9 hold none", got, err, want)
	}
	if got, err = e.Proposals.Minutes(ctx, []shared.AssociateId{"A1"}, from, from); err != nil || fmt.Sprint(got) != "map[A1:480]" {
		t.Fatalf("one day: %v %v", got, err)
	}
	if got, err = e.Proposals.Minutes(ctx, nil, from, to); err != nil || len(got) != 0 {
		t.Fatalf("nobody: %v %v", got, err)
	}
	many := make([]shared.AssociateId, repository.MaxMinutesAssociates+1)
	for i := range many {
		many[i] = shared.AssociateId(fmt.Sprintf("M%05d", i))
	}
	for name, err := range map[string]error{
		"too many ids":     second(e.Proposals.Minutes(ctx, many, from, to)),
		"a reversed range": second(e.Proposals.Minutes(ctx, many[:1], to, from)),
		"a zero day":       second(e.Proposals.Minutes(ctx, many[:1], shared.LocalDate{}, to)),
	} {
		if !errors.Is(err, repository.ErrInvalidProposalQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err = e.Proposals.Minutes(ctx, many[:repository.MaxMinutesAssociates], from, to); err != nil || len(got) != 0 {
		t.Fatalf("the most ids it takes: %v %v", len(got), err)
	}
}
