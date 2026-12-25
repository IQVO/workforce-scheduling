package http_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func localDay(s string) shared.LocalDate {
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

// crowded says an associate holds 150 published assignments inside any window, and lists one.
type crowded struct{ ports.RosterFacts }

func (c crowded) PublishedAssignments(context.Context, shared.AssociateId, timeoff.Window, int) ([]timeoff.AssignmentRef, int, error) {
	return []timeoff.AssignmentRef{{Site: shared.SiteCode("WH1"), From: localDay("2026-12-21"), To: localDay("2027-01-17"), ScheduledShiftId: shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5e-00000000000a")}}, 150, nil
}

// A refusal over more assignments than it lists still counts all of them.
func TestTheRefusalCountsEveryAssignmentNotOnlyTheListedOnes(t *testing.T) {
	f := rosterFixture(t)
	id := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-29")
	f.srv.TimeOff = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: f.store.TimeOff(), Roster: crowded{f.store.Roster()}, UoW: f.store, Clock: f.clock, Ids: memory.NewSeqIds(), Events: f.store})
	a := f.decideTimeOff(id, "approvals")
	if a.status != 409 || a.slug(t) != "time-off-overlaps-schedule" {
		t.Fatalf("approve = %d %s", a.status, a.body)
	}
	m := a.json(t)
	if m["assignment_count"] != 150.0 || len(m["assignments"].([]any)) != 1 {
		t.Fatalf("problem = %v, want assignment_count 150 and one listed", m)
	}
}
