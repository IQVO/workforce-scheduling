package coverage_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// TestPropGapEventsFollowTheModel drives a row through a random walk of required and published heads and checks it
// against a model written the other way round: an event is due exactly when the gap differs from the last gap
// announced (nothing announced counts as a gap of zero), the versions of the events strictly increase, and two
// events in a row never carry one gap value.
func TestPropGapEventsFollowTheModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var row *coverage.Row
		announced := 0
		var lastVersion int64
		at := t0
		steps := rapid.IntRange(1, 40).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			at = at.Add(time.Second)
			required, published := rapid.IntRange(0, 6).Draw(t, "required"), rapid.IntRange(0, 8).Draw(t, "published")
			next, _, raise, _ := coverage.Recompute(row, keyA, "WH1", coverage.Measure{Need: need(required, int64(i+1)), Published: published}, at)
			gap := max(0, required-published)
			if next.Gap != gap {
				t.Fatalf("gap %d, want %d", next.Gap, gap)
			}
			if want := gap != announced; raise != want {
				t.Fatalf("step %d: raise=%v, want %v (gap %d, last announced %d)", i, raise, want, gap, announced)
			}
			if raise {
				if next.Version <= lastVersion {
					t.Fatalf("event version %d does not exceed %d", next.Version, lastVersion)
				}
				lastVersion, announced = next.Version, gap
			}
			row = &next
		}
	})
}
