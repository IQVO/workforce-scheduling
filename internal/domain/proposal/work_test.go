package proposal_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
)

// The worst case the bounds allow: 500 gaps, 1000 candidates that the roster refuses one by one, and a schedule that holds 4,900
// assignments. Every try of the roster's Assign walks every entry, so the 50,000 tries the count alone would allow are 245 million
// entry visits (2.8 s of one core when this was measured, and uncancellable). The proposal now counts the entries a try visits and
// stops at MaxWork, which is asserted in that unit and never in seconds.
func TestTheWorstCaseTheBoundsAllowIsStoppedByTheWorkBudgetNotByTheTries(t *testing.T) {
	w := newWorld(t)
	for n := 1; n <= 500; n++ {
		w.gap(w.shift(n, fmt.Sprintf("2027-01-%02d", 4+n%14), 8, 16), "PICK", 1)
	}
	for i := 0; i < 4900; i++ { // people who are not candidates, one shift each, through the roster's own command
		a := w.person(fmt.Sprintf("E%05d", i))
		w.cands = w.cands[:len(w.cands)-1]
		w.existing(a, shiftID(1+i%500), "")
	}
	for i := 0; i < 1000; i++ {
		w.person(fmt.Sprintf("C%04d", i)) // holds no path: refused on the qualification, after the roster has listed the peers
	}
	start := time.Now()
	out := w.run()
	t.Logf("worst case: %d tries, %d entry visits (cap %d), truncated=%v, unfilled=%d, %v (wall time is logged, never asserted)",
		out.Evaluations, out.Work, proposal.MaxWork, out.Truncated, len(out.Unfilled), time.Since(start))
	if out.Work > proposal.MaxWork || out.Work+4901+1 <= proposal.MaxWork {
		t.Fatalf("work %d: the cap is %d and it is what stops the proposal, within one try", out.Work, proposal.MaxWork)
	}
	if !out.Truncated || out.Evaluations >= proposal.MaxEvaluations {
		t.Fatalf("truncated %v after %d tries: the work cap, not the count of tries, is what ended it", out.Truncated, out.Evaluations)
	}
	if got := out.Unfilled[len(out.Unfilled)-1].Reason; got != proposal.ReasonSearchLimitReached {
		t.Fatalf("the gaps it did not reach say so: %s", got)
	}
}

// A try costs the entries of the schedule at that moment plus one, and what the proposal adds is an entry for the next try.
func TestATryCostsTheEntriesOfTheScheduleAndAnAcceptedOneAddsAnEntry(t *testing.T) {
	w := newWorld(t)
	w.existing(w.person("A1", "PICK"), w.shift(1, "2027-01-04", 0, 4), "PICK")
	w.existing(w.person("A2", "PICK"), w.shift(2, "2027-01-05", 0, 4), "PICK")
	w.existing(w.person("A3", "PICK"), w.shift(3, "2027-01-06", 0, 4), "PICK")
	w.person("A4", "PICK")
	w.person("A5", "PICK")
	w.gap(w.shift(4, "2027-01-07", 8, 16), "PICK", 2)
	out := w.run()
	// three entries: A4 costs 4 and is accepted (four entries), A5 costs 5
	if out.Evaluations != 2 || out.Work != 4+5 || len(out.Proposed) != 2 {
		t.Fatalf("%d tries, %d work, %v", out.Evaluations, out.Work, ids(out))
	}
}

func TestTheWorkBudgetStopsAProposalAndTheGapsItDidNotReachSayWhy(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.person("A2", "PICK")
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 2)
	in := w.input()
	in.MaxWork = 1 // not even one try of an empty schedule (a cost of 1) after the first
	out, err := proposal.Generate(context.Background(), in)
	if err != nil || !out.Truncated || len(out.Proposed) != 1 || len(out.Unfilled) != 1 || out.Unfilled[0].Reason != proposal.ReasonSearchLimitReached || out.Work != 1 {
		t.Fatalf("%v %+v", err, out)
	}
}

// ctxAfter reports the error of its context from its n-th look on; it counts the looks, so the test says where Generate looks.
type ctxAfter struct {
	context.Context
	n, looks int
}

func (c *ctxAfter) Err() error {
	c.looks++
	if c.looks >= c.n {
		return context.Canceled
	}
	return nil
}

func TestACancelledContextStopsTheProposalBeforeAnyTry(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, err := proposal.Generate(ctx, w.input()); !errors.Is(err, context.Canceled) || out.Evaluations != 0 {
		t.Fatalf("%v %+v", err, out)
	}
}

// Generate looks at the context at the start, between gaps, and every 256 tries: a hang-up in the middle of a long search stops it.
func TestTheContextIsLookedAtEvery256TriesAndBetweenGaps(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 600; i++ {
		w.person(fmt.Sprintf("C%04d", i)) // refused on the qualification: 600 tries on one gap
	}
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	// looks: 1 at the start, 2 between gaps, 3 before the first try, 4 before the 257th, 5 before the 513th
	c := &ctxAfter{Context: context.Background(), n: 4}
	if _, err := proposal.Generate(c, w.input()); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v after %d looks", err, c.looks)
	}
	c = &ctxAfter{Context: context.Background(), n: 100}
	out, err := proposal.Generate(c, w.input())
	if err != nil || out.Evaluations != 600 || c.looks != 2+3 {
		t.Fatalf("%v: %d tries and %d looks, want 600 and 5 (start, gap, tries 1, 257 and 513)", err, out.Evaluations, c.looks)
	}
}

func TestTheContextIsLookedAtBetweenGapsThatTryNobody(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 3; i++ {
		w.gap(shiftID(900+i), "PICK", 1) // shifts the facts do not hold: no tries at all
	}
	c := &ctxAfter{Context: context.Background(), n: 2}
	if _, err := proposal.Generate(c, w.input()); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}
