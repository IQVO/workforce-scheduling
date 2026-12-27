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
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// cutWorld is six qualified associates of WH1: the three with the lowest ids already work two shifts in the window, the other
// three work nothing. One gap of one head on the third day.
func cutWorld(t *testing.T, heads int) (*senv, []string) {
	e := newSchedEnv(t)
	e.open(ref)
	e.policy(func(c *usecases.SetWorkRulesCmd) {
		c.MinRestMinutes, c.MaxWeeklyMinutes, c.MaxConsecutiveDays = 0, 2400, 7
	})
	who := e.people("P", 6, "PICK")
	busy1 := e.shift("WH1", "B1", "2026-12-28", "06:00", "14:00")
	busy2 := e.shift("WH1", "B2", "2026-12-29", "06:00", "14:00")
	target := e.shift("WH1", "T", "2026-12-30", "06:00", "14:00")
	for _, p := range who[:3] {
		e.mustAssign(ref, p, busy1)
		e.mustAssign(ref, p, busy2)
	}
	e.plan(target, "PICK", heads)
	return e, who
}

var cutWindow = usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-30"}

func cutAt(n int) func(*usecases.ProposalDeps) {
	return func(d *usecases.ProposalDeps) { d.Limits = usecases.ProposalLimits{Candidates: n} }
}

// The cut is made after the ranking: with the pool cut to 3 of 6 the proposal still picks an associate with no minutes in the
// window, not one of the three lowest ids that work two shifts. When the gap was filled from the top of the ranking the answer is
// the uncut one and it is not truncated; when a head needs an associate at or above the floor of what was left out, it says so.
func TestTheCutIsMadeAfterTheRankingAndTruncatedMeansTheAnswerCouldDiffer(t *testing.T) {
	e, who := cutWorld(t, 1)
	full, cut := e.propose(cutWindow), mustPropose(t, e, cutAt(3), cutWindow)
	if got := assigned(cut); !slices.Equal(got, assigned(full)) || len(got) != 1 || cut.Proposed[0].AssociateId != who[3] || cut.Truncated || full.Truncated {
		t.Fatalf("cut to 3: %v truncated %v; uncut: %v truncated %v; fairness says %s", got, cut.Truncated, assigned(full), full.Truncated, who[3])
	}
	e, _ = cutWorld(t, 4)
	full, cut = e.propose(cutWindow), mustPropose(t, e, cutAt(3), cutWindow)
	if !cut.Truncated || len(cut.Proposed) != 3 || len(full.Proposed) != 4 || cut.Unfilled[0].Missing != 1 {
		t.Fatalf("a fourth head needs an associate who works two shifts already: %v / %v / truncated %v", assigned(cut), assigned(full), cut.Truncated)
	}
}

func mustPropose(t *testing.T, e *senv, adjust func(*usecases.ProposalDeps), cmd usecases.ProposalCmd) views.ProposalView {
	t.Helper()
	v, err := e.proposer(adjust).Propose(context.Background(), cmd)
	must(t, err)
	return v
}

// More qualified associates than the cap is a refusal that names the bound, never a quiet cut; the cap itself is allowed.
func TestMoreQualifiedAssociatesThanTheCapIsRefusedAndTheCapItselfIsNot(t *testing.T) {
	e, _ := cutWorld(t, 1)
	_, err := e.proposer(func(d *usecases.ProposalDeps) { d.Limits.Qualified = 5 }).Propose(context.Background(), cutWindow)
	if !errors.Is(err, usecases.ErrProposalTooLarge) || err.Error() == usecases.ErrProposalTooLarge.Error() {
		t.Fatalf("%v: the refusal says which bound", err)
	}
	if v := mustPropose(t, e, func(d *usecases.ProposalDeps) { d.Limits.Qualified = 6 }, cutWindow); len(v.Proposed) != 1 {
		t.Fatalf("%+v", v)
	}
	if repository.MaxMinutesAssociates != proposal.MaxQualified {
		t.Fatalf("the reader takes %d ids and a proposal reads up to %d", repository.MaxMinutesAssociates, proposal.MaxQualified)
	}
}

type minutesCounter struct {
	ports.ProposalReader
	n propTally
}

func (c minutesCounter) Minutes(ctx context.Context, who []shared.AssociateId, from, to shared.LocalDate) (map[shared.AssociateId]int, error) {
	c.n["Minutes"]++
	if !slices.IsSorted(who) {
		c.n["unsortedMinutes"]++
	}
	return c.ProposalReader.Minutes(ctx, who, from, to)
}

// The minutes of every qualified associate are ONE read whatever their number, with the ids in order, and the facts are read for
// the ones kept only.
func TestTheMinutesOfTheQualifiedAreOneReadWhateverTheirNumber(t *testing.T) {
	count := func(n int) propTally {
		e, sh := ready(t)
		e.people("P", n, "PICK")
		e.plan(sh["mon"], "PICK", 2)
		got := propTally{}
		mustPropose(t, e, func(d *usecases.ProposalDeps) {
			d.Reader = minutesCounter{propCountingReader{d.Reader, got}, got}
			d.Roster = propCountingRoster{d.Roster, got}
			d.Limits.Candidates = 4
		}, monTue)
		return got
	}
	small, large := count(5), count(300)
	if fmt.Sprint(small) != fmt.Sprint(large) || small["Minutes"] != 1 || small["unsortedMinutes"] != 0 || small["Bookings"] != 1 {
		t.Fatalf("5 qualified %v, 300 qualified %v", small, large)
	}
}

// The availability port is asked once for each associate whose facts are read, which is the ones kept (a cost of the port the
// roster shares: ADR 0020 decision 20). This pins the behaviour of the adapter that ships, which answers in-process; a calendar
// adapter that makes a call for each answer must first make the port a bulk read.
func TestTheAvailabilityPortIsAskedOncePerCandidateKept(t *testing.T) {
	for _, kept := range []int{2, 4, 6} {
		e, sh := ready(t)
		e.people("P", 6, "PICK")
		e.plan(sh["mon"], "PICK", 1)
		mustPropose(t, e, cutAt(kept), monTue)
		if got := len(e.avail.calls); got != kept {
			t.Errorf("%d kept, the availability port was asked %d times: %v", kept, got, e.avail.calls)
		}
	}
}

// A refusal of the roster that the proposal was not taught fails the request, and the observer counts it as such.
func TestAnUnclassifiedRefusalFailsTheProposalAndIsCounted(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	e.plan(sh["mon"], "PICK", 1)
	obs := &countObserver{}
	svc := e.proposer(func(d *usecases.ProposalDeps) { d.Strategy = failingStrategy{proposal.ErrUnclassifiedRefusal} })
	svc.Observer = obs
	if _, err := svc.Propose(context.Background(), monTue); !errors.Is(err, proposal.ErrUnclassifiedRefusal) {
		t.Fatalf("%v", err)
	}
	if len(obs.got) != 1 || !obs.got[0].Unclassified {
		t.Fatalf("%+v", obs.got)
	}
}

type failingStrategy struct{ err error }

func (f failingStrategy) Propose(context.Context, proposal.Input) (proposal.Output, error) {
	return proposal.Output{}, f.err
}

// A context that ends stops the proposal and its error is what comes back.
func TestACancelledRequestStopsTheProposal(t *testing.T) {
	e, sh := ready(t)
	e.people("P", 3, "PICK")
	e.plan(sh["mon"], "PICK", 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.proposer(nil).Propose(ctx, monTue); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// The minutes of every qualified associate decide the cut, not the minutes of the ones with the lowest ids: P4 and P5 work more
// than P1 to P3 and P6 works nothing, so two heads go to P6 and P1 whether the pool is cut to three or not.
func TestTheMinutesOfEveryQualifiedAssociateDecideTheCut(t *testing.T) {
	e, who := cutWorld(t, 2)
	for i, day := range []string{"2026-12-28", "2026-12-29", "2026-12-30"} {
		x := e.shift("WH1", fmt.Sprintf("X%d", i), day, "15:00", "23:00")
		for _, p := range who[3:5] {
			e.mustAssign(ref, p, x)
		}
	}
	ids := func(v views.ProposalView) []string {
		var out []string
		for _, p := range v.Proposed {
			out = append(out, p.AssociateId)
		}
		return out
	}
	full, cut := e.propose(cutWindow), mustPropose(t, e, cutAt(3), cutWindow)
	want := []string{who[5], who[0]}
	if !slices.Equal(ids(cut), want) || !slices.Equal(ids(full), want) {
		t.Fatalf("cut to 3: %v, uncut: %v, want %v", ids(cut), ids(full), want)
	}
}
