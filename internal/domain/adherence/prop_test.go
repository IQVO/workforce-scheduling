package adherence_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// TestPropShufflingArrivalNeverChangesTheVerdict is the convergence rule: the result is a function of the set of
// facts, never of the order they arrived in, whatever the windows and the instants.
func TestPropShufflingArrivalNeverChangesTheVerdict(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "windows")
		var ws []adherence.Assignment
		cursor := t0
		for i := 0; i < n; i++ {
			cursor = cursor.Add(time.Duration(rapid.IntRange(0, 600).Draw(t, "gap")) * time.Minute)
			length := time.Duration(rapid.IntRange(0, 600).Draw(t, "length")) * time.Minute
			ws = append(ws, asg(shiftA, ann, cursor, cursor.Add(length)))
			ws[i].Shift = []shared.ScheduledShiftId{shiftA, shiftB, "33333333-3333-7333-8333-333333333333"}[i]
			cursor = cursor.Add(length)
		}
		k := rapid.IntRange(0, 8).Draw(t, "facts")
		var evs []adherence.Attendance
		for i := 0; i < k; i++ {
			kind := adherence.Started
			if rapid.Bool().Draw(t, "ended") {
				kind = adherence.Ended
			}
			off := time.Duration(rapid.IntRange(-300, 2400).Draw(t, "at")) * time.Minute
			evs = append(evs, ev(rapid.StringMatching(`[a-f0-9]{8}`).Draw(t, "id"), kind, ann, t0.Add(off)))
		}
		now := t0.Add(time.Duration(rapid.IntRange(-60, 3000).Draw(t, "now")) * time.Minute)
		sc := adherence.Scope{Assignments: ws, Events: evs}
		want := adherence.Recompute(sc, now, cfg)
		for r := 0; r < 3; r++ {
			shuffled := rapid.Permutation(evs).Draw(t, "arrival")
			got := adherence.Recompute(adherence.Scope{Assignments: ws, Events: shuffled}, now, cfg)
			if len(got) != len(want) {
				t.Fatalf("%d rows, want %d", len(got), len(want))
			}
			for i := range got {
				if got[i].Row.Status != want[i].Row.Status || got[i].Row.MinutesLate != want[i].Row.MinutesLate || got[i].Row.MinutesEarly != want[i].Row.MinutesEarly ||
					!sameT(got[i].Row.StartedAt, want[i].Row.StartedAt) || !sameT(got[i].Row.EndedAt, want[i].Row.EndedAt) {
					t.Fatalf("row %d differs after a shuffle: %+v vs %+v", i, got[i].Row, want[i].Row)
				}
			}
		}
	})
}

func sameT(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// TestPropJudgeFollowsTheTable checks Judge against a model written from the rules, over random facts.
func TestPropJudgeFollowsTheTable(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		length := time.Duration(rapid.IntRange(0, 900).Draw(t, "length")) * time.Minute
		end := t0.Add(length)
		var f adherence.Facts
		for i := 0; i < rapid.IntRange(0, 3).Draw(t, "starts"); i++ {
			f.Starts = append(f.Starts, t0.Add(time.Duration(rapid.IntRange(-120, 900).Draw(t, "s"))*time.Minute))
		}
		for i := 0; i < rapid.IntRange(0, 3).Draw(t, "ends"); i++ {
			f.Ends = append(f.Ends, end.Add(time.Duration(rapid.IntRange(-900, 60).Draw(t, "e"))*time.Minute))
		}
		now := t0.Add(time.Duration(rapid.IntRange(-120, 1200).Draw(t, "now")) * time.Minute)
		v := adherence.Judge(t0, end, f, now, cfg)
		want := modelStatus(f, end, now)
		if v.Status != want || v.MinutesLate < 0 || v.MinutesEarly < 0 {
			t.Fatalf("%s, want %s (facts %+v now %v)", v.Status, want, f, now)
		}
	})
}

func maxT(ts []time.Time) time.Time {
	m := ts[0]
	for _, t := range ts {
		if t.After(m) {
			m = t
		}
	}
	return m
}

// modelStatus is the table of Judge written again, the other way round.
func modelStatus(f adherence.Facts, end, now time.Time) adherence.Status {
	if len(f.Starts) == 0 {
		if now.Sub(t0) >= cfg.NoShowAfter {
			return adherence.NoShow
		}
		return adherence.Pending
	}
	first := f.Starts[0]
	for _, s := range f.Starts {
		if s.Before(first) {
			first = s
		}
	}
	if first.Sub(t0) > cfg.LateGrace {
		return adherence.Late
	}
	if len(f.Ends) > 0 && end.Sub(maxT(f.Ends)) > cfg.EarlyLeaveTolerance {
		return adherence.EarlyLeave
	}
	return adherence.OnTime
}
