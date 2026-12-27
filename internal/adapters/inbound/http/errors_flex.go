package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// flexCatalogue holds the problems of the flex offers. It is read before the calendar's entries: a missing offer is also a
// ports.ErrNotFound, which the calendar answers as the generic `not-found`. The refusal of an acceptance by the roster is not
// here: a VET acceptance that breaks a rule of an assignment answers the slug and the 422 of that rule, from the schedule's
// catalogue, and leaves the offer as it was (ADR 0019).
//
// Status by kind: 404 an offer that is not there; 409 a state the request does not fit (the offer is not open, its window is not
// running, the key holds an open offer, the coverage shows no gap or surplus or less than the heads asked, no published schedule
// holds the shift, the associate is not on the shift of a VTO); 422 a value the domain refuses.
//
// FINAL: the legal transitions only go forward, a cancelled shift stays cancelled, and a value problem is a function of the request. RETRYABLE: the coverage, the
// roster and the offers change under a request, and nothing was committed.
var flexCatalogue = []catalogueEntry{
	{usecases.ErrFlexOfferNotFound, entry(404, "flex-offer-not-found", "Flex offer not found"), replayRetryable},

	{flex.ErrIllegalTransition, entry(409, "flex-offer-not-open", "The flex offer is not open"), replayFinal},
	{flex.ErrOutsideWindow, entry(409, "flex-offer-outside-window", "The flex offer is not open at this time"), replayRetryable},
	{flex.ErrOpenOfferExists, entry(409, "flex-offer-exists", "An open flex offer already holds that shift and path"), replayRetryable},
	{flex.ErrNoGap, entry(409, "no-coverage-gap", "The coverage of the shift and path has no open gap"), replayRetryable},
	{flex.ErrNoSurplus, entry(409, "no-coverage-surplus", "The coverage of the shift and path has no surplus"), replayRetryable},
	{flex.ErrHeadsAboveCap, entry(409, "flex-heads-above-coverage", "The heads exceed what the coverage allows"), replayRetryable},
	{flex.ErrNotScheduled, entry(409, "associate-not-scheduled", "The associate is not scheduled on that shift and path"), replayRetryable},
	{flex.ErrScheduleNotPublished, entry(409, "flex-schedule-not-published", "No published schedule holds the shift"), replayRetryable},

	{flex.ErrShiftCancelled, entry(422, "flex-shift-cancelled", "The shift is cancelled"), replayFinal},
	{flex.ErrSiteMismatch, entry(422, "flex-site-mismatch", "The shift belongs to another site than the offer"), replayFinal},
	{flex.ErrWindowAfterShift, entry(422, "flex-window-after-shift", "The window ends after the shift allows"), replayFinal},
	{flex.ErrInvalidWindow, entry(422, "invalid-flex-window", "The window of the flex offer is invalid"), replayFinal},
	{flex.ErrInvalidKind, entry(422, "invalid-flex-kind", "The kind of the flex offer is not VET or VTO"), replayFinal},
	{flex.ErrInvalidReason, entry(422, "invalid-flex-reason", "The reason of the flex offer is not one of the codes of its kind"), replayFinal},
	{flex.ErrInvalidHeads, entry(422, "invalid-flex-heads", "The heads of the flex offer must be from 1 to 100"), replayFinal},
	{flex.ErrInvalidId, entry(422, "invalid-flex-offer-id", "The flex offer id is invalid"), replayFinal},
}
