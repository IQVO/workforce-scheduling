package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

type getCoverageInput struct {
	ScheduledShiftID string `json:"scheduled_shift_id" jsonschema:"the id of the scheduled shift (a lower-case version 7 UUID)"`
	PathID           string `json:"path_id" jsonschema:"the process path (the qualification name, e.g. PICK) the plan requires heads for"`
}

type listCoverageInput struct {
	Site             string `json:"site,omitempty" jsonschema:"optional site code (e.g. WH1) to narrow to"`
	ScheduledShiftID string `json:"scheduled_shift_id,omitempty" jsonschema:"optional scheduled shift id to narrow to"`
	PathID           string `json:"path_id,omitempty" jsonschema:"optional process path (qualification name, e.g. PICK) to narrow to"`
	Gap              string `json:"gap,omitempty" jsonschema:"optional: open lists the rows that miss heads (gap_heads above 0), closed those that do not"`
	Limit            *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor           string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

type listUnmatchedInput struct {
	Limit  *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

func (d Deps) getCoverage(ctx context.Context, in getCoverageInput) (coverageOut, error) {
	v, err := d.Coverage.GetCoverage(ctx, in.ScheduledShiftID, in.PathID)
	if err != nil {
		return coverageOut{}, err
	}
	return toCoverage(v), nil
}

func (d Deps) listCoverage(ctx context.Context, in listCoverageInput) (pageOut[coverageOut], error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return pageOut[coverageOut]{}, err
	}
	page, err := d.Coverage.ListCoverage(ctx, usecases.CoverageQuery{
		Site: in.Site, ScheduledShiftId: in.ScheduledShiftID, PathId: in.PathID, Gap: in.Gap, Limit: limit, Cursor: in.Cursor,
	})
	if err != nil {
		return pageOut[coverageOut]{}, err
	}
	return coveragePage(page), nil
}

func (d Deps) listUnmatchedPlans(ctx context.Context, in listUnmatchedInput) (unmatchedPageOut, error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return unmatchedPageOut{}, err
	}
	page, err := d.Coverage.ListUnmatched(ctx, limit, in.Cursor)
	if err != nil {
		return unmatchedPageOut{}, err
	}
	return unmatchedPage(page), nil
}

// registerCoverageTools adds the three reads of the coverage read model. A gap is a flag, never a decision: the facts
// come in the order of the key, and nothing here ranks them (docs/adr/0015).
func (d Deps) registerCoverageTools(server *mcp.Server) {
	if d.Coverage == nil {
		return
	}
	addRead(server, &mcp.Tool{
		Name:        "get_coverage",
		Description: "Return the coverage of one (scheduled shift, process path): the heads the labour plan requires, the heads of the published schedules, the heads of the drafts and gap_heads, the heads still missing. site_mismatch says the plan names another site than the shift, shift_cancelled that the calendar cancelled the shift (its gap is then not one to act on). Read-only. Fails with coverage-not-found when no row exists.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getCoverage)

	addRead(server, &mcp.Tool{
		Name:        "list_coverage",
		Description: "List coverage rows in the byte order of (site, scheduled shift id, path), one keyset page at a time, optionally narrowed to a site, a scheduled shift, a path or gap=open (rows that miss heads) or gap=closed. Read-only: it states the facts of the read model and ranks nothing. The page carries nextCursor when there is more.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listCoverage)

	addRead(server, &mcp.Tool{
		Name:        "list_unmatched_plans",
		Description: "List the stored labour plans that name no scheduled shift, so they feed no coverage row, with the count of all of them, in the byte order of (site, shift id, path). Read-only. The page carries nextCursor when there is more.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listUnmatchedPlans)
}
