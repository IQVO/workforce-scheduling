package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

type getShiftInput struct {
	ScheduledShiftID string `json:"scheduled_shift_id" jsonschema:"the id of the scheduled shift (a lower-case version 7 UUID)"`
}

type listShiftsInput struct {
	Site   string `json:"site" jsonschema:"the site code (e.g. WH1) whose scheduled shifts to list"`
	From   string `json:"from,omitempty" jsonschema:"optional first local date of the range, YYYY-MM-DD, inclusive"`
	To     string `json:"to,omitempty" jsonschema:"optional last local date of the range, YYYY-MM-DD, inclusive"`
	Code   string `json:"code,omitempty" jsonschema:"optional shift code to narrow to (e.g. DAY)"`
	Status string `json:"status,omitempty" jsonschema:"optional status to narrow to: SCHEDULED or CANCELLED"`
	Limit  *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

type listPatternsInput struct {
	Site           string `json:"site" jsonschema:"the site code (e.g. WH1) whose shift patterns to list"`
	IncludeRetired bool   `json:"include_retired,omitempty" jsonschema:"optional: true also lists the retired patterns (omit it for the active ones)"`
}

type getPatternInput struct {
	Site string `json:"site" jsonschema:"the site code (e.g. WH1) the pattern belongs to"`
	Code string `json:"code" jsonschema:"the shift code of the pattern (e.g. DAY)"`
}

type patternListOut struct {
	Items []patternOut `json:"items"`
}

func (d Deps) getScheduledShift(ctx context.Context, in getShiftInput) (shiftOut, error) {
	v, err := d.Calendar.GetShift(ctx, in.ScheduledShiftID)
	if err != nil {
		return shiftOut{}, err
	}
	return toShift(v), nil
}

func (d Deps) listScheduledShifts(ctx context.Context, in listShiftsInput) (pageOut[shiftOut], error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return pageOut[shiftOut]{}, err
	}
	page, err := d.Calendar.ListShifts(ctx, usecases.ShiftQuery{
		Site: in.Site, From: in.From, To: in.To, Code: in.Code, Status: in.Status, Limit: limit, Cursor: in.Cursor,
	})
	if err != nil {
		return pageOut[shiftOut]{}, err
	}
	return shiftPage(page), nil
}

func (d Deps) listShiftPatterns(ctx context.Context, in listPatternsInput) (patternListOut, error) {
	list, err := d.Calendar.ListPatterns(ctx, in.Site, in.IncludeRetired)
	if err != nil {
		return patternListOut{}, err
	}
	out := patternListOut{Items: make([]patternOut, 0, len(list))}
	for _, p := range list {
		out.Items = append(out.Items, toPattern(p))
	}
	return out, nil
}

func (d Deps) getShiftPattern(ctx context.Context, in getPatternInput) (patternOut, error) {
	v, err := d.Calendar.GetPattern(ctx, in.Site, in.Code)
	if err != nil {
		return patternOut{}, err
	}
	return toPattern(v), nil
}

// registerCalendarTools adds the four reads of the shift calendar.
func (d Deps) registerCalendarTools(server *mcp.Server) {
	if d.Calendar == nil {
		return
	}
	addRead(server, &mcp.Tool{
		Name:        "get_scheduled_shift",
		Description: "Return one scheduled shift of the calendar: its site, local date, shift code, window (RFC 3339 with its zone offset), breaks, status (SCHEDULED or CANCELLED) and cancel reason. Read-only. Fails with not-found when no shift has that id.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getScheduledShift)

	addRead(server, &mcp.Tool{
		Name:        "list_scheduled_shifts",
		Description: "List the scheduled shifts of a site in the order of (date, start, id), one keyset page at a time, optionally narrowed to a range of local dates, a shift code or a status. Read-only. The page carries nextCursor when there is more: send it back as cursor to read on. Fails with invalid-list-query for a bad limit, status or cursor.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listScheduledShifts)

	addRead(server, &mcp.Tool{
		Name:        "list_shift_patterns",
		Description: "List the shift patterns of a site ordered by shift code: the weekdays, the clock window in the zone of the site, the breaks and the status (ACTIVE or RETIRED). Read-only. Retired patterns are left out unless include_retired is true.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listShiftPatterns)

	addRead(server, &mcp.Tool{
		Name:        "get_shift_pattern",
		Description: "Return one shift pattern of a site by its shift code, retired or not. Read-only. Fails with not-found when the site has no pattern with that code.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getShiftPattern)
}
