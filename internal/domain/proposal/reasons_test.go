package proposal_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func one(t *testing.T, out proposal.Output) proposal.Unfilled {
	t.Helper()
	if len(out.Unfilled) != 1 {
		t.Fatalf("unfilled %v, want one", out.Unfilled)
	}
	return out.Unfilled[0]
}

func TestAnEmptySiteSaysSoAndASiteWithNoOneQualifiedSaysThat(t *testing.T) {
	w := newWorld(t)
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 2)
	in := w.input()
	in.SiteHasAssociates = false
	out, err := proposal.Generate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if u := one(t, out); u.Reason != proposal.ReasonNoAssociateAtSite || u.Missing != 2 {
		t.Fatalf("%+v", u)
	}
	in.SiteHasAssociates = true
	if out, err = proposal.Generate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if u := one(t, out); u.Reason != proposal.ReasonNoQualifiedAssociate {
		t.Fatalf("%+v", u)
	}
}

func TestNobodyHoldsThePathOnTheDay(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PACK")
	b := w.person("A2", "PICK")
	w.edit(b, func(f *schedule.AssociateFact) { f.Qualifications[0].ValidUntil = day(t, "2027-01-03") }) // expired the day before
	_ = a
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonNoQualifiedAssociate {
		t.Fatalf("%+v", u)
	}
}

func TestAnotherSitesAssociateIsNotQualified(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	w.edit(a, func(f *schedule.AssociateFact) { f.HomeSite = "WH2" })
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonNoQualifiedAssociate {
		t.Fatalf("%+v", u)
	}
}

func TestEveryQualifiedAssociateOnTimeOff(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"A1", "A2"} {
		a := w.person(id, "PICK")
		w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{window(2027, 1, 4, 0, 24)} })
	}
	w.person("A3", "PACK") // not qualified: not a reason
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonAllQualifiedOnTimeOff || u.Rule != "" {
		t.Fatalf("%+v", u)
	}
}

func TestTimeOffThatOnlyTouchesTheShiftDoesNotBlock(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{window(2027, 1, 4, 0, 8)} })
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if out := w.run(); len(out.Proposed) != 1 || len(out.Unfilled) != 0 {
		t.Fatalf("time off that ends where the shift begins: %v %v", out.Proposed, out.Unfilled)
	}
}

func TestEveryQualifiedAssociateUnavailable(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	w.edit(a, func(f *schedule.AssociateFact) { f.Blocked = []schedule.Window{window(2027, 1, 4, 9, 10)} })
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonAllQualifiedUnavailable {
		t.Fatalf("%+v", u)
	}
}

func TestEveryQualifiedAssociateBookedElsewhere(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"A1", "A2"} {
		a := w.person(id, "PICK")
		w.edit(a, func(f *schedule.AssociateFact) {
			f.Others = []schedule.Booking{{Shift: shiftID(90), Date: day(t, "2027-01-04"), Window: window(2027, 1, 4, 12, 20)}}
		})
	}
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonAllQualifiedBooked {
		t.Fatalf("%+v", u)
	}
}

func TestEveryQualifiedAssociateBreaksAWorkRuleAndTheFirstRuleIsNamed(t *testing.T) {
	cases := []struct {
		name  string
		setup func(w *world, a shared.AssociateId)
		rule  proposal.Rule
	}{
		{"rest", func(w *world, a shared.AssociateId) { w.existing(a, w.shift(50, "2027-01-04", 0, 7), "PICK") }, proposal.RuleRest},
		{"weekly minutes", func(w *world, a shared.AssociateId) {
			for i := 0; i < 4; i++ { // 4 x 9h = 36h, and the target adds 8h: 44h against the 40h of the site
				w.existing(a, w.shift(60+i, fmt.Sprintf("2027-01-%02d", 5+i), 0, 9), "PICK")
			}
		}, proposal.RuleWeekly},
		{"consecutive days", func(w *world, a shared.AssociateId) {
			for i := 0; i < 5; i++ {
				w.existing(a, w.shift(70+i, fmt.Sprintf("2027-01-%02d", 11+i), 0, 1), "PICK")
			}
		}, proposal.RuleConsecutive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			a := w.person("A1", "PICK")
			c.setup(w, a)
			var target shared.ScheduledShiftId
			switch c.rule {
			case proposal.RuleRest:
				target = w.shift(1, "2027-01-04", 9, 17)
			case proposal.RuleWeekly:
				target = w.shift(1, "2027-01-09", 0, 8)
			default:
				target = w.shift(1, "2027-01-16", 8, 16)
			}
			w.gap(target, "PICK", 1)
			u := one(t, w.run())
			if u.Reason != proposal.ReasonAllQualifiedBreakAWorkRule || u.Rule != c.rule {
				t.Fatalf("%+v, want rule %s", u, c.rule)
			}
		})
	}
}

// Each associate breaks a different rule: the rule named is the first of the roster's order, whatever the order of the
// candidates, every time (a map of the rules seen must not decide it).
func TestTheRuleNamedIsTheFirstInTheRostersOrderWhateverWasSeenFirst(t *testing.T) {
	for i := 0; i < 60; i++ {
		w := newWorld(t)
		consec := w.person("A1", "PICK") // five days in a row before the target day
		for d := 0; d < 5; d++ {
			w.existing(consec, w.shift(70+d, fmt.Sprintf("2027-01-%02d", 11+d), 0, 1), "PICK")
		}
		weekly := w.person("A2", "PICK") // 36h in the week before the target
		for d := 0; d < 4; d++ {
			w.existing(weekly, w.shift(80+d, fmt.Sprintf("2027-01-%02d", 4+d), 0, 9), "PICK")
		}
		rest := w.person("A3", "PICK") // ends 06:00 the day of the target
		w.existing(rest, w.shift(90, "2027-01-16", 0, 6), "PICK")
		// The target is Saturday 2027-01-16, 08:00 to 16:00. A1 would work a sixth day in a row and A3 would rest 2 hours;
		// A2 worked in the week before, so A2 takes it, and both refusals are rules: the first in the roster's order is named.
		w.gap(w.shift(1, "2027-01-16", 8, 16), "PICK", 3)
		w.cands = []shared.AssociateId{"A2", "A3", "A1"}
		slices.Reverse(w.cands)
		out := w.run()
		var u proposal.Unfilled
		for _, x := range out.Unfilled {
			u = x
		}
		if len(out.Proposed) != 1 { // A2 is in another week and takes it
			t.Fatalf("proposed %v", ids(out))
		}
		if u.Reason != proposal.ReasonAllQualifiedBreakAWorkRule || u.Rule != proposal.RuleRest {
			t.Fatalf("run %d: %+v", i, u)
		}
	}
}

func TestMixedKindsOfRefusalAreBlockedWithNoRule(t *testing.T) {
	w := newWorld(t)
	a1 := w.person("A1", "PICK")
	w.edit(a1, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{window(2027, 1, 4, 0, 24)} })
	a2 := w.person("A2", "PICK")
	w.edit(a2, func(f *schedule.AssociateFact) {
		f.Others = []schedule.Booking{{Shift: shiftID(90), Date: day(t, "2027-01-04"), Window: window(2027, 1, 4, 12, 20)}}
	})
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	if u := one(t, w.run()); u.Reason != proposal.ReasonAllQualifiedBlocked || u.Rule != "" {
		t.Fatalf("%+v", u)
	}
}

func TestEveryQualifiedAssociatePlacedAndTheGapIsLarger(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	w.person("A2", "PICK")
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 5)
	out := w.run()
	if u := one(t, out); u.Reason != proposal.ReasonNotEnoughQualified || u.Missing != 3 || len(out.Proposed) != 2 {
		t.Fatalf("%+v %v", u, ids(out))
	}
}

func TestAPartlyFilledGapNamesWhyTheRestIsOpen(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	a2 := w.person("A2", "PICK")
	w.edit(a2, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{window(2027, 1, 4, 0, 24)} })
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 2)
	out := w.run()
	if u := one(t, out); u.Reason != proposal.ReasonAllQualifiedOnTimeOff || u.Missing != 1 || len(out.Proposed) != 1 {
		t.Fatalf("%+v %v", u, ids(out))
	}
}

func TestAShiftTheCalendarCancelledOrDoesNotKnowIsNotSchedulable(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	cancelled := w.shift(1, "2027-01-04", 8, 16)
	f := w.facts.Shifts[cancelled]
	f.Cancelled = true
	w.facts.Shifts[cancelled] = f
	w.gap(cancelled, "PICK", 1)
	w.gap(shiftID(404), "PICK", 1)
	out := w.run()
	if len(out.Unfilled) != 2 || out.Unfilled[0].Reason != proposal.ReasonShiftNotSchedulable || out.Unfilled[1].Reason != proposal.ReasonShiftNotSchedulable {
		t.Fatalf("%v", out.Unfilled)
	}
}

func TestAFullScheduleStopsEveryGap(t *testing.T) {
	w := newWorld(t)
	w.person("A1", "PICK")
	snap := w.sc.Snapshot()
	for i := 0; i < schedule.MaxAssignments; i++ {
		snap.Assignments = append(snap.Assignments, schedule.AssignmentSnapshot{
			AssociateId: fmt.Sprintf("Z%05d", i), ScheduledShiftId: shiftID(1000 + i).String(), Date: "2027-01-04",
			ShiftStart: window(2027, 1, 4, 0, 1).Start, ShiftEnd: window(2027, 1, 4, 0, 1).End,
		})
	}
	w.gap(w.shift(1, "2027-01-05", 8, 16), "PICK", 1)
	w.gap(w.shift(2, "2027-01-06", 8, 16), "PICK", 2)
	in := w.input()
	in.Schedule = snap
	out, err := proposal.Generate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Proposed) != 0 || len(out.Unfilled) != 2 || out.Truncated {
		t.Fatalf("%v %v truncated %v", ids(out), out.Unfilled, out.Truncated)
	}
	for _, u := range out.Unfilled {
		if u.Reason != proposal.ReasonScheduleFull {
			t.Fatalf("%+v", u)
		}
	}
	if out.Unfilled[0].Missing != 1 || out.Unfilled[1].Missing != 2 {
		t.Fatalf("%v", out.Unfilled)
	}
}

func TestTheSearchStopsAtTheLimitAndSaysSo(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 10; i++ {
		w.person(fmt.Sprintf("P%02d", i), "PICK")
	}
	for d := 0; d < 4; d++ {
		w.gap(w.shift(1+d, fmt.Sprintf("2027-01-%02d", 4+d), 8, 16), "PICK", 3)
	}
	in := w.input()
	in.MaxEvaluations = 7
	out, err := proposal.Generate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Truncated || out.Evaluations != 7 || len(out.Proposed) != 7 {
		t.Fatalf("truncated %v evaluations %d proposed %d", out.Truncated, out.Evaluations, len(out.Proposed))
	}
	// 3 + 3 + 1 placed; the third gap has 2 left, the fourth has 3, all for the limit.
	if len(out.Unfilled) != 2 || out.Unfilled[0].Missing != 2 || out.Unfilled[1].Missing != 3 {
		t.Fatalf("%v", out.Unfilled)
	}
	for _, u := range out.Unfilled {
		if u.Reason != proposal.ReasonSearchLimitReached {
			t.Fatalf("%+v", u)
		}
	}
	// the limit is the bound: a proposal with room for it is not truncated and never tries more than it needs
	in.MaxEvaluations = 0
	if out, err = proposal.Generate(context.Background(), in); err != nil || out.Truncated || out.Evaluations != 12 {
		t.Fatalf("%v truncated %v evaluations %d", err, out.Truncated, out.Evaluations)
	}
}

// A proposal over candidates that were cut is truncated when it tried an associate who may rank behind one left out: here the one
// kept has minutes in the window and the best left out has none.
func TestCandidatesThatWereCutMakeTheProposalTruncatedWhenOneTriedMayRankBehindOneLeftOut(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	w.existing(a, w.shift(2, "2027-01-05", 8, 16), "PICK")
	w.gap(w.shift(1, "2027-01-04", 8, 16), "PICK", 1)
	in := w.input()
	in.CandidatesCut = true // the floor is nothing: somebody with no minutes was left out
	out, err := proposal.Generate(context.Background(), in)
	if err != nil || !out.Truncated || len(out.Proposed) != 1 {
		t.Fatalf("%v %v %v", err, out.Truncated, out.Proposed)
	}
	in.CutFloor = 481 // the best left out has more minutes than the one tried
	if out, err = proposal.Generate(context.Background(), in); err != nil || out.Truncated || len(out.Proposed) != 1 {
		t.Fatalf("%v %v %v", err, out.Truncated, out.Proposed)
	}
}

// A night shift that crosses midnight: the window is two instants, the day is the local one of the shift, and the roster's
// rules count them so; the generator asks the roster and takes its word.
func TestANightShiftAndADaylightSavingDay(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	night := w.shift(1, "2027-01-04", 22, 30) // 22:00 to 06:00 the next day, a shift of 2027-01-04
	w.gap(night, "PICK", 1)
	out := w.run()
	if len(out.Proposed) != 1 || out.Proposed[0].Date != day(t, "2027-01-04") || out.Proposed[0].End.Sub(out.Proposed[0].Start).Hours() != 8 {
		t.Fatalf("%v", out.Proposed)
	}
	// the day shift of the next day starts 08:00, 2h after the night shift ends: the rest rule refuses it
	w.existing(a, night, "PICK")
	w.gap(w.shift(2, "2027-01-05", 8, 16), "PICK", 1)
	w.gaps = w.gaps[1:]
	if u := one(t, w.run()); u.Reason != proposal.ReasonAllQualifiedBreakAWorkRule || u.Rule != proposal.RuleRest {
		t.Fatalf("%+v", u)
	}
}

func TestADaylightSavingShiftIsMeasuredInElapsedMinutes(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1", "PICK")
	w.sc, _ = schedule.Open(schedule.ScheduleKey{Site: site, From: day(t, "2027-03-08"), To: day(t, "2027-03-21")}, now)
	for d := 0; d < 4; d++ { // Monday to Thursday, 8 hours each
		w.existing(a, w.shift(1+d, fmt.Sprintf("2027-03-%02d", 8+d), 8, 16), "PICK")
	}
	// Sunday 2027-03-14 in New York has 23 hours: a shift of 8 hours on the wall (00:00 to 08:00 local, 05:00Z to 12:00Z)
	// is 7 elapsed. The week of the site allows 32h + 7h = 2340 minutes and refuses 2400.
	w.facts.Rules.MaxWeeklyMinutes = 2340
	id := shiftID(7)
	w.facts.Shifts[id] = schedule.ShiftFact{Id: id, Site: site, Date: day(t, "2027-03-14"), Window: window(2027, 3, 14, 5, 12)}
	w.gap(id, "PICK", 1)
	out := w.run()
	if len(out.Proposed) != 1 || out.Proposed[0].End.Sub(out.Proposed[0].Start).Hours() != 7 || out.Proposed[0].Date != day(t, "2027-03-14") {
		t.Fatalf("%v %v", out.Proposed, out.Unfilled)
	}
}
