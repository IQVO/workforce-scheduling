package mcp

import "github.com/claudioed/workforce-scheduling/internal/application/views"

type scheduleOut struct {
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

type assignmentOut struct {
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	IntendedPath     string `json:"intended_path,omitempty"`
	ShiftDate        string `json:"shift_date"`
	ShiftStart       string `json:"shift_start"`
	ShiftEnd         string `json:"shift_end"`
}

type scheduleDetailOut struct {
	scheduleOut
	Assignments []assignmentOut `json:"assignments"`
}

func toSchedule(v views.ScheduleView) scheduleOut {
	return scheduleOut{
		Site: v.Site, From: v.From, To: v.To, Status: v.Status, Version: v.Version, AssignmentCount: v.AssignmentCount,
		LateChanges: v.LateChanges, CancelledAssignments: v.CancelledAssignments, OpenedAt: v.OpenedAt, UpdatedAt: v.UpdatedAt, PublishedAt: v.PublishedAt,
	}
}

func toScheduleDetail(v views.ScheduleDetailView) scheduleDetailOut {
	out := scheduleDetailOut{scheduleOut: toSchedule(v.ScheduleView), Assignments: make([]assignmentOut, 0, len(v.Assignments))}
	for _, a := range v.Assignments {
		out.Assignments = append(out.Assignments, assignmentOut{
			AssociateID: a.AssociateId, ScheduledShiftID: a.ScheduledShiftId, IntendedPath: a.IntendedPath,
			ShiftDate: a.ShiftDate, ShiftStart: a.ShiftStart, ShiftEnd: a.ShiftEnd,
		})
	}
	return out
}

func schedulePage(p views.SchedulePage) pageOut[scheduleOut] {
	items := make([]scheduleOut, 0, len(p.Items))
	for _, v := range p.Items {
		items = append(items, toSchedule(v))
	}
	return pageOut[scheduleOut]{Items: items, NextCursor: p.NextCursor}
}
