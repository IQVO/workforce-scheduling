package events_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// evaluations drives a real coverage row through a plan of 15 heads against a published roster of 0, 12 and 15 heads and
// returns the evaluations it raised, in order: each is the first computation of its figures, the last is a fully covered key.
func evaluations(t *testing.T) []coverage.CoverageEvaluated {
	t.Helper()
	shift, err := shared.NewScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")
	check(t, err)
	key := coverage.Key{Shift: shift, Path: "PICK"}
	need := &coverage.Need{Site: "WH1", Heads: 15, Version: 3}
	opened := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var out []coverage.CoverageEvaluated
	var row *coverage.Row
	for i, published := range []int{0, 12, 15} {
		at := opened.Add(time.Duration(i) * time.Hour).Add(-time.Hour)
		next, _, _, evaluate := coverage.Recompute(row, key, "WH1", coverage.Measure{Need: need, Published: published, ShiftSite: "WH1"}, at)
		if evaluate {
			out = append(out, next.Evaluation(at))
		}
		row = &next
	}
	return out
}

// The evaluations, encoded from a real row, are the golden envelopes: the same topic, key and subject as the gap event of the
// row (so the two stay in order), the type with the coverage entity, the attributes and the data.
func TestCoverageEvaluatedEnvelopeGoldenFiles(t *testing.T) {
	evs := evaluations(t)
	if len(evs) != 3 {
		t.Fatalf("the fixture evaluated %d times: %v", len(evs), evs)
	}
	for i, name := range map[int]string{1: "coverage_evaluated_partial", 2: "coverage_evaluated_covered"} {
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), evs[i])
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != coverageSubject || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.coverage.CoverageEvaluated"; m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
		})
	}
}

func TestTheEvaluationOfAFullyCoveredKeyCountsEveryRequiredHeadAndNoGap(t *testing.T) {
	ev := evaluations(t)[2]
	if ev.Required != 15 || ev.Scheduled != 15 || ev.Counted != 15 || ev.Version < 1 {
		t.Fatalf("%+v", ev)
	}
}

func TestAnEvaluationOfAnInvalidKeyIsRefused(t *testing.T) {
	ok := evaluations(t)[0]
	for name, mutate := range map[string]func(*coverage.CoverageEvaluated){
		"no site":               func(e *coverage.CoverageEvaluated) { e.Site = "" },
		"a shift that is no id": func(e *coverage.CoverageEvaluated) { e.ScheduledShiftId = "nope" },
		"no path":               func(e *coverage.CoverageEvaluated) { e.Path = "" },
	} {
		ev := ok
		mutate(&ev)
		if _, err := fixedEncoder().Encode(context.Background(), ev); err == nil {
			t.Errorf("%s: the event was encoded", name)
		}
	}
}
