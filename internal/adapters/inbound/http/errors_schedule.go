package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// scheduleCatalogue holds the problems of the work schedule. It is read before the calendar's entries: a missing
// schedule is also a ports.ErrNotFound, which the calendar answers as the generic `not-found`. A missing shift or
// profile is the generic miss too (the use case wraps ports.ErrNotFound for the shift and the domain says
// `no-work-profile` for the associate).
//
// Status by kind: 404 a schedule that is not there; 409 a state the request does not fit (the schedule or the
// assignment is there or is not, the associate is already booked, a lost update); 422 a rule the assignment would
// break or a value the domain refuses. No route deletes a schedule and a published one stays published, so those
// answers are FINAL; every rule an assignment can break depends on state a later request can change (a profile
// contract, a qualification, the calendar, another schedule), so those are RETRYABLE; a shift's site and day never
// change, so the two refusals that are a function of the shift alone are FINAL.
var scheduleCatalogue = []catalogueEntry{
	{usecases.ErrScheduleNotFound, entry(404, "work-schedule-not-found", "Work schedule not found"), replayRetryable},

	{schedule.ErrScheduleExists, entry(409, "schedule-exists", "A work schedule with that site and period already exists"), replayFinal},
	{schedule.ErrScheduleOverlaps, entry(409, "schedule-period-overlaps", "The period overlaps another work schedule of the site"), replayFinal},
	{schedule.ErrAlreadyPublished, entry(409, "schedule-already-published", "The work schedule is already published"), replayFinal},
	{schedule.ErrAlreadyAssigned, entry(409, "already-assigned", "The associate is already assigned to that shift"), replayRetryable},
	{schedule.ErrNotAssigned, entry(409, "not-assigned", "The associate is not assigned to that shift"), replayRetryable},
	{schedule.ErrTooManyAssignments, entry(409, "too-many-assignments", "The work schedule already holds the most assignments it can"), replayRetryable},
	{schedule.ErrDoubleBooked, entry(409, "associate-double-booked", "The associate is booked on an overlapping shift"), replayRetryable},

	{schedule.ErrNotPublishable, entry(422, "schedule-not-publishable", "The work schedule breaks the scheduling rules"), replayRetryable},
	{schedule.ErrNoProfile, entry(422, "no-work-profile", "The associate has no work profile"), replayRetryable},
	{schedule.ErrShiftNotSchedulable, entry(422, "shift-not-schedulable", "The shift is cancelled"), replayRetryable},
	{schedule.ErrShiftOutsideSite, entry(422, "shift-outside-site", "The shift belongs to another site than the schedule"), replayFinal},
	{schedule.ErrShiftOutsidePeriod, entry(422, "shift-outside-period", "The shift lies outside the period of the schedule"), replayFinal},
	{schedule.ErrHomeSiteMismatch, entry(422, "home-site-mismatch", "The associate is based at another site"), replayRetryable},
	{schedule.ErrQualificationMissing, entry(422, "qualification-missing", "The associate does not hold the qualification of the intended path"), replayRetryable},
	{schedule.ErrAssociateUnavailable, entry(422, "associate-unavailable", "The associate is unavailable during the shift"), replayRetryable},
	{schedule.ErrAssignmentInsideTimeOff, entry(422, "assignment-inside-time-off", "The shift overlaps approved time off of the associate"), replayRetryable},
	{schedule.ErrRestRule, entry(422, "rest-rule-broken", "Less than the minimum rest lies between two shifts of the associate"), replayRetryable},
	{schedule.ErrWeeklyMinutes, entry(422, "weekly-minutes-exceeded", "The associate would work more than the maximum minutes of the week"), replayRetryable},
	{schedule.ErrConsecutiveDays, entry(422, "consecutive-days-exceeded", "The associate would work more than the maximum consecutive days"), replayRetryable},
	{schedule.ErrInvalidPeriod, entry(422, "invalid-period", "The period of the work schedule is invalid"), replayFinal},

	// The refusals of a schedule proposal. The proposal is a read that is not stored under a key, so the class is not read by any
	// middleware; the entries say what the answer depends on all the same: the schedules and the gaps a later request can change.
	{usecases.ErrProposalWindowTooLong, entry(422, "proposal-window-too-long", "The window of a proposal is longer than 14 days"), replayFinal},
	{usecases.ErrProposalWindowSpansSchedules, entry(422, "proposal-window-spans-schedules", "The window must lie inside one work schedule of the site"), replayRetryable},
	{usecases.ErrProposalTooManyGaps, entry(422, "proposal-too-many-gaps", "The window holds more open gaps than a proposal takes"), replayRetryable},
	{usecases.ErrProposalTooLarge, entry(422, "proposal-too-large", "More associates are qualified than a proposal reads"), replayRetryable},
	{usecases.ErrProposalTooManyPaths, entry(422, "proposal-too-many-paths", "A proposal names at most 20 paths"), replayFinal},
}
