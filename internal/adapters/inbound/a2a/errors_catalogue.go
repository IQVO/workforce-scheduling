package a2a

import (
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// catalogueEntry is one typed error a read can meet, the status and slug of the REST problem for the same error and the text of
// the answer. The text is this adapter's: the message of the error is never copied into an answer.
type catalogueEntry struct {
	target error
	status int
	slug   string
	title  string
	detail string
}

// problemCatalogue holds the typed errors the seven reads can answer, in the REST adapter's match order: the specific miss
// before the generic one it also is (every miss wraps ports.ErrNotFound). TestEveryProblemOfTheAgentHasTheTargetAndStatusOfItsRESTTwin
// reads the REST catalogue's source and fails when a status or a slug differs between the two surfaces.
var problemCatalogue = []catalogueEntry{
	{usecases.ErrInvalidListQuery, 400, "invalid-list-query", "Limit, status, cursor or filter is invalid", "a filter of the call is not one the read accepts (status values, a date range from before to)"},

	{shared.ErrInvalidAssociateId, 422, "invalid-associate-id", "Associate id is invalid", "associateId is not a valid associate id"},
	{shared.ErrInvalidQualificationName, 422, "invalid-qualification-name", "Qualification name is invalid", "pathId is not a valid process path name"},
	{shared.ErrInvalidSiteCode, 422, "invalid-site-code", "Site code is invalid", "site is not a valid site code"},
	{shared.ErrInvalidLocalDate, 422, "invalid-local-date", "Date is invalid", "a date must be written YYYY-MM-DD and be a real day"},
	{schedule.ErrInvalidPeriod, 422, "invalid-period", "The period of the work schedule is invalid", "a work schedule covers 1 to 42 days, from before to"},
	{timeoff.ErrInvalidId, 422, "invalid-time-off-id", "The time off id is invalid", "timeOffId is not a valid time off request id"},
	{flex.ErrInvalidId, 422, "invalid-flex-offer-id", "The flex offer id is invalid", "flexOfferId is not a valid flex offer id"},

	{usecases.ErrScheduleNotFound, 404, "work-schedule-not-found", "Work schedule not found", "the site has no work schedule for exactly that period"},
	{usecases.ErrTimeOffNotFound, 404, "time-off-not-found", "Time off request not found", "no time off request has that id"},
	{usecases.ErrFlexOfferNotFound, 404, "flex-offer-not-found", "Flex offer not found", "no flex offer has that id"},
	{ports.ErrNotFound, 404, "not-found", "Not found", "what the read asked for does not exist"},
}
