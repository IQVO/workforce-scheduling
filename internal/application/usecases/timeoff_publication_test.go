package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// crowdedRoster says an associate holds 150 published assignments inside any window and lists the first 100.
type crowdedRoster struct{ ports.RosterFacts }

func (c crowdedRoster) PublishedAssignments(context.Context, shared.AssociateId, timeoff.Window, int) ([]timeoff.AssignmentRef, int, error) {
	return make([]timeoff.AssignmentRef, timeoff.MaxListedAssignments), 150, nil
}

// The refusal of an approval carries every assignment the roster counted, not only the ones it listed.
func TestTheRefusalOfAnApprovalCarriesTheTotalTheRosterCounted(t *testing.T) {
	e := newToEnv(t)
	off := usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: e.store.TimeOff(), Roster: crowdedRoster{e.store.Roster()}, UoW: e.store, Clock: e.clock, Ids: memory.NewSeqIds(), Events: e.store})
	v := e.request(dayOff("A1"))
	_, err := off.ApproveTimeOff(context.Background(), v.Id)
	o, ok := timeoff.AsOverlapsSchedule(err)
	if !ok || o.Total != 150 || len(o.Assignments) != timeoff.MaxListedAssignments {
		t.Fatalf("approve = %v (%+v), want an overlap of 150 with 100 listed", err, o)
	}
}

// The approved time off a publication judges is read over the span of every shift of the roster, so the time off of an
// associate whose shift comes later than another's is found: a span that stopped at the earliest end would publish it.
func TestAPublicationJudgesTheTimeOffOfALaterShiftThanTheFirst(t *testing.T) {
	e := newToEnv(t)
	e.mustAssign(ref, "A1", e.sh["mon"]) // 2026-12-28 08:00-16:00
	e.mustAssign(ref, "A2", e.sh["tue"]) // 2026-12-29 08:00-16:00
	cmd := dayOff("A2")
	cmd.FromDate, cmd.ToDate = "2026-12-29", "2026-12-29" // approving over a DRAFT assignment is allowed: the draft is judged at publication
	e.approved(cmd)
	_, err := e.publish(ref)
	var np *schedule.NotPublishableError
	if !errors.As(err, &np) || np.Total != 1 || len(np.Violations) != 1 || !errors.Is(np.Violations[0].Err, schedule.ErrAssignmentInsideTimeOff) || np.Violations[0].Associate != "A2" {
		t.Fatalf("publish = %v (%+v), want one violation, A2 inside time off", err, np)
	}
}
