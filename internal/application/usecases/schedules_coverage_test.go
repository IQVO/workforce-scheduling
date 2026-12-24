package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func (e *senv) recorder() *usecases.RecordLabourRequirement {
	s := e.store
	return &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: e.clock, Events: s}
}

// planFor is a labour plan of WH1 for the scheduled shift and the path at the version.
func planFor(shift, path string, heads int, version int64) coverage.Requirement {
	return coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-AM", Path: shared.QualificationName(path)},
		PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(shift), Version: version,
	}
}

func (e *senv) record(id string, r coverage.Requirement) (string, error) {
	return e.recorder().Execute(context.Background(), id, r)
}

func (e *senv) coverageOf(shift, path string) coverage.Row {
	e.t.Helper()
	row, err := e.store.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path)})
	must(e.t, err)
	return row.Row
}

func (e *senv) gapEvents() []coverage.CoverageGapDetected {
	var out []coverage.CoverageGapDetected
	for _, ev := range e.store.Appended() {
		if g, ok := ev.(coverage.CoverageGapDetected); ok {
			out = append(out, g)
		}
	}
	return out
}

func TestAPlanWithNoRosterIsAFullGapAnnouncedOnce(t *testing.T) {
	e, sh := ready(t)
	out, err := e.record("evt-1", planFor(sh["mon"], "PICK", 4, 1))
	must(t, err)
	if out != usecases.OutcomeApplied {
		t.Fatalf("outcome = %q", out)
	}
	evs := e.gapEvents()
	if len(evs) != 1 || evs[0].Gap != 4 || evs[0].Required != 4 || evs[0].Published != 0 || evs[0].Version != 1 || evs[0].Site != "WH1" || !evs[0].OccurredAt.Equal(t0) {
		t.Fatalf("events = %+v", evs)
	}
	// a plan of the same heads at a higher version moves the row and not the gap
	if _, err := e.record("evt-2", planFor(sh["mon"], "PICK", 4, 2)); err != nil {
		t.Fatal(err)
	}
	if got := e.gapEvents(); len(got) != 1 {
		t.Fatalf("an unchanged gap was announced again: %+v", got)
	}
	if row := e.coverageOf(sh["mon"], "PICK"); row.Version != 2 || row.RequiredVersion != 2 {
		t.Fatalf("row = %+v", row)
	}
}

func TestADraftIsSilentAndAPublishedRosterClosesTheGap(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	_, err := e.record("evt-1", planFor(sh["mon"], "PICK", 2, 1))
	must(t, err)
	if _, err := e.assign(ref, "A1", sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.assign(ref, "A2", sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if row := e.coverageOf(sh["mon"], "PICK"); row.Draft != 2 || row.Published != 0 || row.Gap != 2 {
		t.Fatalf("a draft roster: %+v", row)
	}
	if n := len(e.gapEvents()); n != 1 {
		t.Fatalf("a draft raised events: %d", n)
	}
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	row := e.coverageOf(sh["mon"], "PICK")
	if row.Draft != 0 || row.Published != 2 || row.Gap != 0 {
		t.Fatalf("a published roster: %+v", row)
	}
	evs := e.gapEvents()
	if len(evs) != 2 || evs[1].Gap != 0 || evs[1].Published != 2 || int64(evs[1].Version) != row.Version {
		t.Fatalf("the closing was not announced once at the row's version: %+v", evs)
	}
}

func TestAnAmendmentReopensTheGapAndAnotherClosesItAgain(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.mustRecord("evt-1", planFor(sh["mon"], "PICK", 2, 1))
	e.mustAssignPath(ref, "A1", sh["mon"], "PICK")
	e.mustAssignPath(ref, "A2", sh["mon"], "PICK")
	e.mustPublish(ref)
	if _, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: sh["mon"]}); err != nil {
		t.Fatal(err)
	}
	if row := e.coverageOf(sh["mon"], "PICK"); row.Published != 1 || row.Gap != 1 {
		t.Fatalf("after the removal: %+v", row)
	}
	e.mustAssignPath(ref, "A2", sh["mon"], "PICK")
	gaps := []int{}
	for _, ev := range e.gapEvents() {
		gaps = append(gaps, ev.Gap)
	}
	if !slices.Equal(gaps, []int{2, 0, 1, 0}) {
		t.Fatalf("gaps announced = %v, want [2 0 1 0]: open, closed by the publication, reopened, closed", gaps)
	}
}

func TestAnAssignmentWithoutAPathOrOfAnotherPathFeedsNoRow(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"]) // no intended path
	if _, err := e.store.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(sh["mon"]), Path: "PICK"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a roster with no path made a row: %v", err)
	}
	rows, err := e.store.CoverageReader().List(context.Background(), listAll())
	must(t, err)
	if len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestARefusedPublicationRecomputesAndRaisesNothing(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.mustRecord("evt-1", planFor(sh["mon"], "PICK", 1, 1))
	e.mustAssignPath(ref, "A1", sh["mon"], "PICK")
	if _, err := e.cal.CancelShift(context.Background(), sh["mon"], "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	before := e.fingerprint() + e.coverageFingerprint()
	if _, err := e.publish(ref); err == nil {
		t.Fatal("the roster has a cancelled shift: it must be refused")
	}
	if e.fingerprint()+e.coverageFingerprint() != before {
		t.Fatal("a refused publication changed the schedule, the coverage or the events")
	}
}

func TestAFailingProjectorRollsTheWholeCommandBack(t *testing.T) {
	var fail failingProjector
	e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) { fail.CoverageProjector = d.Coverage; d.Coverage = &fail })
	e.person("A1", "WH1")
	e.policy(func(*usecases.SetWorkRulesCmd) {})
	e.open(ref)
	sh := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00")
	e.qualify("A1", "PICK", "2026-01-01", "")
	before := e.fingerprint() + e.coverageFingerprint()
	fail.err = errBoom
	if _, err := e.assign(ref, "A1", sh, "PICK"); !errors.Is(err, errBoom) {
		t.Fatalf("assign = %v, want the projector's error", err)
	}
	if e.fingerprint()+e.coverageFingerprint() != before {
		t.Fatal("a failed recompute left the assignment behind")
	}
	fail.err = nil
	if _, err := e.assign(ref, "A1", sh, "PICK"); err != nil {
		t.Fatalf("the retry: %v", err)
	}
}

type failingProjector struct {
	ports.CoverageProjector
	err error
}

func (f *failingProjector) Refresh(ctx context.Context, targets []coverage.Target, at time.Time) ([]coverage.CoverageGapDetected, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.CoverageProjector.Refresh(ctx, targets, at)
}

func (e *senv) coverageFingerprint() string {
	rows, err := e.store.CoverageReader().List(context.Background(), listAll())
	must(e.t, err)
	return stringify(rows)
}

func (e *senv) mustRecord(id string, r coverage.Requirement) {
	e.t.Helper()
	_, err := e.record(id, r)
	must(e.t, err)
}

func (e *senv) mustPublish(r usecases.ScheduleRef) {
	e.t.Helper()
	_, err := e.publish(r)
	must(e.t, err)
}

func (e *senv) mustAssignPath(r usecases.ScheduleRef, who, shift, path string) {
	e.t.Helper()
	_, err := e.assign(r, who, shift, path)
	must(e.t, err)
}

func listAll() repository.CoverageFilter { return repository.CoverageFilter{Limit: 10000} }

func stringify(rows []repository.CoverageEntry) string { return fmt.Sprintf("%+v", rows) }

// refusingSave is a plan copy whose store guard refuses the write after the caller's own check passed: another writer
// committed a higher version first.
type refusingSave struct{ ports.RequirementCopy }

func (refusingSave) Save(context.Context, coverage.Requirement, time.Time) (bool, error) {
	return false, nil
}

// A save the store refuses is a stale message: nothing is recomputed and nothing is raised.
func TestAStoreThatRefusesTheSaveIsStaleAndRaisesNothing(t *testing.T) {
	e, sh := ready(t)
	rec := e.recorder()
	rec.Requirements = refusingSave{rec.Requirements}
	out, err := rec.Execute(context.Background(), "evt-1", planFor(sh["mon"], "PICK", 3, 1))
	if err != nil || out != usecases.OutcomeStale {
		t.Fatalf("outcome = %q, %v; want %q", out, err, usecases.OutcomeStale)
	}
	if n := len(e.gapEvents()); n != 0 {
		t.Fatalf("a refused save raised %d events", n)
	}
}
