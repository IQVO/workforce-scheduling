package proposal_test

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestSelectKeepsTheFewestMinutesAndTheLowestIdAndSaysWhatItLeftOut(t *testing.T) {
	minutes := map[shared.AssociateId]int{"A": 300, "B": 0, "C": 300, "D": 120, "E": 0}
	all := []shared.AssociateId{"E", "C", "A", "D", "B", "C"}
	kept, cut, floor := proposal.Select(minutes, all, 3)
	if want := []shared.AssociateId{"B", "E", "D"}; !slices.Equal(kept, want) || !cut || floor != 300 {
		t.Fatalf("kept %v cut %v floor %d, want %v true 300 (A and C tie on 300, the lower id first)", kept, cut, floor, want)
	}
	kept, cut, floor = proposal.Select(minutes, all, 4)
	if want := []shared.AssociateId{"B", "E", "D", "A"}; !slices.Equal(kept, want) || !cut || floor != 300 {
		t.Fatalf("%v %v %d", kept, cut, floor)
	}
	if kept, cut, floor = proposal.Select(minutes, all, 5); len(kept) != 5 || cut || floor != 0 {
		t.Fatalf("a cut of exactly as many as there are leaves nobody out: %v %v %d", kept, cut, floor)
	}
	if kept, cut, _ = proposal.Select(nil, nil, 3); len(kept) != 0 || cut {
		t.Fatalf("%v %v", kept, cut)
	}
}

// cutCase is a random state of one proposal: associates with minutes already in the window (in this schedule and in others),
// shifts and gaps. It is built twice by the test, once to ask the proposal with every qualified associate and once cut.
type cutCase struct {
	w       *world
	k       int
	minutes map[shared.AssociateId]int
}

func drawCutCase(t *testing.T, rng *rand.Rand) cutCase {
	w := newWorld(t)
	n := 3 + rng.Intn(8)
	for i := 0; i < n; i++ {
		w.person(fmt.Sprintf("P%02d", i), "PICK")
	}
	r := w.facts.Rules
	r.MinRestMinutes, r.MaxWeeklyMinutes, r.MaxConsecutiveDays = []int{0, 300, 600}[rng.Intn(3)], []int{600, 1200, 2400}[rng.Intn(3)], []int{2, 3, 5}[rng.Intn(3)]
	var shifts []shared.ScheduledShiftId
	for i := 0; i < 8; i++ {
		start := []int{0, 6, 8, 14, 20}[rng.Intn(5)]
		shifts = append(shifts, w.shift(i+1, fmt.Sprintf("2027-01-%02d", 4+rng.Intn(7)), start, start+[]int{4, 6, 8}[rng.Intn(3)]))
	}
	for i := 0; i < rng.Intn(14); i++ { // what the roster holds already; what it refuses is not there
		who := w.cands[rng.Intn(len(w.cands))]
		_ = w.sc.Assign(schedule.Assignment{Associate: who, Shift: shifts[rng.Intn(len(shifts))], IntendedPath: "PICK"}, w.facts, now)
	}
	for i := 0; i < rng.Intn(6); i++ { // bookings in other schedules
		who := w.cands[rng.Intn(len(w.cands))]
		d := fmt.Sprintf("2027-01-%02d", 4+rng.Intn(7))
		w.edit(who, func(f *schedule.AssociateFact) {
			start := []int{0, 6, 8, 14, 20}[rng.Intn(5)]
			wd := window(2027, 1, 4+rng.Intn(7), start, start+[]int{4, 6, 8}[rng.Intn(3)])
			f.Others = append(f.Others, schedule.Booking{Shift: shiftID(900 + len(f.Others)), Date: day(t, d), Window: wd})
		})
	}
	for i := 0; i < rng.Intn(4); i++ {
		who := w.cands[rng.Intn(len(w.cands))]
		w.edit(who, func(f *schedule.AssociateFact) {
			f.Blocked = append(f.Blocked, window(2027, 1, 4+rng.Intn(7), 0, 24))
		})
	}
	for _, i := range rng.Perm(len(shifts))[:2+rng.Intn(4)] {
		w.gap(shifts[i], "PICK", 1+rng.Intn(3))
	}
	return cutCase{w: w, k: 1 + rng.Intn(n-1)}
}

// minutesIn is what the use case reads from the store: the minutes of every assignment of the associate, in this schedule and in
// others, that starts on a day of the window. It is written here from the definition, not from the generator.
func (c cutCase) minutesIn(who shared.AssociateId, from, to shared.LocalDate) int {
	total := 0
	for _, a := range c.w.sc.Snapshot().Assignments {
		d, _ := shared.ParseLocalDate(a.Date)
		if a.AssociateId == who.String() && !d.Before(from) && !d.After(to) {
			total += int(a.ShiftEnd.Sub(a.ShiftStart).Minutes())
		}
	}
	for _, b := range c.w.facts.Associates[who].Others {
		if !b.Date.Before(from) && !b.Date.After(to) {
			total += b.Window.Minutes()
		}
	}
	return total
}

func sameAnswer(a, b proposal.Output) bool {
	return fmt.Sprint(a.Proposed) == fmt.Sprint(b.Proposed) && fmt.Sprint(a.Unfilled) == fmt.Sprint(b.Unfilled)
}

// The rule of `truncated` (ADR 0020 decision 14), proved over random states: whenever the proposal over the cut candidates says it
// is not truncated it is, to the byte, the proposal over every qualified associate; and the flag is not vacuous: states exist in
// which the cut dropped candidates and every gap was filled from the top of the ranking (equal, not truncated), and states in
// which a cut proposal differs from the uncut one (and says so). PROPOSAL_ORACLE_CASES raises the count.
func TestACutProposalThatIsNotTruncatedIsTheProposalOverEveryQualifiedAssociate(t *testing.T) {
	cases := 4000
	if s := os.Getenv("PROPOSAL_ORACLE_CASES"); s != "" {
		cases, _ = strconv.Atoi(s)
	}
	var cutEqual, cutDiffer, cutTruncatedEqual, uncutTruncated int
	for seed := 0; seed < cases; seed++ {
		c := drawCutCase(t, rand.New(rand.NewSource(int64(seed))))
		in := c.w.input()
		whole, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		minutes := map[shared.AssociateId]int{}
		for _, who := range in.Candidates {
			minutes[who] = c.minutesIn(who, in.From, in.To)
		}
		kept, cut, floor := proposal.Select(minutes, in.Candidates, c.k)
		in.Candidates, in.CandidatesCut, in.CutFloor = kept, cut, floor
		got, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		switch {
		case !cut && got.Truncated:
			uncutTruncated++
		case cut && !got.Truncated:
			if !sameAnswer(got, whole) {
				t.Fatalf("seed %d: NOT truncated, cut to %d of %d, and the answer differs from the uncut greedy\n cut   %v %v\n whole %v %v", seed, c.k, len(minutes), got.Proposed, got.Unfilled, whole.Proposed, whole.Unfilled)
			}
			if len(got.Proposed) > 0 {
				cutEqual++
			}
		case cut && got.Truncated && !sameAnswer(got, whole):
			cutDiffer++
		case cut && got.Truncated:
			cutTruncatedEqual++ // the flag is conservative here: allowed, and counted
		}
	}
	t.Logf("%d cases: cut and not truncated and equal (something proposed) %d; cut, truncated and different %d; cut, truncated, equal anyway %d; not cut but truncated %d",
		cases, cutEqual, cutDiffer, cutTruncatedEqual, uncutTruncated)
	if uncutTruncated != 0 {
		t.Fatalf("%d proposals that cut nobody were truncated", uncutTruncated)
	}
	if cases >= 1000 && (cutEqual < cases/50 || cutDiffer < cases/50) {
		t.Fatalf("the property was not exercised: %d equal, %d differing of %d", cutEqual, cutDiffer, cases)
	}
}

// The two sides by hand. Six qualified, the cut keeps three. The three idle ones fill the gap from the top of the ranking: the
// answer is the uncut greedy's and it is not truncated. When the gap is larger than the idle ones, the greedy reaches an
// associate at the floor, and says so.
func TestACutThatFillsEveryGapFromTheTopOfTheRankingIsNotTruncated(t *testing.T) {
	build := func(heads int) (proposal.Input, proposal.Output) {
		w := newWorld(t)
		busy := w.shift(1, "2027-01-04", 8, 16)
		busy2 := w.shift(2, "2027-01-05", 8, 16)
		for _, id := range []string{"P0", "P1", "P2", "P3", "P4", "P5"} {
			w.person(id, "PICK")
		}
		for _, id := range []string{"P3", "P4", "P5"} {
			w.existing(shared.AssociateId(id), busy, "PICK")
			w.existing(shared.AssociateId(id), busy2, "PICK")
		}
		w.gap(w.shift(3, "2027-01-06", 8, 16), "PICK", heads)
		in := w.input()
		whole, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		minutes := map[shared.AssociateId]int{"P3": 960, "P4": 960, "P5": 960}
		kept, cut, floor := proposal.Select(minutes, in.Candidates, 3)
		in.Candidates, in.CandidatesCut, in.CutFloor = kept, cut, floor
		out, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if !cut || floor != 960 {
			t.Fatalf("cut %v floor %d", cut, floor)
		}
		if !out.Truncated && !sameAnswer(out, whole) {
			t.Fatalf("heads %d: not truncated and %v differs from %v", heads, out.Proposed, whole.Proposed)
		}
		if out.Truncated && sameAnswer(out, whole) {
			t.Fatalf("heads %d: truncated although the answer is the uncut one", heads)
		}
		return in, out
	}
	if _, out := build(3); out.Truncated || len(out.Proposed) != 3 {
		t.Fatalf("filled from the top of the ranking: truncated %v, %v", out.Truncated, out.Proposed)
	}
	if _, out := build(4); !out.Truncated || len(out.Proposed) != 3 || len(out.Unfilled) != 1 {
		t.Fatalf("a fourth head needs an associate at the floor, who was left out: truncated %v, %v %v", out.Truncated, out.Proposed, out.Unfilled)
	}
}

// A gap left open after every kept associate was tried is truncated: the ones left out would have been tried next.
func TestAGapLeftOpenAfterEveryKeptAssociateWasTriedIsTruncatedWhenTheCutDroppedSome(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"P0", "P1", "P2"} {
		w.person(id, "PICK")
	}
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 5)
	in := w.input()
	in.Candidates, in.CandidatesCut, in.CutFloor = in.Candidates[:2], true, 1000
	out, err := proposal.Generate(context.Background(), in)
	if err != nil || !out.Truncated || len(out.Proposed) != 2 || len(out.Unfilled) != 1 {
		t.Fatalf("%v %+v %v", err, out, out.Truncated)
	}
}

// The fairness counts what lies in the window and nothing else: a shift on the day after the window, or before it, is not minutes
// of the window, and what the proposal adds counts for the length it has, not for a nominal one.
func TestOnlyTheMinutesOfTheWindowAndTheRealLengthOfWhatWasAddedOrderTheCandidates(t *testing.T) {
	w := newWorld(t)
	a1, a2 := w.person("A1", "PICK"), w.person("A2", "PICK")
	w.existing(a1, w.shift(10, "2027-01-11", 0, 8), "PICK") // after the window
	w.existing(a2, w.shift(11, "2027-01-04", 0, 2), "PICK") // inside it, 2 hours
	short, long := w.shift(20, "2027-01-05", 8, 10), w.shift(21, "2027-01-06", 8, 16)
	target := w.shift(22, "2027-01-07", 8, 16)
	w.gap(short, "PICK", 1)
	w.gap(long, "PICK", 1)
	w.gap(target, "PICK", 1)
	in := w.input()
	in.To = day(t, "2027-01-10")
	out, err := proposal.Generate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	// short: A1 has 0 minutes in the window, A2 has 120: A1 (the shift of the 11th is not in the window).
	// long: A1 has 120 (the short one), A2 has 120: a tie on minutes and on the day, the id: A1.
	// target: A1 has 120+480, A2 has 120: A2 (what was added counts for its real length: a nominal 8 h for the 2 h shift would make A2 the fewer for the long one).
	if got, want := ids(out), []string{"A1>014/PICK", "A1>015/PICK", "A2>016/PICK"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// Idle associates tie on the minutes and on the shifts of the day, and the id decides, which the cut kept the lowest of: a gap
// filled by them is the uncut answer and is not truncated, however many were left out; a gap that needs more than the kept are is.
func TestACutThatLeavesOutOnlyIdleAssociatesIsNotTruncatedWhileTheKeptOnesFillTheGaps(t *testing.T) {
	for heads, wantTruncated := range map[int]bool{1: false, 2: false, 3: false, 4: true} {
		w := newWorld(t)
		for i := 0; i < 6; i++ {
			w.person(fmt.Sprintf("P%d", i), "PICK")
		}
		w.gap(w.shift(1, "2027-01-06", 8, 16), "PICK", heads)
		in := w.input()
		whole, err := proposal.Generate(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		kept, cut, floor := proposal.Select(map[shared.AssociateId]int{}, in.Candidates, 3)
		in.Candidates, in.CandidatesCut, in.CutFloor = kept, cut, floor
		out, err := proposal.Generate(context.Background(), in)
		if err != nil || out.Truncated != wantTruncated || (!out.Truncated && !sameAnswer(out, whole)) || (out.Truncated && sameAnswer(out, whole)) {
			t.Fatalf("%d heads: truncated %v (want %v), %v: %v against %v", heads, out.Truncated, wantTruncated, err, out.Proposed, whole.Proposed)
		}
	}
}

// At a floor above nothing a tie is flagged, however small the floor: the minutes of the ones left out are not known to be the
// minutes of the shifts on the day, and the id of an associate left out may be lower.
func TestATieAtTheSmallestFloorAboveNothingIsTruncated(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	d := day(t, "2027-01-05")
	base := time.Date(d.Year, d.Month, d.Day, 8, 0, 0, 0, time.UTC)
	short := shiftID(3)
	w.facts.Shifts[short] = schedule.ShiftFact{Id: short, Site: site, Date: d, Window: schedule.Window{Start: base, End: base.Add(time.Minute)}}
	w.existing(a, short, "PICK") // one minute in the window
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	in := w.input()
	in.CandidatesCut, in.CutFloor = true, 1
	if out, err := proposal.Generate(context.Background(), in); err != nil || !out.Truncated {
		t.Fatalf("%v %v", err, out.Truncated)
	}
	in.CutFloor = 2
	if out, err := proposal.Generate(context.Background(), in); err != nil || out.Truncated {
		t.Fatalf("%v %v", err, out.Truncated)
	}
}
