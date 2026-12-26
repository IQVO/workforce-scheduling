package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// timeOffCatalogue holds the problems of the time off requests. It is read before the calendar's entries: a missing request
// is also a ports.ErrNotFound, which the calendar answers as the generic `not-found`.
//
// Status by kind: 404 a request that is not there; 409 a state the decision does not fit (the transition is not one of the
// four, and the roster still holds assignments inside the window); 422 a value the domain refuses.
//
// FINAL: the legal transitions only go forward, so a decision refused in a state is refused in every later one, and a value
// problem is a function of the request. RETRYABLE: a request is made by a later call and a published assignment is removed by
// one, so the miss and the overlap can change.
var timeOffCatalogue = []catalogueEntry{
	{usecases.ErrTimeOffNotFound, entry(404, "time-off-not-found", "Time off request not found"), replayRetryable},

	{timeoff.ErrIllegalTransition, entry(409, "illegal-time-off-transition", "The request is not in a state that allows that decision"), replayFinal},
	{timeoff.ErrOverlapsSchedule, entry(409, "time-off-overlaps-schedule", "The window holds assignments of published schedules"), replayRetryable},

	{timeoff.ErrInvalidWindow, entry(422, "invalid-time-off-window", "The window of the time off is invalid"), replayFinal},
	{timeoff.ErrInvalidReason, entry(422, "invalid-time-off-reason", "The reason of the time off is not one of the codes"), replayFinal},
	{timeoff.ErrInvalidId, entry(422, "invalid-time-off-id", "The time off id is invalid"), replayFinal},
}
