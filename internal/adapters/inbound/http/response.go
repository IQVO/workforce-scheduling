package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
)

// maxBodyBytes bounds a request body; every body here is a few KB at most.
const maxBodyBytes = 64 << 10

// statusBody is the answer of the probes.
type statusBody struct {
	Status string `json:"status"`
}

// problemDetail is the RFC 7807 application/problem+json body.
type problemDetail struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
	// Violations and ViolationCount are the extension of a refused publication: the first violations and how many
	// there are in all. Every other problem leaves them out.
	Violations     []violationBody `json:"violations,omitempty"`
	ViolationCount int             `json:"violation_count,omitempty"`
	// Assignments and AssignmentCount are the extension of an approval refused for the published assignments inside the
	// window: the first of them (schedule and scheduled shift) and how many there are in all.
	Assignments     []assignmentRefBody `json:"assignments,omitempty"`
	AssignmentCount int                 `json:"assignment_count,omitempty"`
}

// writeJSON encodes v as the response body with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeJSON strictly decodes r's body into dest: an empty body, an unknown field, trailing data
// and malformed JSON are all errMalformedRequest.
func decodeJSON(r *http.Request, dest any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return fmt.Errorf("%w: %w", errMalformedRequest, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing data after the JSON body", errMalformedRequest)
	}
	return nil
}

// writeError writes err as its RFC 7807 problem. An unmapped error is a 500 whose detail never
// leaks the internal message (it is logged instead). The capturing writer of the Idempotency-Key
// middleware is told the replay class of the problem: it decides there what happens to the answer.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	if m, ok := w.(replayMarker); ok {
		m.MarkReplay(replayOf(err))
	}
	p := problemFor(err)
	detail := err.Error()
	if p.status >= http.StatusInternalServerError {
		slog.ErrorContext(r.Context(), "request failed", "error", logReplacer.Replace(errdesc.Describe(err)), "method", logReplacer.Replace(r.Method), "route", routePattern(r))
		detail = p.detail
	}
	if p.retryAfter != "" {
		w.Header().Set("Retry-After", p.retryAfter)
	}
	violations, total := violationsOf(err)
	assignments, assignmentTotal := overlapsOf(err)
	writeProblemBody(w, p, problemDetail{
		Type: problemBaseURI + p.slug, Title: p.title, Status: p.status, Detail: detail, Instance: r.URL.EscapedPath(),
		Violations: violations, ViolationCount: total, Assignments: assignments, AssignmentCount: assignmentTotal,
	})
}

// writeProblem writes p with an explicit detail.
func writeProblem(w http.ResponseWriter, r *http.Request, p problem, detail string) {
	writeProblemBody(w, p, problemDetail{Type: problemBaseURI + p.slug, Title: p.title, Status: p.status, Detail: detail, Instance: r.URL.EscapedPath()})
}

func writeProblemBody(w http.ResponseWriter, p problem, body problemDetail) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.status)
	_ = json.NewEncoder(w).Encode(body)
}

// logReplacer strips the characters that let a value forge a log line. It is applied directly at
// each sink.
var logReplacer = strings.NewReplacer("\r", "", "\n", "")

// errMalformedRequest marks a body or parameter the adapter itself rejects (bad JSON, unknown
// field, wrong type, empty body).
var errMalformedRequest = errors.New("request body is not valid JSON for this operation")
