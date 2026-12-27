package http

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// Operation is one operation of the router, as the drift test reads it.
type Operation struct{ ID, Method, Pattern string }

// Operations lists every operation the router serves: the routes of the table and the probes.
func Operations() []Operation {
	out := []Operation{{"getHealth", http.MethodGet, "/healthz"}, {"getReadiness", http.MethodGet, "/readyz"}, {"getMetrics", http.MethodGet, "/metrics"}}
	for _, r := range routes {
		out = append(out, Operation{r.operationID, r.method, r.pattern})
	}
	return out
}

// KeyedOperations lists the operation ids the Idempotency-Key middleware wraps.
func KeyedOperations() []string {
	var out []string
	for _, r := range routes {
		if r.keyed {
			out = append(out, r.operationID)
		}
	}
	return out
}

// CatalogueEntry is one problem type of the catalogue.
type CatalogueEntry struct {
	Err           error
	Slug          string
	Status        int
	Class         string
	RetryAfterSet bool
}

// Catalogue returns the production problem catalogue.
func Catalogue() []CatalogueEntry {
	out := make([]CatalogueEntry, 0, len(problemCatalogue))
	for _, e := range problemCatalogue {
		out = append(out, CatalogueEntry{Err: e.err, Slug: e.p.slug, Status: e.p.status, Class: e.replay.String()})
	}
	return out
}

// Refuse answers err through the production error writer.
func Refuse(w http.ResponseWriter, r *http.Request, err error) { writeError(w, r, err) }

// KeyMiddleware is the production Idempotency-Key middleware over the store and the unit of work.
func KeyMiddleware(store ports.IdempotencyStore, uow ports.UnitOfWork, now func() time.Time) func(http.Handler) http.Handler {
	m := &idempotency{store: store, uow: uow, now: now}
	return m.wrap
}

// ValidIdempotencyKey exposes the key rule.
func ValidIdempotencyKey(k string) bool { return validIdempotencyKey(k) }

// ReportOperations lists every operation the reports router serves: the routes of the table and the probes.
func ReportOperations() []Operation {
	out := []Operation{{"getReportsHealthz", http.MethodGet, "/healthz"}, {"getReportsReadyz", http.MethodGet, "/readyz"}, {"getReportsMetrics", http.MethodGet, "/metrics"}}
	for _, r := range reportRoutes {
		out = append(out, Operation{r.operationID, http.MethodGet, r.pattern})
	}
	return out
}

// EncodeProposal is the body a proposal is answered with, as written on the wire.
func EncodeProposal(v views.ProposalView) []byte {
	b, _ := json.Marshal(toProposalBody(v))
	return b
}
