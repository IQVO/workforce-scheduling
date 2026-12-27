package coverage_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

func measure(required int, version int64, published, draft int) coverage.Measure {
	return coverage.Measure{Need: need(required, version), Published: published, Draft: draft, ShiftSite: "WH1"}
}

// A first computation is evaluated whatever it says, a fully covered key and a key with no plan included: that is what lets
// a consumer know a key that never had a gap.
func TestEvaluation_AFirstComputationIsAnnouncedWhateverItSays(t *testing.T) {
	for name, m := range map[string]coverage.Measure{
		"fully covered":  measure(5, 3, 5, 0),
		"over covered":   measure(2, 1, 4, 0),
		"a gap":          measure(5, 3, 2, 1),
		"no plan at all": {Published: 3, ShiftSite: "WH1"},
		"a plan of 0":    measure(0, 1, 2, 0),
	} {
		row, _, _, evaluate := coverage.Recompute(nil, keyA, "WH1", m, t0)
		if !evaluate || row.EvaluatedRequired != row.Required || row.EvaluatedPublished != row.Published {
			t.Errorf("%s: evaluate=%v row=%+v", name, evaluate, row)
		}
	}
}

// A key that requires nothing and has nothing scheduled (a draft roster made the row) tells a consumer nothing it does not hold.
func TestEvaluation_AKeyOfNothingAndNothingIsNotNews(t *testing.T) {
	row, _, _, evaluate := coverage.Recompute(nil, keyA, "WH1", measure(0, 1, 0, 2), t0)
	if evaluate || row.EvaluatedRequired != 0 || row.EvaluatedPublished != 0 {
		t.Fatalf("evaluate=%v %+v", evaluate, row)
	}
	row, _, _, evaluate = coverage.Recompute(nil, keyA, "WH1", coverage.Measure{ShiftSite: "WH1"}, t0)
	if evaluate {
		t.Fatalf("a row of nothing: %+v", row)
	}
	// and when it goes back to nothing after it said something, that is announced
	said, _, _, _ := coverage.Recompute(nil, keyA, "WH1", measure(3, 1, 1, 0), t0)
	back, _, _, evaluate := coverage.Recompute(&said, keyA, "WH1", measure(0, 1, 0, 0), t0.Add(time.Minute))
	if !evaluate || back.EvaluatedRequired != 0 || back.EvaluatedPublished != 0 {
		t.Fatalf("a return to 0 and 0 is a change: %v %+v", evaluate, back)
	}
}

func TestEvaluation_NothingIsAnnouncedWhenNothingChanged(t *testing.T) {
	first, _, _, _ := coverage.Recompute(nil, keyA, "WH1", measure(5, 3, 5, 0), t0)
	again, changed, _, evaluate := coverage.Recompute(&first, keyA, "WH1", measure(5, 3, 5, 0), t0.Add(time.Hour))
	if evaluate || changed || again.Version != first.Version || !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("an idempotent recompute: evaluate=%v changed=%v %+v", evaluate, changed, again)
	}
}

// Only what a report counts is announced: the heads required and the heads scheduled. A draft roster, the plan's version and
// a gap that follows from those two are not news to the evaluation.
func TestEvaluation_OnlyTheRequiredAndTheScheduledHeadsAreNews(t *testing.T) {
	base, _, _, _ := coverage.Recompute(nil, keyA, "WH1", measure(5, 3, 2, 1), t0)
	for name, c := range map[string]struct {
		m        coverage.Measure
		evaluate bool
	}{
		"required rises":          {measure(6, 4, 2, 1), true},
		"required falls":          {measure(4, 4, 2, 1), true},
		"scheduled rises":         {measure(5, 3, 3, 1), true},
		"scheduled falls":         {measure(5, 3, 1, 1), true},
		"only the draft moves":    {measure(5, 3, 2, 2), false},
		"only the plan's version": {measure(5, 4, 2, 1), false},
	} {
		next, changed, _, evaluate := coverage.Recompute(&base, keyA, "WH1", c.m, t0.Add(time.Minute))
		if evaluate != c.evaluate || !changed || next.Version != base.Version+1 {
			t.Errorf("%s: evaluate=%v (want %v) changed=%v version %d", name, evaluate, c.evaluate, changed, next.Version)
		}
	}
}

// A row that was computed before the evaluation existed is announced once, at the version it holds, without a change of its own.
func TestEvaluation_ARowNeverEvaluatedIsAnnouncedWithoutBumpingItsVersion(t *testing.T) {
	old, _, _, _ := coverage.Recompute(nil, keyA, "WH1", measure(5, 3, 5, 0), t0)
	old.EvaluatedRequired, old.EvaluatedPublished = 0, 0
	old.Version = 7
	next, changed, _, evaluate := coverage.Recompute(&old, keyA, "WH1", measure(5, 3, 5, 0), t0.Add(time.Hour))
	if !evaluate || changed || next.Version != 7 || !next.UpdatedAt.Equal(old.UpdatedAt) {
		t.Fatalf("evaluate=%v changed=%v %+v", evaluate, changed, next)
	}
}

func TestEvaluation_APlanOfAnotherSiteIsNeverEvaluatedUntilItAgrees(t *testing.T) {
	row, _, _, evaluate := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(2, 1), ShiftSite: "WH2"}, t0)
	if evaluate || row.EvaluatedRequired != 0 {
		t.Fatalf("a mismatch evaluated: %+v", row)
	}
	fixed, _, _, evaluate := coverage.Recompute(&row, keyA, "WH1", coverage.Measure{Need: need(2, 1), Published: 1, ShiftSite: "WH1"}, t0.Add(time.Minute))
	if !evaluate || fixed.EvaluatedPublished != 1 {
		t.Fatalf("the first agreeing computation is announced: %+v", fixed)
	}
}

func TestEvaluation_TheEventCountsAtMostTheRequiredHeads(t *testing.T) {
	for _, c := range []struct{ required, scheduled, counted int }{{5, 2, 2}, {5, 5, 5}, {2, 4, 2}, {0, 3, 0}} {
		row, _, _, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(c.required, 1), Published: c.scheduled, ShiftSite: "WH1"}, t0)
		if c.required == 0 {
			row, _, _, _ = coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Published: c.scheduled, ShiftSite: "WH1"}, t0)
		}
		ev := row.Evaluation(t0)
		want := coverage.CoverageEvaluated{Site: "WH1", ScheduledShiftId: shiftA, Path: "PICK", Required: c.required, Scheduled: c.scheduled, Counted: c.counted, Version: 1, OccurredAt: t0}
		if ev != want || ev.EventName() != "CoverageEvaluated" {
			t.Errorf("%+v: %+v", c, ev)
		}
	}
}

// Over any sequence of measures: an evaluation is announced exactly when (required, scheduled) differs from the last announced
// (or none was), counted is min(scheduled, required), and the version never falls.
func TestPropEvaluationsFollowTheModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var row *coverage.Row
		var lastReq, lastSched int
		var lastVersion int64
		for i := range rapid.IntRange(1, 30).Draw(t, "steps") {
			required := rapid.IntRange(0, 4).Draw(t, "required")
			published := rapid.IntRange(0, 6).Draw(t, "published")
			draft := rapid.IntRange(0, 3).Draw(t, "draft")
			m := coverage.Measure{Need: need(required, int64(1+required)), Published: published, Draft: draft, ShiftSite: "WH1"}
			next, _, _, evaluate := coverage.Recompute(row, keyA, "WH1", m, t0.Add(time.Duration(i)*time.Minute))
			want := lastReq != required || lastSched != published
			if evaluate != want {
				t.Fatalf("step %d: evaluate=%v want %v (last %d/%d, now %d/%d)", i, evaluate, want, lastReq, lastSched, required, published)
			}
			if evaluate {
				ev := next.Evaluation(t0)
				if ev.Counted != min(published, required) || ev.Required != required || ev.Scheduled != published || int64(ev.Version) != next.Version {
					t.Fatalf("event %+v of %+v", ev, next)
				}
				lastReq, lastSched = required, published
			}
			if next.Version < lastVersion {
				t.Fatalf("version fell %d -> %d", lastVersion, next.Version)
			}
			lastVersion, row = next.Version, &next
		}
	})
}

// A recomputed row raises its evaluation first, then its gap, and nothing when neither is news.
func TestRaised_TheEvaluationThenTheGap(t *testing.T) {
	row, _, _, _ := coverage.Recompute(nil, keyA, "WH1", measure(5, 3, 2, 0), t0)
	for name, c := range map[string]struct {
		evaluate, raise bool
		want            []string
	}{
		"both":     {true, true, []string{"CoverageEvaluated", "CoverageGapDetected"}},
		"only one": {true, false, []string{"CoverageEvaluated"}},
		"the gap":  {false, true, []string{"CoverageGapDetected"}},
		"neither":  {false, false, nil},
	} {
		var got []string
		for _, ev := range coverage.Raised(row, c.evaluate, c.raise, t0) {
			got = append(got, ev.EventName())
		}
		if len(got) != len(c.want) || (len(got) > 0 && (got[0] != c.want[0] || got[len(got)-1] != c.want[len(c.want)-1])) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
