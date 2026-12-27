// Package composition builds what cmd/api and cmd/mcp share: the Postgres pool with its migrations and the use cases over
// the real adapters. Both binaries wire the SAME use cases onto the SAME outbox writer, so a command raised through REST
// and one raised through MCP commit their events in the same way and run the same rules. It is the only code, besides the
// cmd packages, that names an adapter and a use case together; nothing under internal/adapters, internal/application or
// internal/domain imports it, and it never imports an in-memory adapter.
package composition

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// OpenPool runs the embedded migrations against migrationsURL (databaseURL when it is empty: DDL needs a direct session
// connection when the pool sits behind a transaction pooler) and opens the pool on databaseURL.
func OpenPool(ctx context.Context, databaseURL, migrationsURL string) (*pgxpool.Pool, error) {
	if err := postgres.RunMigrations(postgres.MigrationsURL(databaseURL, migrationsURL)); err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}
	return postgres.NewPool(ctx, databaseURL)
}

// UseCases is every use case of the service over one pool, with the ports the REST handlers and the MCP tools share.
type UseCases struct {
	// Calendar runs the commands and queries of the shift calendar.
	Calendar *usecases.Service
	// Profiles runs those of the work profile.
	Profiles *usecases.ProfileService
	// Rules runs those of the work rules of a site.
	Rules *usecases.RulesService
	// Schedules runs those of the work schedules (the roster).
	Schedules *usecases.ScheduleService
	// TimeOff runs those of the time off requests.
	TimeOff *usecases.TimeOffService
	// Flex runs those of the flex offers (VET and VTO driven by the coverage gap).
	Flex *usecases.FlexService
	// Coverage answers the reads of the coverage read model.
	Coverage *usecases.CoverageService
	// Adherence answers the reads of the adherence read model.
	Adherence *usecases.AdherenceService
	// Proposals computes the proposed rosters (ADR 0020): a read-only computation, no event and no outbox row.
	Proposals *usecases.ProposalService
	// RecordLabour applies a consumed labour plan; only the process that runs the consumer calls it.
	RecordLabour *usecases.RecordLabourRequirement
	// RecordAttendance applies a consumed attendance fact and SweepAdherence judges the no shows nothing arrived for;
	// only the process that runs the consumer and the sweeper calls them.
	RecordAttendance *usecases.RecordAttendance
	SweepAdherence   *usecases.SweepAdherence
	// Idempotency and UoW back the Idempotency-Key guard of a write, whichever adapter runs it.
	Idempotency ports.IdempotencyStore
	UoW         ports.UnitOfWork
}

// NewUseCases wires the use cases over pool. The events a command raises are encoded as CloudEvents and inserted into the
// transactional outbox in the same transaction as the write; a relay publishes them afterwards (ADR 0009).
func NewUseCases(pool *pgxpool.Pool, adherenceCfg adherence.Config, clock ports.Clock) UseCases {
	uow := postgres.NewUnitOfWork(pool)
	sink := func() ports.EventSink { return postgres.NewOutboxWriter(pool, events.Encoder{}) }
	projector := usecases.NewAdherenceProjector(postgres.NewAdherenceStore(pool), sink(), adherenceCfg)
	// One closer for the three units of work that move what an offer rests on: the roster, a labour plan and the calendar (ADR 0019).
	closer := &usecases.FlexCloser{Offers: postgres.NewFlexOfferRepo(pool), Events: sink(), Observer: telemetry.NewFlexCounters()}
	schedules := observed(usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
		// The windows nobody can work apart from time off, which the roster reads through its own facts (ADR 0018): none.
		Availability: availability.NoTimeOff{}, UoW: uow, Clock: clock, Events: sink(), Coverage: postgres.NewCoverageProjector(pool), Adherence: projector, Flex: closer,
	}))
	return UseCases{
		Calendar: usecases.NewService(usecases.Deps{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), UoW: uow,
			Clock: clock, Ids: system.NewIdGenerator(), Events: sink(), Flex: closer,
		}),
		Profiles: usecases.NewProfileService(usecases.ProfileDeps{
			Profiles: postgres.NewProfileRepo(pool), UoW: uow, Clock: clock, Events: sink(),
		}),
		Rules: usecases.NewRulesService(usecases.RulesDeps{
			Rules: postgres.NewRulePolicyRepo(pool), UoW: uow, Clock: clock, Events: sink(),
		}),
		Schedules: schedules,
		Flex: usecases.NewFlexService(usecases.FlexDeps{
			Offers: postgres.NewFlexOfferRepo(pool), Roster: postgres.NewRosterRepo(pool), Finder: postgres.NewRosterRepo(pool), Schedules: schedules, Closer: closer,
			UoW: uow, Clock: clock, Ids: system.NewIdGenerator(),
		}),
		TimeOff: usecases.NewTimeOffService(usecases.TimeOffDeps{
			Requests: postgres.NewTimeOffRepo(pool), Roster: postgres.NewRosterRepo(pool), UoW: uow, Clock: clock, Ids: system.NewIdGenerator(), Events: sink(),
		}),
		Coverage:  usecases.NewCoverageService(postgres.NewCoverageReader(pool)),
		Adherence: usecases.NewAdherenceService(postgres.NewAdherenceReader(pool)),
		Proposals: proposed(usecases.NewProposalService(usecases.ProposalDeps{
			Snapshot: postgres.NewSnapshotReader(pool), Reader: postgres.NewProposalReader(pool), Schedules: postgres.NewScheduleRepo(pool),
			Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
			Availability: availability.NoTimeOff{}, Strategy: usecases.GreedyStrategy{}, Clock: clock,
		})),
		RecordLabour: &usecases.RecordLabourRequirement{
			Requirements: postgres.NewRequirementRepo(pool), Consumed: postgres.NewConsumedEventsRepo(pool), Coverage: postgres.NewCoverageProjector(pool),
			UoW: uow, Clock: clock, Events: sink(), Flex: closer,
		},
		RecordAttendance: &usecases.RecordAttendance{
			Attendance: postgres.NewAttendanceRepo(pool), Consumed: postgres.NewConsumedEventsRepo(pool), Adherence: projector, UoW: uow, Clock: clock,
		},
		SweepAdherence: &usecases.SweepAdherence{Store: postgres.NewAdherenceStore(pool), Events: sink(), UoW: uow, Clock: clock, Config: adherenceCfg},
		Idempotency:    postgres.NewIdempotencyStore(pool),
		UoW:            uow,
	}
}

// observed attaches the business counters to the schedule service both binaries share.
func observed(s *usecases.ScheduleService) *usecases.ScheduleService {
	s.Observer = telemetry.NewScheduleCounters()
	return s
}

// proposed attaches the business counter to the proposal service.
func proposed(s *usecases.ProposalService) *usecases.ProposalService {
	s.Observer = telemetry.NewProposalCounters()
	return s
}
