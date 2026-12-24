package http

import "github.com/claudioed/workforce-scheduling/internal/application/usecases"

// coverageCatalogue holds the problem of the coverage reads. It is read before the calendar's entries: a missing
// coverage row is also a ports.ErrNotFound, which the calendar answers as the generic `not-found`. A row that is not
// there yet appears when a plan names the key or a roster counts toward it, so the answer is RETRYABLE (a read stores
// no answer under a key either way).
var coverageCatalogue = []catalogueEntry{
	{usecases.ErrCoverageNotFound, entry(404, "coverage-not-found", "Coverage not found"), replayRetryable},
}
