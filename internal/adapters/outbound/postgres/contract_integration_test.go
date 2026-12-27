//go:build integration

package postgres_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

// The behavioural contract the in-memory twin passes, run against a real Postgres (the event sink is the
// real outbox writer): every case
// gets its own database cloned from the migrated template, so the concurrency cases run on real
// transactions and row locks.
func TestPostgresSatisfiesTheRepositoryContract(t *testing.T) {
	repocontract.Run(t, func(t *testing.T) repocontract.Env {
		pool := newLeakSafePool(t)
		sink := newRecordingSink(t, pool)
		return repocontract.Env{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), TimeOff: postgres.NewTimeOffRepo(pool), Flex: postgres.NewFlexOfferRepo(pool), FlexSchedules: postgres.NewRosterRepo(pool), UoW: watched(t, pool), Events: sink, Idempotency: postgres.NewIdempotencyStore(pool),
			Coverage: postgres.NewCoverageProjector(pool), Requirements: postgres.NewRequirementRepo(pool), Consumed: postgres.NewConsumedEventsRepo(pool), CoverageRead: postgres.NewCoverageReader(pool),
			Adherence: postgres.NewAdherenceStore(pool), Attendance: postgres.NewAttendanceRepo(pool), AdherenceRead: postgres.NewAdherenceReader(pool),
			Proposals: postgres.NewProposalReader(pool), Snapshot: postgres.NewSnapshotReader(pool),
			Recorded: func(t *testing.T) []string { return sink.names(t) },
			Messages: sink.messages,
		}
	})
}
