package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// profileCatalogue holds the problems of the work profile. It is read before the calendar's entries: a missing
// profile is also a ports.ErrNotFound, which the calendar answers as the generic `not-found`.
//
// Status by kind: 404 a profile that is not there; 409 a state the request does not fit (the profile exists,
// the qualification is not held, the 65th name, nothing to change, a lost update); 422 a value the domain
// refuses. A refusal that depends on state a later request can change (a qualification granted later, a
// revoke that makes room) is RETRYABLE; one that is a function of the request and a clock that only moves
// forward, or of a profile that is never deleted, is FINAL.
var profileCatalogue = []catalogueEntry{
	// A profile is registered by a later request: RETRYABLE.
	{usecases.ErrProfileNotFound, entry(404, "profile-not-found", "Work profile not found"), replayRetryable},

	// No route deletes a profile, so an associate that has one keeps it for ever: FINAL.
	{profile.ErrProfileExists, entry(409, "profile-exists", "A work profile for that associate already exists"), replayFinal},
	// Another request can grant the qualification, or revoke it.
	{profile.ErrQualificationNotHeld, entry(409, "qualification-not-held", "The associate does not hold that qualification"), replayRetryable},
	// A revoke makes room; the detail says how many of the held qualifications have expired.
	{profile.ErrTooManyQualifications, entry(409, "too-many-qualifications", "The profile already holds the most qualifications it can"), replayRetryable},
	{profile.ErrNoChange, entry(409, "no-change", "The profile already has that state"), replayRetryable},

	// The clock only moves forward: a window that has ended stays ended.
	{profile.ErrQualificationExpired, entry(422, "qualification-expired", "The qualification has already expired"), replayFinal},
	{profile.ErrInvalidQualificationWindow, entry(422, "invalid-qualification-window", "The qualification window is invalid"), replayFinal},
	{profile.ErrInvalidEmploymentType, entry(422, "invalid-employment-type", "Employment type is invalid"), replayFinal},
	{profile.ErrInvalidContractedMinutes, entry(422, "invalid-contracted-minutes", "Contracted weekly minutes are invalid"), replayFinal},
	{profile.ErrEngagementEndRequired, entry(422, "engagement-end-required", "An agency profile needs an engagement end date"), replayFinal},
	{profile.ErrEngagementEndForbidden, entry(422, "engagement-end-forbidden", "An employee profile has no engagement end date"), replayFinal},
	{shared.ErrInvalidAssociateId, entry(422, "invalid-associate-id", "Associate id is invalid"), replayFinal},
	{shared.ErrInvalidQualificationName, entry(422, "invalid-qualification-name", "Qualification name is invalid"), replayFinal},
}
