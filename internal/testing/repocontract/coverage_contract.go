package repocontract

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunCoverageContract runs the contract of the coverage projection and its stores (ports.CoverageProjector,
// ports.RequirementCopy, ports.ConsumedEvents, ports.CoverageReader) against fresh implementations.
func RunCoverageContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"coverage-counts-published-and-draft": coverageCountsPublishedAndDraft, "coverage-evaluated-follows-the-rule": coverageEvaluatedFollowsTheRule,
		"coverage-evaluated-ignores-drafts-and-empty-keys": coverageEvaluatedIgnoresDraftsAndEmptyKeys, "coverage-evaluated-skips-a-mismatch": coverageEvaluatedSkipsAMismatch, "coverage-unchanged-changes-nothing": coverageUnchanged,
		"coverage-gap-events-follow-the-rule": coverageGapEvents, "coverage-counts-only-the-path-and-the-shift": coverageOnlyThePathAndShift,
		"coverage-unknown-shift-and-site-mismatch": coverageUnknownShiftAndMismatch, "coverage-repointed-plan": coverageRepointedPlan,
		"coverage-events-in-key-order": coverageEventsInKeyOrder, "coverage-plans-sharing-a-shift": coveragePlansSharingAShift, "coverage-rolled-back-leaves-nothing": coverageRolledBack,
		"coverage-requirements-round-trip": requirementsRoundTrip, "coverage-requirements-version-guard": requirementsVersionGuard,
		"coverage-claims": consumedClaims, "coverage-claim-rolled-back": consumedClaimRolledBack,
		"coverage-reader-get": coverageReaderGet, "coverage-reader-list": coverageReaderList, "coverage-reader-filters": coverageReaderFilters,
		"coverage-reader-unmatched": coverageReaderUnmatched, "coverage-reader-invalid-filters": coverageReaderInvalid,
		"coverage-reader-cancelled-shift":       coverageReaderCancelledShift,
		"coverage-more-published-than-required": coverageMoreThanRequired, "coverage-site-follows-the-plan": coverageSiteFollowsThePlan,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

const (
	covFrom = "2026-12-21"
	covTo   = "2027-01-17"
)

var covAt = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

// plan is a labour plan of WH1 for the scheduled shift and the path at the version.
func plan(shift shared.ScheduledShiftId, path shared.QualificationName, heads int, version int64) coverage.Requirement {
	return coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-AM", Path: path},
		PlannedHeads: heads, Hours: 7.5, HeadsSource: coverage.SourceRequest, ScheduledShift: shift, Version: version,
	}
}

// storePlan stores the requirement the way the consumer does, holding its key first.
func storePlan(t *testing.T, e Env, r coverage.Requirement) {
	t.Helper()
	ctx := context.Background()
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		if _, _, err := e.Requirements.GetForUpdate(ctx, r.Key); err != nil {
			return err
		}
		changed, err := e.Requirements.Save(ctx, r, covAt)
		if err == nil && !changed {
			t.Fatalf("plan %s v%d was refused", r.Key, r.Version)
		}
		return err
	}))
}

// refresh recomputes the keys in one unit of work, the way a use case does, and returns the events.
func refresh(t *testing.T, e Env, site shared.SiteCode, at time.Time, keys ...coverage.Key) []coverage.CoverageGapDetected {
	t.Helper()
	var gaps []coverage.CoverageGapDetected
	for _, ev := range refreshAll(t, e, site, at, keys...) {
		if g, ok := ev.(coverage.CoverageGapDetected); ok {
			gaps = append(gaps, g)
		}
	}
	return gaps
}

// refreshAll is refresh with every event the recompute raises, evaluations included, in the order it returned them.
func refreshAll(t *testing.T, e Env, site shared.SiteCode, at time.Time, keys ...coverage.Key) []coverage.Event {
	t.Helper()
	var evs []coverage.Event
	targets := make([]coverage.Target, 0, len(keys))
	for _, k := range keys {
		targets = append(targets, coverage.Target{Key: k, Site: site})
	}
	must(t, e.UoW.Do(context.Background(), func(ctx context.Context) error {
		var err error
		evs, err = e.Coverage.Refresh(ctx, targets, at)
		return err
	}))
	return evs
}

func row(t *testing.T, e Env, k coverage.Key) coverage.Row {
	t.Helper()
	r, err := e.CoverageRead.Get(context.Background(), k)
	must(t, err)
	return r.Row
}

// roster opens the schedule of WH1 over covFrom..covTo with the assignments (associate, path) on the shifts, saves
// it as a draft and, when publish is set, publishes it in a second save.
type seat struct {
	who  string
	path shared.QualificationName
	on   schedule.ShiftFact
}

func roster(t *testing.T, e Env, publish bool, seats ...seat) *schedule.WorkSchedule {
	t.Helper()
	ctx := context.Background()
	s := openSched(t, "WH1", covFrom, covTo)
	facts := schedule.Facts{Shifts: map[shared.ScheduledShiftId]schedule.ShiftFact{}, Associates: map[shared.AssociateId]schedule.AssociateFact{}}
	for _, st := range seats {
		assignTo(t, s, st.who, st.on, st.path)
		facts.Shifts[st.on.Id] = st.on
		facts.Associates[shared.AssociateId(st.who)] = schedule.AssociateFact{HomeSite: "WH1", Qualifications: held(t, st.path)}
	}
	saveSched(t, e, s)
	if publish {
		loaded := int64(s.Version())
		publishedAt(t, s, facts, "2026-12-22T08:00:00Z")
		must(t, e.Schedules.Save(ctx, s, loaded))
	}
	return s
}

func coverageCountsPublishedAndDraft(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	roster(t, e, false, seat{"A1", "PICK", sh}, seat{"A2", "PICK", sh}, seat{"A3", "PACK", sh})
	storePlan(t, e, plan(sh.Id, "PICK", 3, 1))
	evs := refresh(t, e, "WH1", covAt, key)
	got := row(t, e, key)
	if got.Draft != 2 || got.Published != 0 || got.Required != 3 || got.RequiredVersion != 1 || got.Gap != 3 || got.Version != 1 || got.Site != "WH1" {
		t.Fatalf("a draft of two against a plan of three: %+v", got)
	}
	if len(evs) != 1 || evs[0].Gap != 3 || evs[0].Published != 0 || evs[0].Version != 1 || evs[0].Required != 3 || evs[0].RequiredVersion != 1 {
		t.Fatalf("the full gap of a draft roster is announced once: %+v", evs)
	}
}

func coverageUnchanged(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	storePlan(t, e, plan(sh.Id, "PICK", 2, 1))
	refresh(t, e, "WH1", covAt, key)
	later := covAt.Add(time.Hour)
	if evs := refresh(t, e, "WH1", later, key); len(evs) != 0 {
		t.Fatalf("an unchanged recompute raised %+v", evs)
	}
	if got := row(t, e, key); got.Version != 1 || !got.UpdatedAt.Equal(covAt) {
		t.Fatalf("an unchanged recompute moved the row: %+v", got)
	}
}

// The gap walks 3 (open), 1 (published two), 0 (the plan shrinks: closing), 2 (the plan grows: reopens).
func coverageGapEvents(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	storePlan(t, e, plan(sh.Id, "PICK", 3, 1))
	expectOneGap(t, "open", refresh(t, e, "WH1", covAt, key), 3, 1)
	roster(t, e, true, seat{"A1", "PICK", sh}, seat{"A2", "PICK", sh})
	evs := refresh(t, e, "WH1", covAt.Add(time.Minute), key)
	expectOneGap(t, "published two", evs, 1, 2)
	if got := row(t, e, key); got.Published != 2 || got.Draft != 0 || evs[0].Published != 2 {
		t.Fatalf("heads of the published roster: %+v", got)
	}
	storePlan(t, e, plan(sh.Id, "PICK", 2, 2))
	evs = refresh(t, e, "WH1", covAt.Add(2*time.Minute), key)
	expectOneGap(t, "closing", evs, 0, 3)
	if evs[0].Required != 2 || evs[0].RequiredVersion != 2 {
		t.Fatalf("closing carries the plan it was computed from: %+v", evs[0])
	}
	storePlan(t, e, plan(sh.Id, "PICK", 4, 3))
	expectOneGap(t, "reopens", refresh(t, e, "WH1", covAt.Add(3*time.Minute), key), 2, 4)
}

// expectOneGap fails unless evs is exactly one event with the gap and the row version.
func expectOneGap(t *testing.T, step string, evs []coverage.CoverageGapDetected, gap int, version shared.Version) {
	t.Helper()
	if len(evs) != 1 || evs[0].Gap != gap || evs[0].Version != version {
		t.Fatalf("%s: want one event of gap %d at version %d, got %+v", step, gap, version, evs)
	}
}

func coverageOnlyThePathAndShift(t *testing.T, e Env) {
	one := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	two := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	roster(t, e, true, seat{"A1", "PICK", one}, seat{"A2", "Pick", one}, seat{"A3", "PICK", two}, seat{"A4", "", one}, seat{"A5", "Pick", one})
	storePlan(t, e, plan(one.Id, "PICK", 3, 1))
	refresh(t, e, "WH1", covAt, coverage.Key{Shift: one.Id, Path: "PICK"}, coverage.Key{Shift: one.Id, Path: "Pick"})
	if got := row(t, e, coverage.Key{Shift: one.Id, Path: "PICK"}); got.Published != 1 || got.Gap != 2 {
		t.Fatalf("the path is compared byte for byte, on its own shift: %+v", got)
	}
	if got := row(t, e, coverage.Key{Shift: one.Id, Path: "Pick"}); got.Published != 2 || got.Required != 0 || got.Gap != 0 {
		t.Fatalf("a path of another case has its own row, its own count and no plan: %+v", got)
	}
}

func coverageUnknownShiftAndMismatch(t *testing.T, e Env) {
	ghost := id(77)
	storePlan(t, e, plan(ghost, "PICK", 2, 1))
	if evs := refresh(t, e, "WH1", covAt, coverage.Key{Shift: ghost, Path: "PICK"}); len(evs) != 1 || evs[0].Gap != 2 {
		t.Fatalf("a plan whose shift is not here still has a row: %+v", evs)
	}
	if got := row(t, e, coverage.Key{Shift: ghost, Path: "PICK"}); got.SiteMismatch || got.Published != 0 || got.Draft != 0 {
		t.Fatalf("unknown shift row: %+v", got)
	}
	other := seedShift(t, e, 2, "WH2", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	mismatched := plan(other.Id, "PICK", 2, 1)
	mismatched.Key.ShiftId = "SHIFT-PM"
	storePlan(t, e, mismatched)
	if evs := refresh(t, e, "WH1", covAt, coverage.Key{Shift: other.Id, Path: "PICK"}); len(evs) != 0 {
		t.Fatalf("a plan of another site than its shift raises nothing: %+v", evs)
	}
	if got := row(t, e, coverage.Key{Shift: other.Id, Path: "PICK"}); !got.SiteMismatch || got.Gap != 2 || got.Site != "WH1" || got.Version != 1 {
		t.Fatalf("mismatch row: %+v", got)
	}
}

// A plan that names another shift in a later version leaves its old row without a requirement.
func coverageRepointedPlan(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	b := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	storePlan(t, e, plan(a.Id, "PICK", 3, 1))
	refresh(t, e, "WH1", covAt, coverage.Key{Shift: a.Id, Path: "PICK"})
	storePlan(t, e, plan(b.Id, "PICK", 3, 2))
	evs := refresh(t, e, "WH1", covAt.Add(time.Minute), coverage.Key{Shift: a.Id, Path: "PICK"}, coverage.Key{Shift: b.Id, Path: "PICK"})
	if len(evs) != 2 || evs[0].ScheduledShiftId != a.Id || evs[0].Gap != 0 || evs[1].ScheduledShiftId != b.Id || evs[1].Gap != 3 {
		t.Fatalf("the old row closes and the new one opens, in key order: %+v", evs)
	}
	if got := row(t, e, coverage.Key{Shift: a.Id, Path: "PICK"}); got.Required != 0 || got.RequiredVersion != 0 || got.Version != 2 {
		t.Fatalf("old row = %+v", got)
	}
}

func coverageEventsInKeyOrder(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	b := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	for i, k := range []coverage.Key{{Shift: b.Id, Path: "PICK"}, {Shift: a.Id, Path: "PICK"}, {Shift: a.Id, Path: "PACK"}} {
		storePlan(t, e, coverage.Requirement{
			Key:          coverage.PlanKey{Site: "WH1", ShiftId: "S" + string(rune('A'+i)), Path: k.Path},
			PlannedHeads: 1, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: k.Shift, Version: 1,
		})
	}
	evs := refresh(t, e, "WH1", covAt, coverage.Key{Shift: b.Id, Path: "PICK"}, coverage.Key{Shift: a.Id, Path: "PICK"}, coverage.Key{Shift: a.Id, Path: "PACK"}, coverage.Key{Shift: a.Id, Path: "PICK"})
	if len(evs) != 3 || evs[0].Path != "PACK" || evs[1].Path != "PICK" || evs[1].ScheduledShiftId != a.Id || evs[2].ScheduledShiftId != b.Id {
		t.Fatalf("events are in the byte order of the keys, one per key: %+v", evs)
	}
}

// Two plans that name one shift and path (the planner's own shift keys differ): the plan with the smallest key in
// byte order is the one the row counts, whichever was stored first.
func coveragePlansSharingAShift(t *testing.T, e Env) {
	shift := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	late, early := plan(shift.Id, "PICK", 9, 1), plan(shift.Id, "PICK", 4, 1)
	late.Key.ShiftId, early.Key.ShiftId = "SHIFT-B", "SHIFT-A"
	storePlan(t, e, late)
	storePlan(t, e, early)
	refresh(t, e, "WH1", covAt, coverage.Key{Shift: shift.Id, Path: "PICK"})
	if got := row(t, e, coverage.Key{Shift: shift.Id, Path: "PICK"}); got.Required != 4 {
		t.Fatalf("the row counts the plan of the smallest key, SHIFT-A with 4 heads: %+v", got)
	}
}
