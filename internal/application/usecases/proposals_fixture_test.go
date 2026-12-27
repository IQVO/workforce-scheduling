package usecases_test

import (
	"context"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// proposer is the proposal service over the twin of the environment, with the ports adjusted.
func (e *senv) proposer(adjust func(*usecases.ProposalDeps)) *usecases.ProposalService {
	s := e.store
	d := usecases.ProposalDeps{
		Snapshot: s, Reader: s.ProposalReader(), Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(),
		Availability: e.avail, Strategy: usecases.GreedyStrategy{}, Clock: e.clock,
	}
	if adjust != nil {
		adjust(&d)
	}
	return usecases.NewProposalService(d)
}

// monTue is the days of the shifts "mon" and "tue" of ready().
var monTue = usecases.ProposalCmd{Site: "WH1", From: "2026-12-28", To: "2026-12-29"}

func (e *senv) propose(cmd usecases.ProposalCmd) views.ProposalView {
	e.t.Helper()
	v, err := e.proposer(nil).Propose(context.Background(), cmd)
	must(e.t, err)
	return v
}

// plan records a labour plan of heads for the shift and the path, each at a version of its own.
func (e *senv) plan(shift, path string, heads int) {
	e.t.Helper()
	e.planVersion++
	r := planFor(shift, path, heads, int64(e.planVersion))
	r.Key.ShiftId = "PLAN-" + shift // one plan for each shift and path: the key of a plan is the shift id the planner knows it by
	_, err := e.record(fmt.Sprintf("evt-plan-%d", e.planVersion), r)
	must(e.t, err)
}

// people registers n associates of WH1 who hold the path, named by prefix and number.
func (e *senv) people(prefix string, n int, path string) []string {
	e.t.Helper()
	var out []string
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%s%03d", prefix, i)
		e.person(id, "WH1")
		e.qualify(id, path, "2026-01-01", "")
		out = append(out, id)
	}
	return out
}

func assigned(v views.ProposalView) []string {
	var out []string
	for _, p := range v.Proposed {
		out = append(out, p.AssociateId+">"+p.ScheduledShiftId+"/"+p.IntendedPath)
	}
	return out
}

// applyAll adds every proposed assignment through the roster's own command, in the order proposed.
func (e *senv) applyAll(v views.ProposalView) {
	e.t.Helper()
	for _, p := range v.Proposed {
		if _, err := e.assign(usecases.ScheduleRef{Site: v.Site, From: v.ScheduleFrom, To: v.ScheduleTo}, p.AssociateId, p.ScheduledShiftId, p.IntendedPath); err != nil {
			e.t.Fatalf("the roster refuses the proposed %+v: %v", p, err)
		}
	}
}

// counting wrappers: how many reads the proposal makes of each port.
type propTally map[string]int

type propCountingRoster struct {
	ports.RosterFacts
	n propTally
}

func (c propCountingRoster) Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	c.n["Shifts"]++
	return c.RosterFacts.Shifts(ctx, ids)
}

func (c propCountingRoster) Bookings(ctx context.Context, who []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error) {
	c.n["Bookings"]++
	return c.RosterFacts.Bookings(ctx, who, from, to, except)
}

type propCountingProfiles struct {
	ports.ProfileRepo
	n propTally
}

func (c propCountingProfiles) GetMany(ctx context.Context, ids []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	c.n["GetMany"]++
	return c.ProfileRepo.GetMany(ctx, ids)
}

type propCountingReader struct {
	ports.ProposalReader
	n propTally
}

func (c propCountingReader) OpenGaps(ctx context.Context, q repository.GapQuery) ([]proposal.Gap, error) {
	c.n["OpenGaps"]++
	return c.ProposalReader.OpenGaps(ctx, q)
}

func (c propCountingReader) Candidates(ctx context.Context, q repository.CandidateQuery) (repository.CandidatePool, error) {
	c.n["Candidates"]++
	return c.ProposalReader.Candidates(ctx, q)
}
