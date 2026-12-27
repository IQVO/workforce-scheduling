package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestAProposalFillsTheGapWithQualifiedAssociatesAndTheRosterTakesEveryOne(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 2)
	v := e.propose(monTue)
	if got, want := assigned(v), []string{"A1>" + sh["mon"] + "/PICK", "A2>" + sh["mon"] + "/PICK"}; !slices.Equal(got, want) || len(v.Unfilled) != 0 || v.Truncated {
		t.Fatalf("%v unfilled %v truncated %v", got, v.Unfilled, v.Truncated)
	}
	if v.ScheduleFrom != ref.From || v.ScheduleTo != ref.To || v.ScheduleStatus != "DRAFT" || v.ScheduleVersion != 1 || v.Site != "WH1" {
		t.Fatalf("%+v", v)
	}
	p := v.Proposed[0]
	if p.ShiftDate != "2026-12-28" || p.ShiftStart != "2026-12-28T08:00:00Z" || p.ShiftEnd != "2026-12-28T16:00:00Z" {
		t.Fatalf("%+v", p)
	}
}

func TestAProposalChangesNothingAndTheRosterThenTakesEveryAssignmentOfIt(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 2)
	v := e.propose(monTue)
	before := e.fingerprint()
	e.propose(monTue)
	if e.fingerprint() != before {
		t.Fatal("a proposal changed the store")
	}
	e.applyAll(v)
	if row := e.coverageOf(sh["mon"], "PICK"); row.Draft != 2 {
		t.Fatalf("%+v", row)
	}
	if again := e.propose(monTue); len(again.Proposed) != 0 || len(again.Unfilled) != 0 {
		t.Fatalf("the gap is filled by the draft already: %+v", again)
	}
}

func TestAProposalRaisesNoEventAndWritesNothing(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 1)
	events, reads := len(e.store.EventNames()), e.clock.reads
	e.propose(monTue)
	if got := len(e.store.EventNames()); got != events {
		t.Fatalf("%d events, %d before", got, events)
	}
	if e.clock.reads != reads+1 {
		t.Fatalf("the clock was read %d times for one proposal", e.clock.reads-reads)
	}
}

func TestAProposalNeverExceedsTheGapAndCountsTheHeadsOfTheRosterAlready(t *testing.T) {
	e, sh := ready(t)
	e.people("P", 6, "PICK")
	e.plan(sh["mon"], "PICK", 3)
	e.plan(sh["tue"], "PICK", 2)
	if _, err := e.assign(ref, "P000", sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	v := e.propose(monTue)
	perShift := map[string]int{}
	for _, p := range v.Proposed {
		perShift[p.ScheduledShiftId]++
		if p.AssociateId == "P000" && p.ScheduledShiftId == sh["mon"] {
			t.Fatalf("an associate already on the shift is proposed for it: %v", assigned(v))
		}
	}
	if perShift[sh["mon"]] != 2 || perShift[sh["tue"]] != 2 {
		t.Fatalf("heads proposed %v, the gaps are 2 (one already on) and 2", perShift)
	}
}

func TestAProposalFillsWhatIsLeftAfterPublicationToo(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 2)
	if _, err := e.assign(ref, "A1", sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	v := e.propose(monTue)
	if v.ScheduleStatus != "PUBLISHED" || !slices.Equal(assigned(v), []string{"A2>" + sh["mon"] + "/PICK"}) {
		t.Fatalf("%+v", v)
	}
	e.applyAll(v)
	if row := e.coverageOf(sh["mon"], "PICK"); row.Gap != 0 || row.Published != 2 {
		t.Fatalf("applying the proposal to a published roster closes the gap: %+v", row)
	}
}

func TestOnlyTheGapsOfTheSiteTheWindowAndThePathsAreRead(t *testing.T) {
	e, sh := ready(t)
	e.people("P", 4, "PICK")
	for _, id := range []string{"P000", "P001", "P002", "P003"} {
		e.qualify(id, "PACK", "2026-01-01", "")
	}
	e.plan(sh["mon"], "PICK", 1)
	e.plan(sh["mon"], "PACK", 1)
	e.plan(sh["tue"], "PICK", 1)
	e.plan(sh["other-site"], "PICK", 1) // a shift of WH2, planned as WH1: a mismatch, no gap here
	e.plan(sh["next-year"], "PICK", 1)  // outside the schedule and the monTue
	if _, err := e.cal.CancelShift(context.Background(), sh["tue"], "WEATHER"); err != nil {
		t.Fatal(err)
	}
	all := e.propose(monTue)
	if len(all.Proposed) != 2 {
		t.Fatalf("a cancelled shift, another site's shift and a shift outside the monTue are no gaps: %v", assigned(all))
	}
	only := e.propose(usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-29", Paths: []string{"PACK", "PACK"}})
	if len(only.Proposed) != 1 || only.Proposed[0].IntendedPath != "PACK" {
		t.Fatalf("%v", assigned(only))
	}
	if v := e.propose(usecases.ProposalCmd{Site: "WH1", From: "2026-12-29", To: "2026-12-29"}); len(v.Proposed) != 0 {
		t.Fatalf("one day: %v", assigned(v))
	}
}

func TestEachReasonOfAnUnfilledGapComesThroughTheUseCase(t *testing.T) {
	e, sh := ready(t)
	e.plan(sh["mon"], "PICK", 1)
	if v := e.propose(monTue); len(v.Unfilled) != 1 || v.Unfilled[0].Reason != string(proposal.ReasonNoQualifiedAssociate) || v.Unfilled[0].Missing != 1 {
		t.Fatalf("A1 and A2 hold nothing: %+v", v.Unfilled)
	}
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	// another schedule of another site books both over the shift
	e.avail.blocked["A1"] = []schedule.Window{{Start: monStart, End: monStart.Add(monLength)}}
	e.avail.blocked["A2"] = e.avail.blocked["A1"]
	v := e.propose(monTue)
	if len(v.Unfilled) != 1 || v.Unfilled[0].Reason != string(proposal.ReasonAllQualifiedUnavailable) || v.Unfilled[0].ScheduledShiftId != sh["mon"] || v.Unfilled[0].PathId != "PICK" {
		t.Fatalf("%+v", v.Unfilled)
	}
	delete(e.avail.blocked, "A1")
	delete(e.avail.blocked, "A2")
	e.policy(func(c *usecases.SetWorkRulesCmd) { c.MinRestMinutes = 1200 })
	other := e.shift("WH1", "EARLY", "2026-12-28", "00:00", "06:00")
	if _, err := e.assign(ref, "A1", other, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.assign(ref, "A2", other, ""); err != nil {
		t.Fatal(err)
	}
	v = e.propose(monTue)
	if len(v.Unfilled) != 1 || v.Unfilled[0].Reason != string(proposal.ReasonAllQualifiedBreakAWorkRule) || v.Unfilled[0].Rule != string(proposal.RuleRest) {
		t.Fatalf("%+v", v.Unfilled)
	}
}

func TestAProposalRespectsApprovedTimeOffOfAnySite(t *testing.T) {
	e := newToEnv(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	e.plan(e.sh["mon"], "PICK", 1)
	e.approved(dayOff("A1"))
	v := e.propose(monTue)
	if !slices.Equal(assigned(v), []string{"A2>" + e.sh["mon"] + "/PICK"}) {
		t.Fatalf("A1 is off on the day: %v", assigned(v))
	}
	e.approved(dayOff("A2"))
	if v = e.propose(monTue); len(v.Proposed) != 0 || len(v.Unfilled) != 1 || v.Unfilled[0].Reason != string(proposal.ReasonAllQualifiedOnTimeOff) {
		t.Fatalf("%+v %+v", v.Proposed, v.Unfilled)
	}
}

func TestAnAssociateBookedInAnotherScheduleIsNotProposedOverTheBooking(t *testing.T) {
	e, _ := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.qualify("A2", "PICK", "2026-01-01", "")
	next := usecases.ScheduleRef{Site: "WH1", From: "2027-01-18", To: "2027-01-24"}
	e.open(next)
	// A1 works the night of the last day of the first schedule, 22:00 to 06:00; the first shift of the next schedule starts at 05:00.
	night := e.shift("WH1", "NIGHT", "2027-01-17", "22:00", "06:00")
	early := e.shift("WH1", "EARLY", "2027-01-18", "05:00", "13:00")
	if _, err := e.assign(ref, "A1", night, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.assign(next, "A1", early, ""); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("the roster itself refuses it: %v", err)
	}
	e.plan(early, "PICK", 1)
	v := e.propose(usecases.ProposalCmd{Site: "WH1", From: "2027-01-18", To: "2027-01-24"})
	if v.ScheduleFrom != next.From || len(v.Proposed) != 1 || v.Proposed[0].AssociateId != "A2" {
		t.Fatalf("A1 is booked over the hours in the other schedule: %+v", v)
	}
	e.applyAll(v)
}

func TestTheRefusalsOfARequest(t *testing.T) {
	e, _ := ready(t)
	cases := []struct {
		name string
		cmd  usecases.ProposalCmd
		want error
	}{
		{"site", usecases.ProposalCmd{Site: "", From: "2026-12-28", To: "2026-12-29"}, shared.ErrInvalidSiteCode},
		{"from", usecases.ProposalCmd{Site: "WH1", From: "28/12/2026", To: "2026-12-29"}, shared.ErrInvalidLocalDate},
		{"to", usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-02-30"}, shared.ErrInvalidLocalDate},
		{"to before from", usecases.ProposalCmd{Site: "WH1", From: "2026-12-29", To: "2026-12-28"}, calendar.ErrInvalidRange},
		{"15 days", usecases.ProposalCmd{Site: "WH1", From: "2026-12-21", To: "2027-01-04"}, usecases.ErrProposalWindowTooLong},
		{"path", usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-29", Paths: []string{""}}, shared.ErrInvalidQualificationName},
		{"21 paths", usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-29", Paths: manyPaths(21)}, usecases.ErrProposalTooManyPaths},
		{"no schedule", usecases.ProposalCmd{Site: "WH1", From: "2027-02-01", To: "2027-02-02"}, usecases.ErrScheduleNotFound},
		{"another site", usecases.ProposalCmd{Site: "WH2", From: "2026-12-28", To: "2026-12-29"}, usecases.ErrScheduleNotFound},
		{"leaves the schedule", usecases.ProposalCmd{Site: "WH1", From: "2027-01-17", To: "2027-01-18"}, usecases.ErrProposalWindowSpansSchedules},
	}
	for _, c := range cases {
		if _, err := e.proposer(nil).Propose(context.Background(), c.cmd); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	// 14 days is the longest that is allowed
	if _, err := e.proposer(nil).Propose(context.Background(), usecases.ProposalCmd{Site: "WH1", From: "2026-12-21", To: "2027-01-03"}); err != nil {
		t.Errorf("14 days: %v", err)
	}
}

func manyPaths(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("P%d", i))
	}
	return out
}

func TestAWindowOverTwoSchedulesIsRefused(t *testing.T) {
	e := newSchedEnv(t)
	e.open(usecases.ScheduleRef{Site: "WH1", From: "2026-12-21", To: "2026-12-27"})
	e.open(usecases.ScheduleRef{Site: "WH1", From: "2026-12-28", To: "2027-01-03"})
	_, err := e.proposer(nil).Propose(context.Background(), usecases.ProposalCmd{Site: "WH1", From: "2026-12-26", To: "2026-12-29"})
	if !errors.Is(err, usecases.ErrProposalWindowSpansSchedules) {
		t.Fatal(err)
	}
	if _, err := e.proposer(nil).Propose(context.Background(), usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-29"}); err != nil {
		t.Fatalf("a monTue inside the second one: %v", err)
	}
}

func TestMoreGapsThanTheLimitIsRefusedAndTheLimitItselfIsNot(t *testing.T) {
	e, sh := ready(t)
	e.plan(sh["mon"], "PICK", 1)
	e.plan(sh["mon"], "PACK", 1)
	e.plan(sh["tue"], "PICK", 1)
	for limit, want := range map[int]error{2: usecases.ErrProposalTooManyGaps, 3: nil, 4: nil} {
		_, err := e.proposer(func(d *usecases.ProposalDeps) { d.Limits.Gaps = limit }).Propose(context.Background(), monTue)
		if !errors.Is(err, want) {
			t.Errorf("limit %d: %v, want %v", limit, err, want)
		}
	}
}

func TestTheSearchLimitsAreTheStrategysAndTheAnswerSaysSo(t *testing.T) {
	e, sh := ready(t)
	e.people("P", 5, "PICK")
	e.plan(sh["mon"], "PICK", 5)
	v, err := e.proposer(func(d *usecases.ProposalDeps) { d.Limits.Evaluations = 3 }).Propose(context.Background(), monTue)
	must(t, err)
	if !v.Truncated || len(v.Proposed) != 3 || len(v.Unfilled) != 1 || v.Unfilled[0].Reason != string(proposal.ReasonSearchLimitReached) || v.Unfilled[0].Missing != 2 {
		t.Fatalf("%+v", v)
	}
	v, err = e.proposer(func(d *usecases.ProposalDeps) { d.Limits.Candidates = 2 }).Propose(context.Background(), monTue)
	must(t, err)
	if !v.Truncated || len(v.Proposed) != 2 || v.Unfilled[0].Missing != 3 {
		t.Fatalf("the candidates were cut to 2: %+v", v)
	}
}

// The number of reads does not move with the number of associates: one read of each kind, whatever the pool.
func TestTheReadsOfAProposalAreConstantInTheNumberOfAssociates(t *testing.T) {
	count := func(n int) propTally {
		e, sh := ready(t)
		e.people("P", n, "PICK")
		e.plan(sh["mon"], "PICK", 2)
		e.plan(sh["tue"], "PICK", 2)
		got := propTally{}
		_, err := e.proposer(func(d *usecases.ProposalDeps) {
			d.Roster, d.Profiles, d.Reader = propCountingRoster{d.Roster, got}, propCountingProfiles{d.Profiles, got}, propCountingReader{d.Reader, got}
		}).Propose(context.Background(), monTue)
		must(t, err)
		return got
	}
	small, large := count(3), count(60)
	if fmt.Sprint(small) != fmt.Sprint(large) {
		t.Fatalf("reads with 3 associates %v, with 60 %v", small, large)
	}
	for _, name := range []string{"Shifts", "Bookings", "GetMany", "OpenGaps", "Candidates"} {
		if small[name] != 1 {
			t.Errorf("%s was read %d times, want once", name, small[name])
		}
	}
}

func TestNothingIsReadWhenThereIsNoGap(t *testing.T) {
	e, _ := ready(t)
	got := propTally{}
	v, err := e.proposer(func(d *usecases.ProposalDeps) {
		d.Roster, d.Profiles, d.Reader = propCountingRoster{d.Roster, got}, propCountingProfiles{d.Profiles, got}, propCountingReader{d.Reader, got}
	}).Propose(context.Background(), monTue)
	must(t, err)
	if len(v.Proposed) != 0 || len(v.Unfilled) != 0 || got["Candidates"] != 0 || got["Bookings"] != 0 || got["OpenGaps"] != 1 {
		t.Fatalf("%+v %v", v, got)
	}
}

func TestAPortThatFailsFailsTheProposalAndNothingIsHidden(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 1)
	for name, adjust := range map[string]func(*usecases.ProposalDeps){
		"snapshot":     func(d *usecases.ProposalDeps) { d.Snapshot = proposalDownSnapshot{} },
		"reader":       func(d *usecases.ProposalDeps) { d.Reader = proposalDownReader{d.Reader, "SchedulesOverlapping"} },
		"gaps":         func(d *usecases.ProposalDeps) { d.Reader = proposalDownReader{d.Reader, "OpenGaps"} },
		"candidates":   func(d *usecases.ProposalDeps) { d.Reader = proposalDownReader{d.Reader, "Candidates"} },
		"schedule":     func(d *usecases.ProposalDeps) { d.Schedules = proposalDownScheduleRead{d.Schedules} },
		"roster":       func(d *usecases.ProposalDeps) { d.Roster = proposalDownRoster{d.Roster, "Shifts"} },
		"bookings":     func(d *usecases.ProposalDeps) { d.Roster = proposalDownRoster{d.Roster, "Bookings"} },
		"time off":     func(d *usecases.ProposalDeps) { d.Roster = proposalDownRoster{d.Roster, "ApprovedTimeOff"} },
		"profiles":     func(d *usecases.ProposalDeps) { d.Profiles = proposalDownProfiles{d.Profiles} },
		"rules":        func(d *usecases.ProposalDeps) { d.Rules = proposalDownRules{d.Rules} },
		"availability": func(d *usecases.ProposalDeps) { d.Availability = proposalDownAvailability{} },
		"strategy":     func(d *usecases.ProposalDeps) { d.Strategy = proposalDownStrategy{} },
	} {
		if _, err := e.proposer(adjust).Propose(context.Background(), monTue); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAMissingPolicyMeansTheRulesOfTheSiteAreSkipped(t *testing.T) {
	e := newSchedEnv(t)
	e.person("A1", "WH1")
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.open(ref)
	mon := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00")
	e.plan(mon, "PICK", 1)
	if v := e.propose(monTue); len(v.Proposed) != 1 {
		t.Fatalf("no policy: %+v", v)
	}
}

type countObserver struct{ got []repository.ProposalOutcome }

func (c *countObserver) ScheduleProposed(_ context.Context, o repository.ProposalOutcome, _ error) {
	c.got = append(c.got, o)
}

func TestTheObserverIsToldCountsAndNothingElse(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 3)
	obs := &countObserver{}
	svc := e.proposer(nil)
	svc.Observer = obs
	if _, err := svc.Propose(context.Background(), monTue); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Propose(context.Background(), usecases.ProposalCmd{Site: "WH1", From: "x", To: "y"}); err == nil {
		t.Fatal("no error")
	}
	if len(obs.got) != 2 || obs.got[0] != (repository.ProposalOutcome{Proposed: 1, Unfilled: 1}) || obs.got[1] != (repository.ProposalOutcome{}) {
		t.Fatalf("%+v", obs.got)
	}
}

func TestAServiceWithoutAPortRefusesToBuild(t *testing.T) {
	e, _ := ready(t)
	for name, adjust := range map[string]func(*usecases.ProposalDeps){
		"snapshot": func(d *usecases.ProposalDeps) { d.Snapshot = nil }, "reader": func(d *usecases.ProposalDeps) { d.Reader = nil },
		"schedules": func(d *usecases.ProposalDeps) { d.Schedules = nil }, "roster": func(d *usecases.ProposalDeps) { d.Roster = nil },
		"profiles": func(d *usecases.ProposalDeps) { d.Profiles = nil }, "rules": func(d *usecases.ProposalDeps) { d.Rules = nil },
		"availability": func(d *usecases.ProposalDeps) { d.Availability = nil }, "strategy": func(d *usecases.ProposalDeps) { d.Strategy = nil },
		"clock": func(d *usecases.ProposalDeps) { d.Clock = nil },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a service without the %s was built", name)
				}
			}()
			e.proposer(adjust)
		}()
	}
}

var _ ports.ProposalStrategy = usecases.GreedyStrategy{}

// The associate who is on the shift already and does not hold the path that day is not qualified: the reason is the qualification.
func TestAnAssociateOnTheShiftWhoIsNotQualifiedThatDayIsNoQualifiedAssociate(t *testing.T) {
	e := newSchedEnv(t)
	e.open(ref)
	shift := e.shift("WH1", "MON", "2026-12-28", "06:00", "14:00")
	e.plan(shift, "PICK", 1)
	e.person("X", "WH1")
	e.qualify("X", "PICK", "2026-12-29", "") // holds PICK from the day AFTER the shift
	if _, err := e.assign(ref, "X", shift, ""); err != nil {
		t.Fatal(err)
	}
	v := e.propose(monTue)
	if len(v.Unfilled) != 1 || v.Unfilled[0].Reason != "NO_QUALIFIED_ASSOCIATE" {
		t.Fatalf("%+v", v.Unfilled)
	}
}
