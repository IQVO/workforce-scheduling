package proposal_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestAGapIsFilledFromQualifiedAssociatesAndNeverBeyondTheGap(t *testing.T) {
	w := newWorld(t)
	s := w.shift(1, "2027-01-04", 8, 16)
	for _, id := range []string{"A1", "A2", "A3", "A4", "A5"} {
		w.person(id, "PICK")
	}
	w.gap(s, "PICK", 3)
	out := w.run()
	if got, want := len(out.Proposed), 3; got != want {
		t.Fatalf("proposed %d, the gap is %d: %v", got, want, ids(out))
	}
	if len(out.Unfilled) != 0 || out.Truncated {
		t.Fatalf("unfilled %v truncated %v", out.Unfilled, out.Truncated)
	}
	if got := ids(out); !slices.Equal(got, []string{"A1>001/PICK", "A2>001/PICK", "A3>001/PICK"}) {
		t.Fatalf("tie on every count goes to the lowest id: %v", got)
	}
}

func TestAGapOfOneProposesOneEvenWithManyCandidates(t *testing.T) {
	w := newWorld(t)
	s := w.shift(1, "2027-01-04", 8, 16)
	for i := 0; i < 20; i++ {
		w.person(fmt.Sprintf("B%02d", i), "PICK")
	}
	w.gap(s, "PICK", 1)
	if got := len(w.run().Proposed); got != 1 {
		t.Fatalf("proposed %d for a gap of 1", got)
	}
}

// The ordering: fewer minutes already in the window first, then fewer shifts on the day, then the id.
func TestCandidatesAreOrderedByHoursThenShiftsOnTheDayThenId(t *testing.T) {
	w := newWorld(t)
	a1, a2, a3 := w.person("A1", "PICK"), w.person("A2", "PICK"), w.person("A3", "PICK")
	w.person("A4", "PICK")
	// A1: 8h on Monday. A2: 4h on Monday and 4h on Tuesday (8h, two shifts apart). A3: 6h on Tuesday. A4: nothing.
	w.existing(a1, w.shift(10, "2027-01-04", 0, 8), "PICK")
	w.existing(a2, w.shift(11, "2027-01-04", 0, 4), "PICK")
	w.existing(a2, w.shift(12, "2027-01-05", 0, 4), "PICK")
	w.existing(a3, w.shift(13, "2027-01-05", 0, 6), "PICK")
	target := w.shift(20, "2027-01-06", 8, 16)
	w.gap(target, "PICK", 4)
	out := w.run()
	// A4 (0h), A3 (6h), then A1 and A2 tie on 8h: A1 has no shift on Wednesday and neither has A2, so the id decides.
	want := []string{"A4>014/PICK", "A3>014/PICK", "A1>014/PICK", "A2>014/PICK"}
	if got := ids(out); !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

func TestTheShiftsOnTheDayBreakATieOfHours(t *testing.T) {
	w := newWorld(t)
	a1, a2 := w.person("A1", "PICK"), w.person("A2", "PICK")
	// Both have 4h in the window; A1's are on Wednesday, the day of the target, A2's on Tuesday.
	w.existing(a1, w.shift(10, "2027-01-06", 0, 4), "PICK")
	w.existing(a2, w.shift(11, "2027-01-05", 0, 4), "PICK")
	target := w.shift(20, "2027-01-06", 14, 18)
	w.gap(target, "PICK", 1)
	out := w.run()
	if got := ids(out); !slices.Equal(got, []string{"A2>014/PICK"}) {
		t.Fatalf("A2 has no shift on the day and A1 has one: %v", got)
	}
	_ = a1
}

// What the proposal has added counts for the rest of it: the associate put on Monday has hours in the window, so the next gap goes
// to the one who has none, and a second gap on the same day goes past the one already on that day.
func TestWhatTheProposalAddedCountsForTheGapsAfterIt(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.person("A2", "PICK")
	monday, tuesday := w.shift(1, "2027-01-04", 8, 16), w.shift(2, "2027-01-05", 8, 16)
	w.gap(monday, "PICK", 1)
	w.gap(tuesday, "PICK", 1)
	if got, want := ids(w.run()), []string{"A1>001/PICK", "A2>002/PICK"}; !slices.Equal(got, want) {
		t.Fatalf("A1 is on Monday, so Tuesday goes to A2: %v, want %v", got, want)
	}
	w = newWorld(t)
	w.person("A1", "PICK")
	w.person("A2", "PICK")
	early, late := w.shift(3, "2027-01-06", 0, 4), w.shift(4, "2027-01-06", 8, 12)
	w.gap(early, "PICK", 1)
	w.gap(late, "PICK", 1)
	if got, want := ids(w.run()), []string{"A1>003/PICK", "A2>004/PICK"}; !slices.Equal(got, want) {
		t.Fatalf("the second shift of the day goes to the one with none: %v, want %v", got, want)
	}
}

func TestHoursOutsideTheWindowAndInOtherSchedulesAreCountedAsTheyFall(t *testing.T) {
	w := newWorld(t)
	a1, a2 := w.person("A1", "PICK"), w.person("A2", "PICK")
	// A1 has 10h booked in another schedule inside the window; A2 has 10h outside it.
	w.edit(a1, func(f *schedule.AssociateFact) {
		f.Others = append(f.Others, schedule.Booking{Shift: shiftID(90), Date: day(t, "2027-01-04"), Window: window(2027, 1, 4, 8, 18)})
	})
	w.edit(a2, func(f *schedule.AssociateFact) {
		f.Others = append(f.Others, schedule.Booking{Shift: shiftID(91), Date: day(t, "2026-12-30"), Window: window(2026, 12, 30, 8, 18)})
	})
	w.gap(w.shift(20, "2027-01-12", 8, 16), "PICK", 1)
	if got := ids(w.run()); !slices.Equal(got, []string{"A2>014/PICK"}) {
		t.Fatalf("A1's booking in the window counts, A2's outside it does not: %v", got)
	}
}

func TestTheSameInputGivesTheSameOutputWhateverTheOrderOfTheCandidatesAndGaps(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"C", "A", "E", "B", "D", "G", "F"} {
		w.person(id, "PICK", "PACK")
	}
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 3)
	w.gap(w.shift(2, "2027-01-04", 8, 16), "PACK", 2)
	w.gap(w.shift(3, "2027-01-05", 8, 16), "PICK", 4)
	first := w.run()
	for i := 0; i < 40; i++ {
		in := w.input()
		in.Candidates = slices.Clone(in.Candidates)
		in.Gaps = slices.Clone(in.Gaps)
		for j := range in.Candidates { // a rotation and a reversal are different orders of the same set
			k := (j*7 + i) % len(in.Candidates)
			in.Candidates[j], in.Candidates[k] = in.Candidates[k], in.Candidates[j]
		}
		slices.Reverse(in.Gaps)
		got, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs:\n%v\n%v", i, ids(got), ids(first))
		}
	}
}

func TestGapsAreFilledByShiftDayThenStartThenIdThenPath(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK", "PACK")
	late := w.shift(1, "2027-01-04", 20, 22)
	early := w.shift(2, "2027-01-04", 6, 10)
	next := w.shift(3, "2027-01-06", 6, 10)
	w.gap(next, "PICK", 1)
	w.gap(late, "PICK", 1)
	w.gap(early, "PACK", 1)
	w.gap(early, "PICK", 1)
	out := w.run()
	var got []string
	for _, p := range out.Proposed {
		got = append(got, p.Shift.String()[len(p.Shift.String())-3:]+"/"+p.Path.String())
	}
	if !slices.Equal(got, []string{"002/PACK", "001/PICK", "003/PICK"}) {
		t.Fatalf("filled in the order %v (A1 cannot take 002/PICK once on 002/PACK)", got)
	}
}

func TestAnAssociateAlreadyOnTheShiftIsNotProposedForItAgain(t *testing.T) {
	w := newWorld(t)
	a1 := w.person("A1", "PICK", "PACK")
	s := w.shift(1, "2027-01-04", 8, 16)
	w.existing(a1, s, "PICK")
	w.gap(s, "PACK", 1)
	out := w.run()
	if len(out.Proposed) != 0 || len(out.Unfilled) != 1 || out.Unfilled[0].Reason != proposal.ReasonAllQualifiedBooked || out.Unfilled[0].Missing != 1 {
		t.Fatalf("%v %v", out.Proposed, out.Unfilled)
	}
}

func TestTheProposalOnlyAddsAndNeverTouchesTheSchedule(t *testing.T) {
	w := newWorld(t)
	a1 := w.person("A1", "PICK")
	w.person("A2", "PICK")
	w.existing(a1, w.shift(10, "2027-01-04", 0, 8), "PICK")
	w.gap(w.shift(20, "2027-01-06", 8, 16), "PICK", 2)
	before := w.sc.Snapshot()
	in := w.input()
	out, err := proposal.Generate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in.Schedule, before) || !reflect.DeepEqual(w.sc.Snapshot(), before) {
		t.Fatal("the input changed")
	}
	for _, p := range out.Proposed {
		if p.Associate == a1 && p.Shift == shiftID(10) {
			t.Fatal("proposed what is on the roster already")
		}
	}
	if len(w.facts.Shifts) != 2 {
		t.Fatal("facts changed")
	}
}

func TestEveryProposedAssignmentIsAcceptedByTheRosterInTheOrderProposed(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 6; i++ {
		w.person(fmt.Sprintf("P%d", i), "PICK")
	}
	for d := 0; d < 7; d++ {
		w.gap(w.shift(100+d, fmt.Sprintf("2027-01-%02d", 4+d), 8, 16), "PICK", 3)
	}
	out := w.run()
	if len(out.Proposed) == 0 {
		t.Fatal("nothing proposed")
	}
	for _, p := range out.Proposed {
		a := schedule.Assignment{Associate: p.Associate, Shift: p.Shift, IntendedPath: p.Path}
		if err := w.sc.Assign(a, w.facts, now); err != nil {
			t.Fatalf("the roster refuses %v: %v", p, err)
		}
	}
}

func TestTheGapsOfTheOutputAreWhatTheRosterLeavesOpen(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 3; i++ {
		w.person(fmt.Sprintf("P%d", i), "PICK")
	}
	for d := 0; d < 7; d++ {
		w.gap(w.shift(100+d, fmt.Sprintf("2027-01-%02d", 4+d), 8, 16), "PICK", 2)
	}
	out := w.run()
	placed := map[shared.ScheduledShiftId]int{}
	for _, p := range out.Proposed {
		placed[p.Shift]++
	}
	left := map[shared.ScheduledShiftId]int{}
	for _, u := range out.Unfilled {
		left[u.Shift] += u.Missing
	}
	for _, g := range w.gaps {
		if placed[g.Shift]+left[g.Shift] != g.Missing {
			t.Fatalf("shift %s: placed %d + unfilled %d != gap %d", g.Shift, placed[g.Shift], left[g.Shift], g.Missing)
		}
	}
}

func TestAGapOfZeroOrLessIsNotAGap(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	s := w.shift(1, "2027-01-04", 8, 16)
	w.gap(s, "PICK", 0)
	w.gap(s, "PACK", -2)
	out := w.run()
	if len(out.Proposed) != 0 || len(out.Unfilled) != 0 {
		t.Fatalf("%v %v", out.Proposed, out.Unfilled)
	}
}

func TestRefusedInputs(t *testing.T) {
	w := newWorld(t)
	in := w.input()
	in.Now = zeroTime
	if _, err := proposal.Generate(context.Background(), in); err == nil {
		t.Fatal("the zero instant is refused")
	}
	in = w.input()
	in.Schedule.Status = "BROKEN"
	if _, err := proposal.Generate(context.Background(), in); err == nil {
		t.Fatal("a snapshot that breaks the invariants is refused")
	}
}

// A candidate that is not an associate id is a defect of the caller, not a reason: the roster's refusal of it is not one a
// proposal knows, so the whole proposal is refused.
func TestACandidateThatIsNotAnAssociateIsADefectNotAReason(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.cands = append(w.cands, "")
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 2)
	if out, err := proposal.Generate(context.Background(), w.input()); err == nil {
		t.Fatalf("a proposal over a candidate that is no id: %v", out)
	}
}

// A shift the schedule cannot hold (outside its period, or with no length) is a gap left open with that reason, whoever the
// candidates are.
func TestAShiftTheScheduleCannotHoldIsLeftOpenAsNotSchedulable(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	outside := w.shift(1, "2027-02-01", 8, 16)
	empty := w.shift(2, "2027-01-05", 8, 8)
	w.gap(outside, "PICK", 1)
	w.gap(empty, "PICK", 1)
	out := w.run()
	if len(out.Proposed) != 0 || len(out.Unfilled) != 2 {
		t.Fatalf("%v %v", out.Proposed, out.Unfilled)
	}
	for _, u := range out.Unfilled {
		if u.Reason != proposal.ReasonShiftNotSchedulable || u.Missing != 1 {
			t.Errorf("%+v", u)
		}
	}
}

// The gaps of a shift the facts do not hold go last, by shift id and then path, whatever order they came in; and a gap of
// nothing on such a shift is not a gap either.
func TestGapsOfShiftsTheFactsDoNotHoldGoLastByIdAndPath(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	known := w.shift(1, "2027-01-04", 8, 16)
	w.gap(shiftID(902), "PICK", 1)
	w.gap(shiftID(901), "PICK", 1)
	w.gap(shiftID(901), "PACK", 1)
	w.gap(shiftID(903), "PICK", 0)
	w.gap(known, "PICK", 1)
	w.gap(known, "PACK", 1)
	out := w.run()
	if got := ids(out); !slices.Equal(got, []string{"A1>001/PICK"}) {
		t.Fatalf("the known shift is filled first: %v", got)
	}
	var left []string
	for _, u := range out.Unfilled {
		if want := proposal.ReasonShiftNotSchedulable; u.Reason != want && u.Shift != known {
			t.Errorf("%+v", u)
		}
		left = append(left, u.Shift.String()+"/"+u.Path.String())
	}
	if want := []string{known.String() + "/PACK", shiftID(901).String() + "/PACK", shiftID(901).String() + "/PICK", shiftID(902).String() + "/PICK"}; !slices.Equal(left, want) {
		t.Fatalf("unfilled %v, want %v", left, want)
	}
}

// Two gaps of one shift go by path, and two shifts of one start go by id, even when they are given the other way round.
func TestGapsOfOneShiftGoByPathAndShiftsOfOneStartByIdWhateverTheInputOrder(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK", "PACK")
	s1, s2 := w.shift(1, "2027-01-04", 8, 16), w.shift(2, "2027-01-04", 8, 16)
	w.gap(s2, "PICK", 1)
	w.gap(s1, "PICK", 1)
	w.gap(s1, "PACK", 1)
	if got := ids(w.run()); !slices.Equal(got, []string{"A1>001/PACK"}) {
		// A1 takes the first gap (001, PACK); the shift 002 overlaps it, and 001/PICK is the same shift.
		t.Fatalf("%v", got)
	}
}

// A gap named twice is two gaps of the same key: the proposal stays deterministic and never doubles an assignment.
func TestAGapNamedTwiceNeverProposesTheSameAssociateTwice(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.person("A2", "PICK")
	s := w.shift(1, "2027-01-04", 8, 16)
	w.gap(s, "PICK", 1)
	w.gap(s, "PICK", 1)
	if got := ids(w.run()); !slices.Equal(got, []string{"A1>001/PICK", "A2>001/PICK"}) {
		t.Fatalf("%v", got)
	}
}

// A gap of nothing on a shift the schedule cannot hold, or once the roster is full, is no gap: it is not left open.
func TestAGapOfNothingIsNeverLeftOpenWhateverTheShift(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.gap(shiftID(900), "PICK", 0)
	w.gap(w.shift(1, "2027-02-01", 8, 16), "PICK", 0)
	if out := w.run(); len(out.Proposed) != 0 || len(out.Unfilled) != 0 {
		t.Fatalf("%v %v", out.Proposed, out.Unfilled)
	}
}

// An associate who is on the shift already and does not hold the path on that day is not a qualified one, whatever the order in
// which the roster looks at the two.
func TestAnAssociateOnTheShiftWhoIsNotQualifiedThatDayDoesNotMakeTheGapBooked(t *testing.T) {
	w := newWorld(t)
	x := w.person("X", "PICK")
	w.edit(x, func(f *schedule.AssociateFact) { f.Qualifications[0].ValidFrom = day(t, "2027-01-05") })
	shift := w.shift(1, "2027-01-04", 8, 16)
	w.existing(x, shift, "")
	w.gap(shift, "PICK", 1)
	out := w.run()
	if len(out.Unfilled) != 1 || out.Unfilled[0].Reason != proposal.ReasonNoQualifiedAssociate {
		t.Fatalf("%+v", out.Unfilled)
	}
}

func TestAQualifiedAssociateOnTheShiftAlreadyMakesTheGapBooked(t *testing.T) {
	w := newWorld(t)
	x := w.person("X", "PICK")
	shift := w.shift(1, "2027-01-04", 8, 16)
	w.existing(x, shift, "")
	w.gap(shift, "PICK", 1)
	if out := w.run(); len(out.Unfilled) != 1 || out.Unfilled[0].Reason != proposal.ReasonAllQualifiedBooked {
		t.Fatalf("%+v", out.Unfilled)
	}
}
