package a2a

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

// problem is the RFC 7807-shaped rejection an agent client receives instead of a result: domain rejections and request-shape
// failures are business answers, not transport errors, so they travel in the message envelope. Type is the REST adapter's
// problem type URI (same namespace, same slug) so a delegating agent sees the outcome a REST caller would. The detail is text
// of this adapter, never the text of an error: a domain or database message can quote an associate id or a row.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
	slug   string
}

// problemBaseURI is the namespace of this service's RFC 7807 `type` URIs, the same one the REST adapter uses.
const problemBaseURI = "https://errors.workforce-scheduling.warehouse-systems.dev/"

func newProblem(status int, slug, title, detail string) *problem {
	return &problem{Type: problemBaseURI + slug, Title: title, Detail: detail, Status: status, slug: slug}
}

// The problems about the shape of a call: REST has no counterpart of a skill request, so these are this adapter's own, with the
// 400 REST gives a request it cannot read (payload-too-large is REST's own 413).
func problemMalformedRequest(detail string) *problem {
	return newProblem(http.StatusBadRequest, "malformed-skill-request", "Malformed skill request", detail)
}

func problemUnknownSkill(skill string) *problem {
	return newProblem(http.StatusBadRequest, "unknown-skill", "Unknown skill",
		fmt.Sprintf("skill %q is not offered by this agent; the Agent Card lists the supported skills", clip(skill)))
}

func problemInvalidArgument(detail string) *problem {
	return newProblem(http.StatusBadRequest, "invalid-argument", "Invalid skill argument", detail)
}

func problemTooLarge() *problem {
	return newProblem(http.StatusRequestEntityTooLarge, "payload-too-large", "The skill request is too large",
		fmt.Sprintf("a skill request is at most %d bytes", maxRequestBytes))
}

func problemInvalidLimit() *problem {
	return newProblem(http.StatusBadRequest, "invalid-list-query", "Limit, status, cursor or filter is invalid",
		fmt.Sprintf("limit must be from 1 to %d", maxPage))
}

// clip bounds a caller's text echoed in an answer and takes its control characters out.
func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

// summary renders the one-line form used for the reply's text part.
func (p *problem) summary() string { return fmt.Sprintf("%s (%d): %s", p.Title, p.Status, p.Detail) }

// sqlStater is what a Postgres error exposes; the adapter reads the code without importing a driver.
type sqlStater interface{ SQLState() string }

// transient reports whether err says the database could not do the work now but may a moment later (the REST adapter's rule):
// nothing was committed and the same call, sent again, is safe.
func transient(err error) bool {
	var s sqlStater
	if errors.As(err, &s) {
		switch code := s.SQLState(); code {
		case "40001", "57014", "57P01", "57P02", "57P03", "53300":
			return true
		default:
			return strings.HasPrefix(code, "08")
		}
	}
	var network net.Error
	return errors.As(err, &network)
}

// problemFromUseCase maps a use case error to a problem answer with the SAME slug and status as the REST adapter's problem
// catalogue (errors_catalogue.go), so a delegating agent sees the outcome a REST caller would. A transient database failure
// is the retryable 503; anything else is an internal failure, still answered as a problem (500) so the calling agent always
// receives a structured result, and logged by its kind alone (logsafe.go).
func problemFromUseCase(ctx context.Context, err error) *problem {
	for _, e := range problemCatalogue {
		if errors.Is(err, e.target) {
			return newProblem(e.status, e.slug, e.title, e.detail)
		}
	}
	if transient(err) {
		return newProblem(http.StatusServiceUnavailable, "temporarily-unavailable", "The request could not be completed right now; retry",
			"the database could not complete the read in time; retry the same call")
	}
	slog.ErrorContext(ctx, "a2a skill failed with an unexpected error", "error", describe(err))
	return newProblem(http.StatusInternalServerError, "internal-error", "Internal server error", "the skill failed; see the server logs of the trace of this call")
}
