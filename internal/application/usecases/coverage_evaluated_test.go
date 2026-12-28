package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

func (e *senv) evaluations() []coverage.CoverageEvaluated {
	var out []coverage.CoverageEvaluated
	for _, ev := range e.store.Appended() {
		if v, ok := ev.(coverage.CoverageEvaluated); ok {
			out = append(out, v)
		}
	}
	return out
}

// The first computation of a key is announced with the evaluation before the gap, both from the same unit of work as the row;
// a plan of the same heads under a newer version, and a redelivery, announce nothing more.
func TestAFirstPlanIsEvaluatedBeforeItsGapAndANewVersionOfTheSameHeadsIsNot(t *testing.T) {
	e, sh := ready(t)
	before := len(e.store.EventNames())
	e.mustRecord("e1", planFor(sh["mon"], "PICK", 4, 1))
	names := e.store.EventNames()[before:]
	if len(names) != 2 || names[0] != "CoverageEvaluated" || names[1] != "CoverageGapDetected" {
		t.Fatalf("events = %v", names)
	}
	if got := e.evaluations(); len(got) != 1 || got[0].Required != 4 || got[0].Scheduled != 0 || got[0].Counted != 0 || got[0].Version != 1 {
		t.Fatalf("evaluations = %+v", got)
	}
	e.mustRecord("e2", planFor(sh["mon"], "PICK", 4, 2))
	if _, err := e.record("e2", planFor(sh["mon"], "PICK", 4, 2)); err != nil {
		t.Fatal(err)
	}
	if len(e.evaluations()) != 1 {
		t.Fatalf("a plan of the same heads and a redelivery announced %d evaluations", len(e.evaluations()))
	}
	e.mustRecord("e3", planFor(sh["mon"], "PICK", 6, 3))
	if got := e.evaluations(); len(got) != 2 || got[1].Required != 6 || got[1].Version != 3 {
		t.Fatalf("a plan of other heads: %+v", got)
	}
}

// A fully covered key is announced, which the gap event alone never could: published heads that meet the plan on its first
// computation raise an evaluation and no gap.
func TestAFullyCoveredKeyIsEvaluatedAndHasNoGapEvent(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.mustAssignPath(ref, "A1", sh["mon"], "PICK")
	e.mustAssignPath(ref, "A2", sh["mon"], "PICK")
	e.mustPublish(ref)
	e.mustRecord("e1", planFor(sh["mon"], "PICK", 2, 1))
	got := e.evaluations()
	if len(got) == 0 || got[len(got)-1].Required != 2 || got[len(got)-1].Scheduled != 2 || got[len(got)-1].Counted != 2 {
		t.Fatalf("evaluations = %+v", got)
	}
	if n := len(e.gapEvents()); n != 0 {
		t.Fatalf("a covered key raised %d gap events", n)
	}
}

// When the outbox refuses the events, the plan, the claim and the row are all rolled back: the redelivery is applied from scratch.
func TestAnOutboxThatRefusesTheEvaluationLeavesNoRowAndNoClaim(t *testing.T) {
	e, sh := ready(t)
	rec := e.recorder()
	rec.Events = brokenSink{}
	before := e.coverageFingerprint() + e.fingerprint()
	if _, err := rec.Execute(context.Background(), "e1", planFor(sh["mon"], "PICK", 3, 1)); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	if e.coverageFingerprint()+e.fingerprint() != before {
		t.Fatal("a refused outbox left the row, the plan or the claim behind")
	}
	if out, err := e.recorder().Execute(context.Background(), "e1", planFor(sh["mon"], "PICK", 3, 1)); err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("the redelivery must apply: %q %v", out, err)
	}
	if len(e.evaluations()) != 1 {
		t.Fatalf("evaluations = %d", len(e.evaluations()))
	}
}
