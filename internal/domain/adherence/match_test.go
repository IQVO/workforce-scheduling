package adherence_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

func TestMatchStartToWindow(t *testing.T) {
	lead, span := adherence.StartLead(), adherence.MaxPairSpan()
	if lead != 2*time.Hour || span != 24*time.Hour || adherence.MaxGrace() != 8*time.Hour || adherence.MaxFutureSkew() != 5*time.Minute {
		t.Fatal("the fixed limits of ADR 0016")
	}
	a := asg(shiftA, ann, t0, t0End)
	b := asg(shiftB, ann, t0End.Add(lead+time.Hour), t0End.Add(lead+9*time.Hour)) // starts 3h after the first ends
	ws := []adherence.Assignment{a, b}
	cases := []struct {
		name string
		at   time.Time
		want int // index of the window, -1 for none
	}{
		{"inside", at(3 * time.Hour), 0},
		{"at the start", t0, 0},
		{"exactly the lead before", t0.Add(-lead), 0},
		{"a nanosecond over the lead", t0.Add(-lead - 1), -1},
		{"the last instant inside", t0End.Add(-1), 0},
		{"exactly the end (after the shift)", t0End, -1},
		{"after the end, the next window is within the lead", b.Start.Add(-lead), 1},
		{"in the gap, more than the lead from the next", b.Start.Add(-lead - time.Minute), -1},
		{"inside the second", b.Start.Add(time.Hour), 1},
		{"long after everything", b.End.Add(time.Hour), -1},
	}
	for _, c := range cases {
		got := adherence.Match(ws, []adherence.Attendance{ev("1", adherence.Started, ann, c.at)})
		idx := -1
		for i, f := range got {
			if len(f.Starts) == 1 {
				idx = i
			}
		}
		if idx != c.want {
			t.Errorf("%s: matched %d, want %d", c.name, idx, c.want)
		}
	}
}

func TestMatchTheNearestWindowAheadWins(t *testing.T) {
	// two windows both within the lead of a start before them: the one that begins first takes it, whatever the order given
	near := asg(shiftA, ann, t0, t0.Add(30*time.Minute))
	far := asg(shiftB, ann, t0.Add(40*time.Minute), t0.Add(2*time.Hour))
	early := t0.Add(-time.Hour)
	for _, ws := range [][]adherence.Assignment{{near, far}, {far, near}} {
		got := adherence.Match(ws, []adherence.Attendance{start(early)})
		for i, f := range got {
			if (ws[i].Shift == shiftA) != (len(f.Starts) == 1) {
				t.Fatalf("the nearest window ahead takes the start: %+v", got)
			}
		}
	}
}

func TestMatchTheContainingWindowBeatsTheNextOneInLead(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	b := asg(shiftB, ann, t0End, t0End.Add(8*time.Hour)) // back to back: the lead of b overlaps the end of a
	got := adherence.Match([]adherence.Assignment{a, b}, []adherence.Attendance{start(t0End.Add(-time.Hour))})
	if len(got[0].Starts) != 1 || len(got[1].Starts) != 0 {
		t.Fatalf("a start inside a, within the lead of b, belongs to a: %+v", got)
	}
}

func TestMatchEndPairsWithTheStartRightBeforeIt(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	span := adherence.MaxPairSpan()
	cases := []struct {
		name     string
		evs      []adherence.Attendance
		ends     int
		starts   int
		endsLast time.Time
	}{
		{"start then end", []adherence.Attendance{start(t0), end(t0End)}, 1, 1, t0End},
		{"the end alone", []adherence.Attendance{end(t0End)}, 0, 0, time.Time{}},
		{"two ends after one start: the second has no start", []adherence.Attendance{start(t0), end(at(4 * time.Hour)), end(t0End)}, 1, 1, at(4 * time.Hour)},
		{"two starts then an end: the end takes the latest start", []adherence.Attendance{start(t0), start(at(time.Minute)), end(t0End)}, 1, 2, t0End},
		{"an end more than a day after its start", []adherence.Attendance{start(t0), end(t0.Add(span + 1))}, 0, 1, time.Time{}},
		{"an end exactly a day after its start", []adherence.Attendance{start(t0), end(t0.Add(span))}, 1, 1, t0.Add(span)},
		{"a start of no window between the start and the end", []adherence.Attendance{start(t0), start(t0End.Add(5 * time.Hour)), end(t0End.Add(6 * time.Hour))}, 0, 1, time.Time{}},
		{"start and end of one instant", []adherence.Attendance{end(t0), start(t0)}, 1, 1, t0},
	}
	for _, c := range cases {
		got := adherence.Match([]adherence.Assignment{a}, c.evs)[0]
		if len(got.Ends) != c.ends || len(got.Starts) != c.starts {
			t.Errorf("%s: %d starts %d ends, want %d and %d", c.name, len(got.Starts), len(got.Ends), c.starts, c.ends)
		}
		if c.ends > 0 && !got.Ends[len(got.Ends)-1].Equal(c.endsLast) {
			t.Errorf("%s: end %v want %v", c.name, got.Ends[len(got.Ends)-1], c.endsLast)
		}
	}
}

func TestMatchEndsGoToTheAssignmentOfTheirStart(t *testing.T) {
	a := asg(shiftA, ann, t0, t0.Add(4*time.Hour))
	b := asg(shiftB, ann, t0.Add(5*time.Hour), t0.Add(9*time.Hour))
	got := adherence.Match([]adherence.Assignment{a, b}, []adherence.Attendance{start(t0), end(at(4 * time.Hour)), start(at(5 * time.Hour)), end(at(9 * time.Hour))})
	if len(got[0].Ends) != 1 || !got[0].Ends[0].Equal(at(4*time.Hour)) || len(got[1].Ends) != 1 || !got[1].Ends[0].Equal(at(9*time.Hour)) {
		t.Fatalf("%+v", got)
	}
}

func TestMatchOnlyTheOrderOfTheFactsCounts(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	evs := []adherence.Attendance{start(t0), end(t0End), start(at(time.Minute))}
	want := adherence.Match([]adherence.Assignment{a}, evs)
	rev := []adherence.Attendance{evs[2], evs[1], evs[0]}
	got := adherence.Match([]adherence.Assignment{a}, rev)
	if len(got[0].Starts) != len(want[0].Starts) || len(got[0].Ends) != len(want[0].Ends) {
		t.Fatalf("reversed arrival changed the result: %+v vs %+v", got, want)
	}
	// two facts of one instant are ordered by id: the same result whatever the arrival order
	x, y := ev("a", adherence.Started, ann, t0), ev("b", adherence.Ended, ann, t0)
	r1 := adherence.Match([]adherence.Assignment{a}, []adherence.Attendance{x, y})
	r2 := adherence.Match([]adherence.Assignment{a}, []adherence.Attendance{y, x})
	if len(r1[0].Ends) != 1 || len(r2[0].Ends) != 1 {
		t.Fatalf("a start and an end of one instant pair, whatever came first: %+v %+v", r1, r2)
	}
}

func TestMatchWithNoWindowsOrFacts(t *testing.T) {
	if got := adherence.Match(nil, []adherence.Attendance{start(t0)}); len(got) != 0 {
		t.Fatal(got)
	}
	if got := adherence.Match([]adherence.Assignment{asg(shiftA, ann, t0, t0End)}, nil); len(got[0].Starts)+len(got[0].Ends) != 0 {
		t.Fatal(got)
	}
}
