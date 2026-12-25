package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// toolErr is the error a tool answers: the slug of its REST problem, the detail and, for a refused publication, the
// violations. Returned from a handler it becomes an isError tool result, never a protocol failure.
type toolErr struct {
	slug, detail string
	retryable    bool
	violations   []violationOut
	total        int
}

func (e *toolErr) Error() string { return e.slug + ": " + e.detail }

func toolError(slug, detail string) *toolErr { return &toolErr{slug: slug, detail: detail} }

// refusalOut is the structured content of an isError result: the slug of the REST problem, what went wrong, whether
// the same call can succeed later without a new key (RETRYABLE: nothing was stored), and for a refused publication the
// first violations and how many there are in all.
type refusalOut struct {
	Slug           string         `json:"slug"`
	Detail         string         `json:"detail"`
	Retryable      bool           `json:"retryable"`
	Violations     []violationOut `json:"violations,omitempty"`
	ViolationCount int            `json:"violation_count,omitempty"`
}

// violationOut is one rule one assignment of a refused publication breaks: the slug of the rule, the assignment and
// the numbers of the breach (never a name or free text). At most schedule.MaxListedViolations are listed.
type violationOut struct {
	Code             string `json:"code"`
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	Detail           string `json:"detail,omitempty"`
}

// sqlStater is what a Postgres error exposes; the adapter reads the code without importing a driver.
type sqlStater interface{ SQLState() string }

// transient reports whether err says the database could not do the work now but may a moment later (the REST
// adapter's rule): nothing was committed and the same call, sent again, is safe.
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

// entryFor returns the first catalogue entry err matches.
func entryFor(err error) (catalogueEntry, bool) {
	for _, e := range errorCatalogue {
		if errors.Is(err, e.target) {
			return e, true
		}
	}
	return catalogueEntry{}, false
}

// replayOf returns the replay class of err: the class of the first catalogue entry it matches, replayUnset for any
// other error (never stored).
func replayOf(err error) replayClass {
	var te *toolErr
	if errors.As(err, &te) {
		if te.retryable {
			return replayRetryable
		}
		return replayFinal
	}
	e, _ := entryFor(err)
	return e.class
}

// mapError turns a use case, domain or adapter error into the tool error the model sees. A typed error keeps its REST
// slug and its message; a transient database error is temporarily-unavailable; anything else is logged and reported
// generically, so infrastructure details (a DSN, SQL) never reach the model.
func mapError(err error) *toolErr { return mapErrorContext(context.Background(), err) }

// mapErrorContext is mapError with the context of the call, so the line it logs carries the trace id.
func mapErrorContext(ctx context.Context, err error) *toolErr {
	var te *toolErr
	if errors.As(err, &te) {
		return te
	}
	if e, ok := entryFor(err); ok {
		out := &toolErr{slug: e.slug, detail: err.Error(), retryable: e.class == replayRetryable}
		out.violations, out.total = violationsOf(err)
		return out
	}
	if transient(err) {
		return &toolErr{slug: "temporarily-unavailable", detail: "the database could not complete the call in time; retry the same call", retryable: true}
	}
	slog.ErrorContext(ctx, "mcp tool failed with an unexpected error", "error", strings.ReplaceAll(strings.ReplaceAll(errdesc.Describe(err), "\n", ""), "\r", ""))
	return &toolErr{slug: "internal-error", detail: "an unexpected internal error occurred", retryable: true}
}

// violationsOf lists the violations of a refused publication (at most schedule.MaxListedViolations) and how many there
// are in all; nil and 0 for any other error.
func violationsOf(err error) ([]violationOut, int) {
	np, ok := schedule.AsNotPublishable(err)
	if !ok {
		return nil, 0
	}
	out := make([]violationOut, 0, len(np.Violations))
	for _, v := range np.Violations {
		code := "internal-error"
		if e, ok := entryFor(v.Err); ok && !errors.Is(v.Err, schedule.ErrNotPublishable) {
			code = e.slug
		}
		out = append(out, violationOut{Code: code, AssociateID: v.Associate.String(), ScheduledShiftID: v.Shift.String(), Detail: v.Detail})
	}
	return out, np.Total
}

// failed is the tool result of a refused or failed call: isError, the text "<slug>: <detail>" and the structured
// refusal. The handler returns it with a nil error so the SDK keeps the structured content.
func failed(ctx context.Context, err error) (*mcp.CallToolResult, *toolErr) {
	te := mapErrorContext(ctx, err)
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: te.Error()}},
		StructuredContent: refusalOut{Slug: te.slug, Detail: te.detail, Retryable: te.retryable, Violations: te.violations, ViolationCount: te.total},
	}, te
}
