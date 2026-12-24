package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

type getScheduleInput struct {
	Site string `json:"site" jsonschema:"the site code (e.g. WH1) of the schedule"`
	From string `json:"from" jsonschema:"the first day of the schedule period, YYYY-MM-DD"`
	To   string `json:"to" jsonschema:"the last day of the schedule period, YYYY-MM-DD, inclusive"`
}

type listSchedulesInput struct {
	Site   string `json:"site,omitempty" jsonschema:"optional site code (e.g. WH1) to narrow to"`
	Status string `json:"status,omitempty" jsonschema:"optional status to narrow to: DRAFT or PUBLISHED"`
	Limit  *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

func (d Deps) getWorkSchedule(ctx context.Context, in getScheduleInput) (scheduleDetailOut, error) {
	v, err := d.Schedules.GetSchedule(ctx, usecases.ScheduleRef{Site: in.Site, From: in.From, To: in.To})
	if err != nil {
		return scheduleDetailOut{}, err
	}
	return toScheduleDetail(v), nil
}

func (d Deps) listWorkSchedules(ctx context.Context, in listSchedulesInput) (pageOut[scheduleOut], error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return pageOut[scheduleOut]{}, err
	}
	page, err := d.Schedules.ListSchedules(ctx, usecases.ScheduleQuery{Site: in.Site, Status: in.Status, Limit: limit, Cursor: in.Cursor})
	if err != nil {
		return pageOut[scheduleOut]{}, err
	}
	return schedulePage(page), nil
}

// registerScheduleTools adds the two reads of the roster and the one write.
func (d Deps) registerScheduleTools(server *mcp.Server) {
	if d.Schedules == nil {
		return
	}
	addRead(server, &mcp.Tool{
		Name:        "get_work_schedule",
		Description: "Return one work schedule (the roster of a site over a period of 1 to 42 days) with its status (DRAFT or PUBLISHED), version, counts and every assignment: the associate, the scheduled shift, the intended path and the window of the shift. Read-only. Fails with work-schedule-not-found when the site has no schedule for exactly that period.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getWorkSchedule)

	addRead(server, &mcp.Tool{
		Name:        "list_work_schedules",
		Description: "List the work schedules ordered by site and first day, one keyset page at a time, optionally narrowed to a site or a status (DRAFT or PUBLISHED). Read-only, without the assignments: use get_work_schedule for those. The page carries nextCursor when there is more.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listWorkSchedules)

	d.registerPublishTool(server)
}
