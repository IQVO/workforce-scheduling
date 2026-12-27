package postgres

import "github.com/claudioed/workforce-scheduling/internal/application/ports"

// Compile-time proof the pgx adapters implement the outbound ports.
var (
	_ ports.PatternRepo       = (*PatternRepo)(nil)
	_ ports.ShiftRepo         = (*ShiftRepo)(nil)
	_ ports.ProfileRepo       = (*ProfileRepo)(nil)
	_ ports.RulePolicyRepo    = (*RulePolicyRepo)(nil)
	_ ports.ScheduleRepo      = (*ScheduleRepo)(nil)
	_ ports.RosterFacts       = (*RosterRepo)(nil)
	_ ports.TimeOffRepo       = (*TimeOffRepo)(nil)
	_ ports.FlexOfferRepo     = (*FlexOfferRepo)(nil)
	_ ports.FlexSchedules     = (*RosterRepo)(nil)
	_ ports.UnitOfWork        = (*UnitOfWork)(nil)
	_ ports.IdempotencyStore  = (*IdempotencyStore)(nil)
	_ ports.EventSink         = (*OutboxWriter)(nil)
	_ ports.OutboxRetention   = (*OutboxStore)(nil)
	_ ports.CoverageProjector = (*CoverageProjector)(nil)
	_ ports.RequirementCopy   = (*RequirementRepo)(nil)
	_ ports.ConsumedEvents    = (*ConsumedEventsRepo)(nil)
	_ ports.CoverageReader    = (*CoverageReader)(nil)
	_ ports.AdherenceStore    = (*AdherenceStore)(nil)
	_ ports.AttendanceCopy    = (*AttendanceRepo)(nil)
	_ ports.AdherenceReader   = (*AdherenceReader)(nil)
	_ ports.ProposalReader    = (*ProposalReader)(nil)
	_ ports.ReadSnapshot      = (*SnapshotReader)(nil)
)
