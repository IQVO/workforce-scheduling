package adherence_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// A start after the window end (it belongs to no window) comes between a start and its end and unpairs the end: ended_at
// goes from 16:10 to nothing while the status (on_time) and the minutes (0) stay, and the row must still be written.
func TestAnEndThatIsUnpairedIsWrittenWhenNothingElseMoves(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	first := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Events: []adherence.Attendance{start(at(0)), end(t0End.Add(10 * time.Minute))}}, t0.Add(-time.Hour))
	first = one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{first.Row},
		Events: []adherence.Attendance{start(at(0)), end(t0End.Add(10 * time.Minute))}}, t0End.Add(time.Hour))
	if first.Row.EndedAt == nil || first.Row.Status != adherence.OnTime {
		t.Fatalf("setup: %+v", first.Row)
	}
	second := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{first.Row},
		Events: []adherence.Attendance{start(at(0)), start(t0End.Add(5 * time.Minute)), end(t0End.Add(10 * time.Minute))}}, t0End.Add(time.Hour))
	if second.Row.EndedAt != nil {
		t.Fatalf("setup: the end is still matched: %+v", second.Row)
	}
	if !second.Changed || second.Row.Version != first.Row.Version+1 {
		t.Fatalf("ended_at went from %v to nil but the row is Changed=%v at version %d", first.Row.EndedAt, second.Changed, second.Row.Version)
	}
}

// A window the calendar cancelled must not take a start from the live window next to it.
func TestACancelledWindowDoesNotStealAStart(t *testing.T) {
	cancelled := asg(shiftA, ann, t0, t0.Add(4*time.Hour))
	cancelled.ShiftCancel = true
	live := asg(shiftB, ann, t0.Add(4*time.Hour), t0.Add(8*time.Hour))
	pending := adherence.Recompute(adherence.Scope{Assignments: []adherence.Assignment{cancelled, live}}, t0.Add(-time.Hour), cfg)
	var stored []adherence.Row
	for _, o := range pending {
		stored = append(stored, o.Row)
	}
	// 11:00 lies inside the cancelled window 08:00-12:00 and 1h before the live window 12:00-16:00
	sc := adherence.Scope{Assignments: []adherence.Assignment{cancelled, live}, Stored: stored, Events: []adherence.Attendance{start(at(3 * time.Hour))}}
	seen := false
	for _, o := range adherence.Recompute(sc, at(3*time.Hour+time.Minute), cfg) {
		if o.Row.Shift == shiftB {
			seen = true
			if o.Row.Status != adherence.OnTime || o.Row.StartedAt == nil {
				t.Fatalf("the live window did not get the start of the associate: %+v", o.Row)
			}
		}
	}
	if !seen {
		t.Fatal("the live window has no row")
	}
}
