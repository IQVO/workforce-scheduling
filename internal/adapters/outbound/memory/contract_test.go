package memory_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

func TestMemoryStoreSatisfiesTheRepositoryContract(t *testing.T) {
	repocontract.Run(t, newEnv)
}

func newEnv(t *testing.T) repocontract.Env {
	t.Helper()
	s := memory.NewStore()
	return repocontract.Env{
		Patterns: s.Patterns(), Shifts: s.Shifts(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Schedules: s.Schedules(), Roster: s.Roster(), TimeOff: s.TimeOff(), Flex: s.FlexOffers(), FlexSchedules: s.FlexSchedules(), UoW: s, Events: s, Idempotency: s.Idempotency(),
		Coverage: s.Coverage(), Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), CoverageRead: s.CoverageReader(),
		Adherence: s.Adherence(), Attendance: s.AttendanceCopy(), AdherenceRead: s.AdherenceReader(), Proposals: s.ProposalReader(), Snapshot: s,
		Recorded: func(*testing.T) []string { return s.EventNames() },
		Messages: func(*testing.T) []events.Message { return s.Messages() },
	}
}
