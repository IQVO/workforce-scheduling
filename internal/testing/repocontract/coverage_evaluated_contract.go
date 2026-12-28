package repocontract

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// evaluated filters the evaluations out of what a recompute raised.
func evaluated(evs []coverage.Event) []coverage.CoverageEvaluated {
	var out []coverage.CoverageEvaluated
	for _, ev := range evs {
		if v, ok := ev.(coverage.CoverageEvaluated); ok {
			out = append(out, v)
		}
	}
	return out
}

// expectEvaluation fails unless evs holds exactly one evaluation with the heads and the version of the row.
func expectEvaluation(t *testing.T, step string, evs []coverage.Event, required, scheduled, counted int, version int64) {
	t.Helper()
	got := evaluated(evs)
	if len(got) != 1 || got[0].Required != required || got[0].Scheduled != scheduled || got[0].Counted != counted || int64(got[0].Version) != version {
		t.Fatalf("%s: want one evaluation of %d required, %d scheduled, %d counted at version %d, got %+v", step, required, scheduled, counted, version, evs)
	}
}

// The evaluation walks a key from its first computation: the plan alone (no roster), a roster that covers it fully (no gap
// event, an evaluation), a recompute that changes nothing (no event at all), a draft roster (the row moves, nobody is told),
// a roster beyond the plan (the surplus is news) and a plan that shrinks.
func coverageEvaluatedFollowsTheRule(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	storePlan(t, e, plan(sh.Id, "PICK", 2, 1))
	expectEvaluation(t, "the first computation", refreshAll(t, e, "WH1", covAt, key), 2, 0, 0, 1)

	roster(t, e, true, seat{"A1", "PICK", sh}, seat{"A2", "PICK", sh})
	all := refreshAll(t, e, "WH1", covAt.Add(time.Minute), key)
	expectEvaluation(t, "a roster that covers the plan fully", all, 2, 2, 2, 2)
	if len(all) != 2 || all[0].EventName() != "CoverageEvaluated" || all[1].EventName() != "CoverageGapDetected" {
		t.Fatalf("the evaluation comes first, then the gap that closed: %+v", all)
	}

	if evs := refreshAll(t, e, "WH1", covAt.Add(2*time.Minute), key); len(evs) != 0 {
		t.Fatalf("a recompute of nothing new raised %+v", evs)
	}
	if got := row(t, e, key); got.Version != 2 || !got.UpdatedAt.Equal(covAt.Add(time.Minute)) {
		t.Fatalf("the idempotent recompute moved the row: %+v", got)
	}

	storePlan(t, e, plan(sh.Id, "PICK", 2, 2)) // a newer version of the same heads: the row moves, the heads do not
	if evs := refreshAll(t, e, "WH1", covAt.Add(3*time.Minute), key); len(evs) != 0 {
		t.Fatalf("a plan of the same heads raised %+v", evs)
	}
	storePlan(t, e, plan(sh.Id, "PICK", 1, 3))
	expectEvaluation(t, "the plan shrinks and the surplus is news", refreshAll(t, e, "WH1", covAt.Add(4*time.Minute), key), 1, 2, 1, 4)
}

// A draft roster moves the row and tells nobody; a key with nothing required and nothing scheduled says nothing.
func coverageEvaluatedIgnoresDraftsAndEmptyKeys(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	roster(t, e, false, seat{"A1", "PICK", sh})
	if evs := refreshAll(t, e, "WH1", covAt, key); len(evs) != 0 {
		t.Fatalf("a draft roster of a key with no plan raised %+v", evs)
	}
	if got := row(t, e, key); got.Draft != 1 || got.EvaluatedRequired != 0 || got.EvaluatedPublished != 0 {
		t.Fatalf("the row of a draft: %+v", got)
	}
}

// A plan of another site than the shift is kept and never evaluated, as it is never announced as a gap.
func coverageEvaluatedSkipsAMismatch(t *testing.T, e Env) {
	other := seedShift(t, e, 2, "WH2", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	mismatched := plan(other.Id, "PICK", 2, 1)
	mismatched.Key.ShiftId = "SHIFT-PM"
	storePlan(t, e, mismatched)
	if evs := refreshAll(t, e, "WH1", covAt, coverage.Key{Shift: other.Id, Path: "PICK"}); len(evs) != 0 {
		t.Fatalf("a plan of another site raised %+v", evs)
	}
}
