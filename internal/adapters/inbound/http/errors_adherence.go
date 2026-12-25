package http

import "github.com/claudioed/workforce-scheduling/internal/application/usecases"

// adherenceCatalogue holds the problem of the adherence reads. It is read before the calendar's entries: a missing
// adherence row is also a ports.ErrNotFound, which the calendar answers as the generic `not-found`. A row that is not there
// yet appears when its schedule is published, so the answer is RETRYABLE (a read stores no answer under a key either way).
var adherenceCatalogue = []catalogueEntry{
	{usecases.ErrAdherenceNotFound, entry(404, "adherence-not-found", "Adherence not found"), replayRetryable},
}
