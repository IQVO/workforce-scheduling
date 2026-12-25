package mcp

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Errors the adapter raises about the call itself (the REST adapter's own problems, in tool vocabulary).
var (
	errKeyRequired = errors.New("idempotency_key is required: send a unique value per logical publication")
	errKeyInvalid  = errors.New("idempotency_key must be 1 to 128 printable ASCII characters")
	errKeyReused   = errors.New("the idempotency_key was already used with different arguments (site, from or to)")
)

// catalogueEntry is one typed error, the slug of its REST problem, the HTTP status the REST adapter answers it with (the
// stored answers of the two surfaces read alike) and its replay class (docs/idempotency-replay-classes.md).
type catalogueEntry struct {
	target error
	slug   string
	status int
	class  replayClass
}

// errorCatalogue names each typed error a tool can meet with the slug, status and class the REST adapter gives the same
// problem, in the same match order (internal/adapters/inbound/http/errors*.go): the request itself, the work profile,
// the work rules, the work schedule, the coverage and the calendar. replay_class_internal_test.go holds the two
// catalogues to each other, so a class changed on one side and not the other fails there.
var errorCatalogue = []catalogueEntry{
	{errKeyRequired, "idempotency-key-required", 400, replayFinal},
	{errKeyInvalid, "idempotency-key-invalid", 400, replayFinal},
	{errKeyReused, "idempotency-key-reused", 409, replayFinal},
	{shared.ErrInvalidInitiator, "invalid-initiator", 422, replayFinal},
	{usecases.ErrInvalidListQuery, "invalid-list-query", 400, replayFinal},

	{usecases.ErrProfileNotFound, "profile-not-found", 404, replayRetryable},
	{shared.ErrInvalidAssociateId, "invalid-associate-id", 422, replayFinal},
	{shared.ErrInvalidQualificationName, "invalid-qualification-name", 422, replayFinal},

	{usecases.ErrRulesNotFound, "work-rules-not-found", 404, replayRetryable},

	{usecases.ErrScheduleNotFound, "work-schedule-not-found", 404, replayRetryable},
	{schedule.ErrScheduleExists, "schedule-exists", 409, replayFinal},
	{schedule.ErrScheduleOverlaps, "schedule-period-overlaps", 409, replayFinal},
	{schedule.ErrAlreadyPublished, "schedule-already-published", 409, replayFinal},
	{schedule.ErrAlreadyAssigned, "already-assigned", 409, replayRetryable},
	{schedule.ErrNotAssigned, "not-assigned", 409, replayRetryable},
	{schedule.ErrTooManyAssignments, "too-many-assignments", 409, replayRetryable},
	{schedule.ErrDoubleBooked, "associate-double-booked", 409, replayRetryable},
	{schedule.ErrNotPublishable, "schedule-not-publishable", 422, replayRetryable},
	{schedule.ErrNoProfile, "no-work-profile", 422, replayRetryable},
	{schedule.ErrShiftNotSchedulable, "shift-not-schedulable", 422, replayRetryable},
	{schedule.ErrShiftOutsideSite, "shift-outside-site", 422, replayFinal},
	{schedule.ErrShiftOutsidePeriod, "shift-outside-period", 422, replayFinal},
	{schedule.ErrHomeSiteMismatch, "home-site-mismatch", 422, replayRetryable},
	{schedule.ErrQualificationMissing, "qualification-missing", 422, replayRetryable},
	{schedule.ErrAssociateUnavailable, "associate-unavailable", 422, replayRetryable},
	{schedule.ErrAssignmentInsideTimeOff, "assignment-inside-time-off", 422, replayRetryable},
	{schedule.ErrRestRule, "rest-rule-broken", 422, replayRetryable},
	{schedule.ErrWeeklyMinutes, "weekly-minutes-exceeded", 422, replayRetryable},
	{schedule.ErrConsecutiveDays, "consecutive-days-exceeded", 422, replayRetryable},
	{schedule.ErrInvalidPeriod, "invalid-period", 422, replayFinal},

	{usecases.ErrCoverageNotFound, "coverage-not-found", 404, replayRetryable},

	{ports.ErrNotFound, "not-found", 404, replayRetryable},
	{calendar.ErrConcurrentUpdate, "concurrent-update", 409, replayRetryable},
	{calendar.ErrInvalidRange, "invalid-range", 422, replayFinal},
	{shared.ErrInvalidSiteCode, "invalid-site-code", 422, replayFinal},
	{shared.ErrInvalidShiftCode, "invalid-shift-code", 422, replayFinal},
	{shared.ErrInvalidScheduledShiftId, "invalid-scheduled-shift-id", 422, replayFinal},
	{shared.ErrInvalidLocalDate, "invalid-local-date", 422, replayFinal},
}
