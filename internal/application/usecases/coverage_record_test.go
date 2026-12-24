package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// legacyPlan is a plan of its own shift id that names no scheduled shift.
func legacyPlan(path string, heads int, version int64) coverage.Requirement {
	r := planFor("", path, heads, version)
	r.Key.ShiftId = "LEGACY"
	return r
}

func TestRecordOutcomes(t *testing.T) {
	e, sh := ready(t)
	steps := []struct {
		name   string
		id     string
		plan   coverage.Requirement
		want   string
		stored int
	}{
		{"first plan", "e1", planFor(sh["mon"], "PICK", 3, 2), usecases.OutcomeApplied, 3},
		{"the same id again", "e1", planFor(sh["mon"], "PICK", 9, 5), usecases.OutcomeDuplicate, 3},
		{"an equal version under a new id", "e2", planFor(sh["mon"], "PICK", 9, 2), usecases.OutcomeStale, 3},
		{"a lower version", "e3", planFor(sh["mon"], "PICK", 9, 1), usecases.OutcomeStale, 3},
		{"a higher version", "e4", planFor(sh["mon"], "PICK", 5, 4), usecases.OutcomeApplied, 5},
		{"out of order: a lower one after", "e5", planFor(sh["mon"], "PICK", 1, 3), usecases.OutcomeStale, 5},
		{"a legacy plan names no shift", "e6", legacyPlan("PICK", 2, 1), usecases.OutcomeUnmatched, 5},
	}
	for _, s := range steps {
		got, err := e.record(s.id, s.plan)
		if err != nil || got != s.want {
			t.Fatalf("%s: outcome %q err %v, want %q", s.name, got, err, s.want)
		}
		if row := e.coverageOf(sh["mon"], "PICK"); row.Required != s.stored {
			t.Fatalf("%s: required %d, want %d", s.name, row.Required, s.stored)
		}
	}
	if n := len(e.gapEvents()); n != 2 {
		t.Fatalf("gap events = %d: the first plan and the higher one, never the stale ones", n)
	}
}

func TestRecordRefusesWhatBreaksTheContractBeforeClaimingAnything(t *testing.T) {
	e, sh := ready(t)
	bad := planFor(sh["mon"], "PICK", -1, 1)
	if _, err := e.record("e1", bad); !errors.Is(err, coverage.ErrInvalidRequirement) {
		t.Fatalf("err = %v", err)
	}
	if out, err := e.record("e1", planFor(sh["mon"], "PICK", 1, 1)); err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("the refused message must not have claimed its id: %q %v", out, err)
	}
	if _, err := e.record("", planFor(sh["mon"], "PICK", 1, 2)); err == nil {
		t.Fatal("a message without an id was accepted")
	}
}

func TestARepointedPlanClosesTheRowItLeft(t *testing.T) {
	e, sh := ready(t)
	e.mustRecord("e1", planFor(sh["mon"], "PICK", 3, 1))
	e.mustRecord("e2", planFor(sh["tue"], "PICK", 2, 2))
	if row := e.coverageOf(sh["mon"], "PICK"); row.Required != 0 || row.Gap != 0 || row.RequiredVersion != 0 {
		t.Fatalf("the shift the plan left: %+v", row)
	}
	if row := e.coverageOf(sh["tue"], "PICK"); row.Required != 2 || row.Gap != 2 {
		t.Fatalf("the shift the plan names now: %+v", row)
	}
	gaps := []int{}
	for _, ev := range e.gapEvents() {
		gaps = append(gaps, ev.Gap)
	}
	if len(gaps) != 3 || gaps[0] != 3 || gaps[1] != 0 || gaps[2] != 2 {
		t.Fatalf("gaps = %v, want 3 then the closing of the old row and the opening of the new one", gaps)
	}
}

func TestAPlanAndItsRowCommitOrRollBackTogether(t *testing.T) {
	e, sh := ready(t)
	var fail failingProjector
	rec := e.recorder()
	fail.CoverageProjector = rec.Coverage
	rec.Coverage = &fail
	fail.err = errBoom
	before := e.coverageFingerprint() + e.fingerprint()
	if _, err := rec.Execute(context.Background(), "e1", planFor(sh["mon"], "PICK", 3, 1)); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	if e.coverageFingerprint()+e.fingerprint() != before {
		t.Fatal("a failed recompute left the plan or its event behind")
	}
	fail.err = nil
	if out, err := rec.Execute(context.Background(), "e1", planFor(sh["mon"], "PICK", 3, 1)); err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("the redelivery of the rolled-back message must apply: %q %v", out, err)
	}
}

func TestTheStoresFailuresAreReturnedAndNeverSwallowed(t *testing.T) {
	e, sh := ready(t)
	for name, mutate := range map[string]func(*usecases.RecordLabourRequirement){
		"the claim": func(r *usecases.RecordLabourRequirement) { r.Consumed = brokenClaims{} },
		"the lookup": func(r *usecases.RecordLabourRequirement) {
			r.Requirements = brokenRequirements{e.store.Requirements(), true, false}
		},
		"the save": func(r *usecases.RecordLabourRequirement) {
			r.Requirements = brokenRequirements{e.store.Requirements(), false, true}
		},
		"the events": func(r *usecases.RecordLabourRequirement) { r.Events = brokenSink{} },
	} {
		rec := e.recorder()
		mutate(rec)
		if _, err := rec.Execute(context.Background(), "e-"+name, planFor(sh["mon"], "PICK", 3, 1)); !errors.Is(err, errBoom) {
			t.Errorf("%s: err = %v, want the store's", name, err)
		}
	}
	if len(e.gapEvents()) != 0 {
		t.Fatal("a failed apply left events")
	}
}

type brokenClaims struct{}

func (brokenClaims) Claim(context.Context, string, string) (bool, error) { return false, errBoom }

type brokenRequirements struct {
	ports.RequirementCopy
	failFind, failSave bool
}

func (b brokenRequirements) GetForUpdate(ctx context.Context, k coverage.PlanKey) (coverage.Requirement, bool, error) {
	if b.failFind {
		return coverage.Requirement{}, false, errBoom
	}
	return b.RequirementCopy.GetForUpdate(ctx, k)
}

func (b brokenRequirements) Save(ctx context.Context, r coverage.Requirement, at time.Time) (bool, error) {
	if b.failSave {
		return false, errBoom
	}
	return b.RequirementCopy.Save(ctx, r, at)
}

type brokenSink struct{}

func (brokenSink) Append(context.Context, ...calendar.Event) error { return errBoom }

func TestARequirementNamesItsSiteAndTheShiftsSiteMayDiffer(t *testing.T) {
	e, sh := ready(t)
	r := planFor(sh["other-site"], "PICK", 2, 1) // the shift is of WH2, the plan of WH1
	e.mustRecord("e1", r)
	row := e.coverageOf(sh["other-site"], "PICK")
	if !row.SiteMismatch || row.Site != shared.SiteCode("WH1") {
		t.Fatalf("row = %+v", row)
	}
	if len(e.gapEvents()) != 0 {
		t.Fatal("a mismatched plan was announced")
	}
}
