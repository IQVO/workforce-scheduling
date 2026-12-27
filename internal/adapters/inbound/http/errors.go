package http

import (
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// problemBaseURI is the namespace of this service's RFC 7807 `type` URIs.
const problemBaseURI = "https://errors.workforce-scheduling.warehouse-systems.dev/"

// problem is the fixed (status, slug, title) of one error category; the detail comes from the
// error at write time.
type problem struct {
	status     int
	slug       string
	title      string
	retryAfter string // the Retry-After header of a retryable 503
	detail     string // the fixed detail of a 5xx, which never echoes the cause
}

var internalProblem = problem{status: http.StatusInternalServerError, slug: "internal-error", title: "Internal server error", detail: "an unexpected error occurred"}

// retryable503 is a transient database refusal: a serialization failure (SQLSTATE 40001) or a
// statement that waited out its timeout (57014). The caller retries the same request.
var retryable503 = problem{
	status: http.StatusServiceUnavailable, slug: "temporarily-unavailable", title: "The request could not be completed right now; retry",
	retryAfter: "1", detail: "the database could not complete the request in time; retry the same request",
}

// Problems the adapter writes itself, before or instead of a use case.
var (
	idempotencyKeyRequired = problem{status: http.StatusBadRequest, slug: "idempotency-key-required", title: "Idempotency-Key header is required"}
	idempotencyKeyInvalid  = problem{status: http.StatusBadRequest, slug: "idempotency-key-invalid", title: "Idempotency-Key header is invalid"}
	idempotencyKeyReused   = problem{status: http.StatusConflict, slug: "idempotency-key-reused", title: "Idempotency-Key was already used with a different request"}
	notFoundResource       = problem{status: http.StatusNotFound, slug: "not-found", title: "Not found"}
	dependencyUnavailable  = problem{status: http.StatusServiceUnavailable, slug: "dependency-unavailable", title: "A runtime dependency is unavailable"}
	methodNotAllowed       = problem{status: http.StatusMethodNotAllowed, slug: "method-not-allowed", title: "Method not allowed"}
)

func entry(status int, slug, title string) problem {
	return problem{status: status, slug: slug, title: title}
}

// catalogueEntry is one typed error, its problem and the replay class of that problem: what the
// Idempotency-Key middleware does with the answer (docs/idempotency-replay-classes.md).
type catalogueEntry struct {
	err    error
	p      problem
	replay replayClass
}

// Adapter-level errors that carry their own problem.
var (
	errUnknownQueryParameter = errors.New("unknown query parameter")
	errInvalidQuery          = errors.New("query parameter is invalid")
	errInvalidPathParameter  = errors.New("path parameter is invalid")
	errInvalidShiftRequest   = errors.New("a shift request names a pattern_code or a code with its window, never both and never neither")
)

// problemCatalogue maps every typed error to its problem, in match order: the request
// itself first (400, 413, 415), then the work profile's entries (profileCatalogue; a missing profile is also a
// ports.ErrNotFound), then those of the calendar: 404 a missing resource, 409 conflicts and illegal states, 422 value rules.
// Every entry declares its replay class; an entry without one fails TestEveryCatalogueEntryDeclaresAReplayClass.
//
// FINAL: the answer is a function of the request and state that only moves one way (a shift keeps
// its natural key and a cancelled shift stays cancelled, a retired pattern stays retired, the clock
// only moves forward). RETRYABLE: the answer depends on state a later request can change. When in
// doubt the class is RETRYABLE: a refusal that rolled everything back costs nothing to run again.
var problemCatalogue = slices.Concat(requestCatalogue, profileCatalogue, rulesCatalogue, scheduleCatalogue, timeOffCatalogue, flexCatalogue, coverageCatalogue, adherenceCatalogue, calendarCatalogue)

// requestCatalogue is the request itself. It comes first: a path parameter refused by the adapter wraps the
// domain error that explains why, and the 400 must win over that error's own 422.
var requestCatalogue = []catalogueEntry{
	{errMalformedRequest, entry(400, "malformed-request-body", "Malformed request body"), replayFinal},
	{errUnknownQueryParameter, entry(400, "unknown-query-parameter", "Query parameter is not supported"), replayFinal},
	{errInvalidQuery, entry(400, "invalid-query-parameter", "Query parameter is invalid"), replayFinal},
	{errInvalidPathParameter, entry(400, "invalid-path-parameter", "Path parameter is invalid"), replayFinal},
	{usecases.ErrInvalidListQuery, entry(400, "invalid-list-query", "Limit, status, cursor or filter is invalid"), replayFinal},
	{errUnsupportedMediaType, entry(415, "unsupported-media-type", "The request body must be application/json"), replayFinal},
	{errBodyTooLarge, entry(413, "payload-too-large", "The request body is too large"), replayFinal},
}

// calendarCatalogue is the rest: the shift calendar, and the generic miss that follows the profile's.
var calendarCatalogue = []catalogueEntry{
	// The pattern is named by its caller-chosen code and defined by a later request: RETRYABLE. A
	// shift id is minted here and never deleted, but the port reports both misses alike.
	{ports.ErrNotFound, entry(404, "not-found", "Not found"), replayRetryable},

	{calendar.ErrConcurrentUpdate, entry(409, "concurrent-update", "The record was modified by another request; retry"), replayRetryable},
	// A natural key is held for ever, cancelled shifts included, and a pattern is never deleted.
	{calendar.ErrShiftAlreadyScheduled, entry(409, "shift-already-scheduled", "A shift with that site, date and code is already scheduled"), replayFinal},
	{usecases.ErrPatternAlreadyDefined, entry(409, "pattern-already-defined", "A pattern with that site and code is already defined"), replayFinal},
	{calendar.ErrPatternRetired, entry(409, "pattern-retired", "The shift pattern is retired"), replayFinal},
	{calendar.ErrShiftCancelled, entry(409, "shift-cancelled", "The shift is cancelled"), replayFinal},
	{calendar.ErrAlreadyCancelled, entry(409, "shift-already-cancelled", "The shift is already cancelled"), replayFinal},
	{calendar.ErrShiftStarted, entry(409, "shift-started", "The shift has already started"), replayFinal},
	{calendar.ErrShiftEnded, entry(409, "shift-ended", "The shift has already ended"), replayFinal},
	{calendar.ErrShiftDateChanged, entry(409, "shift-date-changed", "A shift never moves to another day"), replayFinal},
	// Another request can give the shift that window and those breaks, or take them away.
	{calendar.ErrNoChange, entry(409, "no-change", "The shift already has that window and those breaks"), replayRetryable},

	{errInvalidShiftRequest, entry(422, "invalid-shift-request", "The shift request is invalid"), replayFinal},
	// A redefinition of the pattern can make it run on that date.
	{calendar.ErrPatternDoesNotRun, entry(422, "pattern-does-not-run", "The pattern does not run on that date"), replayRetryable},
	{calendar.ErrInvalidBreaks, entry(422, "invalid-breaks", "Breaks are invalid"), replayFinal},
	{calendar.ErrInvalidWindow, entry(422, "invalid-window", "Window is invalid"), replayFinal},
	{calendar.ErrInvalidName, entry(422, "invalid-name", "Pattern name is invalid"), replayFinal},
	{calendar.ErrInvalidZone, entry(422, "invalid-zone", "Zone is invalid"), replayFinal},
	{calendar.ErrInvalidWeekdays, entry(422, "invalid-weekdays", "Weekdays are invalid"), replayFinal},
	{calendar.ErrInvalidPattern, entry(422, "invalid-pattern", "Pattern is invalid"), replayFinal},
	{calendar.ErrInvalidRange, entry(422, "invalid-range", "Date range is invalid"), replayFinal},
	{shared.ErrInvalidSiteCode, entry(422, "invalid-site-code", "Site code is invalid"), replayFinal},
	{shared.ErrInvalidShiftCode, entry(422, "invalid-shift-code", "Shift code is invalid"), replayFinal},
	{shared.ErrInvalidScheduledShiftId, entry(422, "invalid-scheduled-shift-id", "Scheduled shift id is invalid"), replayFinal},
	{shared.ErrInvalidReasonCode, entry(422, "invalid-reason-code", "Reason code is invalid"), replayFinal},
	{shared.ErrInvalidLocalDate, entry(422, "invalid-local-date", "Date is invalid"), replayFinal},
	{shared.ErrInvalidTimeOfDay, entry(422, "invalid-time-of-day", "Time of day is invalid"), replayFinal},
}

// sqlStater is what a Postgres error exposes; the adapter reads the code without importing a
// driver.
type sqlStater interface{ SQLState() string }

// transient reports whether err says the database could not do the work now but may a moment
// later, anywhere in its chain: a serialization failure (40001), a statement timeout (57014), a
// connection exception (class 08), a server shutting down or not accepting connections (57P01,
// 57P02, 57P03), too many connections (53300), or a network error (the dial of a connect error, a
// reset connection, a deadline). The same request, sent again, is safe: nothing was committed.
func transient(err error) bool {
	var s sqlStater
	if errors.As(err, &s) {
		code := s.SQLState()
		switch code {
		case "40001", "57014", "57P01", "57P02", "57P03", "53300":
			return true
		}
		return strings.HasPrefix(code, "08")
	}
	var network net.Error
	return errors.As(err, &network)
}

// entryFor returns the first catalogue entry err matches.
func entryFor(err error) (catalogueEntry, bool) {
	for _, e := range problemCatalogue {
		if errors.Is(err, e.err) {
			return e, true
		}
	}
	return catalogueEntry{}, false
}

// problemFor returns the problem of the first catalogue entry err matches, the retryable 503 of a
// transient database error, or the internal-error problem.
func problemFor(err error) problem {
	if e, ok := entryFor(err); ok {
		return e.p
	}
	if transient(err) {
		return retryable503
	}
	return internalProblem
}

// replayOf returns the replay class of the first catalogue entry err matches; replayUnset for an
// error the catalogue does not know (a 5xx, never stored).
func replayOf(err error) replayClass {
	e, _ := entryFor(err)
	return e.replay
}
