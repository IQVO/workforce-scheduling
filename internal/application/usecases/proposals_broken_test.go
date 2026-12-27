package usecases_test

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// monLength is the length of the shift "mon" of ready().
const monLength = 8 * time.Hour

type proposalDownSnapshot struct{}

func (proposalDownSnapshot) ReadSnapshot(context.Context, func(context.Context) error) error {
	return errBoom
}

type proposalDownReader struct {
	ports.ProposalReader
	fail string
}

func (b proposalDownReader) SchedulesOverlapping(ctx context.Context, site shared.SiteCode, from, to shared.LocalDate, limit int) ([]schedule.ScheduleKey, error) {
	if b.fail == "SchedulesOverlapping" {
		return nil, errBoom
	}
	return b.ProposalReader.SchedulesOverlapping(ctx, site, from, to, limit)
}

func (b proposalDownReader) OpenGaps(ctx context.Context, q repository.GapQuery) ([]proposal.Gap, error) {
	if b.fail == "OpenGaps" {
		return nil, errBoom
	}
	return b.ProposalReader.OpenGaps(ctx, q)
}

func (b proposalDownReader) Candidates(ctx context.Context, q repository.CandidateQuery) (repository.CandidatePool, error) {
	if b.fail == "Candidates" {
		return repository.CandidatePool{}, errBoom
	}
	return b.ProposalReader.Candidates(ctx, q)
}

type proposalDownScheduleRead struct{ ports.ScheduleRepo }

func (proposalDownScheduleRead) Get(context.Context, schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	return nil, errBoom
}

type proposalDownRoster struct {
	ports.RosterFacts
	fail string
}

func (b proposalDownRoster) Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	if b.fail == "Shifts" {
		return nil, errBoom
	}
	return b.RosterFacts.Shifts(ctx, ids)
}

func (b proposalDownRoster) Bookings(ctx context.Context, who []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error) {
	if b.fail == "Bookings" {
		return nil, errBoom
	}
	return b.RosterFacts.Bookings(ctx, who, from, to, except)
}

func (b proposalDownRoster) ApprovedTimeOff(ctx context.Context, who []shared.AssociateId, from, to time.Time) (map[shared.AssociateId][]schedule.Window, error) {
	if b.fail == "ApprovedTimeOff" {
		return nil, errBoom
	}
	return b.RosterFacts.ApprovedTimeOff(ctx, who, from, to)
}

type proposalDownProfiles struct{ ports.ProfileRepo }

func (proposalDownProfiles) GetMany(context.Context, []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	return nil, errBoom
}

type proposalDownRules struct{ ports.RulePolicyRepo }

func (proposalDownRules) Get(context.Context, shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return nil, errBoom
}

type proposalDownAvailability struct{}

func (proposalDownAvailability) Blocked(context.Context, shared.AssociateId, time.Time, time.Time) ([]schedule.Window, error) {
	return nil, errBoom
}

type proposalDownStrategy struct{}

func (proposalDownStrategy) Propose(context.Context, proposal.Input) (proposal.Output, error) {
	return proposal.Output{}, errBoom
}
