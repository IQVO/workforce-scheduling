package http

import (
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

func scheduleLocation(site, from, to string) string {
	return "/sites/" + url.PathEscape(site) + "/work-schedules/" + url.PathEscape(from) + "/" + url.PathEscape(to)
}

// scheduleBody is a work schedule as the API answers it, without its assignments: the period, the status, the
// version, the counters and the instants in UTC. published_at is absent for a draft.
type scheduleBody struct {
	Site                 string `json:"site"`
	From                 string `json:"from"`
	To                   string `json:"to"`
	Status               string `json:"status"`
	Version              int64  `json:"version"`
	AssignmentCount      int    `json:"assignment_count"`
	LateChanges          int    `json:"late_changes"`
	CancelledAssignments int    `json:"cancelled_assignments"`
	OpenedAt             string `json:"opened_at"`
	UpdatedAt            string `json:"updated_at"`
	PublishedAt          string `json:"published_at,omitempty"`
}

// assignmentBody is one assignment: the associate on a scheduled shift, the local day of the shift and its window
// in UTC. intended_path is absent when there is none.
type assignmentBody struct {
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	IntendedPath     string `json:"intended_path,omitempty"`
	ShiftDate        string `json:"shift_date"`
	ShiftStart       string `json:"shift_start"`
	ShiftEnd         string `json:"shift_end"`
}

// scheduleDetailBody is a schedule with its assignments, sorted by associate and shift.
type scheduleDetailBody struct {
	scheduleBody
	Assignments []assignmentBody `json:"assignments"`
}

// assignedBody answers an assignment: the assignment and the version of the schedule it produced.
type assignedBody struct {
	assignmentBody
	ScheduleVersion int64 `json:"schedule_version"`
}

// schedulePageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type schedulePageBody struct {
	Items      []scheduleBody `json:"items"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

func toScheduleBody(v views.ScheduleView) scheduleBody {
	return scheduleBody{
		Site: v.Site, From: v.From, To: v.To, Status: v.Status, Version: v.Version, AssignmentCount: v.AssignmentCount,
		LateChanges: v.LateChanges, CancelledAssignments: v.CancelledAssignments, OpenedAt: v.OpenedAt, UpdatedAt: v.UpdatedAt, PublishedAt: v.PublishedAt,
	}
}

func toAssignmentBody(v views.AssignmentView) assignmentBody {
	return assignmentBody{
		AssociateID: v.AssociateId, ScheduledShiftID: v.ScheduledShiftId, IntendedPath: v.IntendedPath,
		ShiftDate: v.ShiftDate, ShiftStart: v.ShiftStart, ShiftEnd: v.ShiftEnd,
	}
}

func toScheduleDetailBody(v views.ScheduleDetailView) scheduleDetailBody {
	out := scheduleDetailBody{scheduleBody: toScheduleBody(v.ScheduleView), Assignments: make([]assignmentBody, 0, len(v.Assignments))}
	for _, a := range v.Assignments {
		out.Assignments = append(out.Assignments, toAssignmentBody(a))
	}
	return out
}
