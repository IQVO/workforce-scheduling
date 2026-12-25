package http

import "github.com/claudioed/workforce-scheduling/internal/application/views"

// adherenceBody is the adherence of one assignment of a published schedule as the API answers it. started_at and ended_at
// are left out until a start or an end was matched; every instant is an RFC 3339 instant in UTC; shift_date is the local
// day of the shift in the zone of its site; shift_cancelled is true when the calendar cancelled the shift.
type adherenceBody struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	AssociateID      string `json:"associate_id"`
	ScheduleFrom     string `json:"schedule_from"`
	ScheduleTo       string `json:"schedule_to"`
	ShiftDate        string `json:"shift_date"`
	ScheduledStart   string `json:"scheduled_start"`
	ScheduledEnd     string `json:"scheduled_end"`
	Status           string `json:"status"`
	StartedAt        string `json:"started_at,omitempty"`
	EndedAt          string `json:"ended_at,omitempty"`
	MinutesLate      int    `json:"minutes_late"`
	MinutesEarly     int    `json:"minutes_early"`
	ShiftCancelled   bool   `json:"shift_cancelled"`
	Version          int64  `json:"version"`
	EvaluatedAt      string `json:"evaluated_at"`
}

// adherencePageBody is one page of the listing: {items, nextCursor}, the fleet's only collection shape.
type adherencePageBody struct {
	Items      []adherenceBody `json:"items"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

// unmatchedAttendanceBody is a stored attendance fact that named no site, so it feeds no adherence row.
type unmatchedAttendanceBody struct {
	EventID     string `json:"event_id"`
	AssociateID string `json:"associate_id"`
	Kind        string `json:"kind"`
	OccurredAt  string `json:"occurred_at"`
	ReceivedAt  string `json:"received_at"`
}

// unmatchedAttendancePageBody is one page of the unmatched facts with the count of all of them.
type unmatchedAttendancePageBody struct {
	Count      int                       `json:"count"`
	Items      []unmatchedAttendanceBody `json:"items"`
	NextCursor string                    `json:"nextCursor,omitempty"`
}

func toAdherenceBody(v views.AdherenceView) adherenceBody {
	return adherenceBody{
		Site: v.Site, ScheduledShiftID: v.ScheduledShiftId, AssociateID: v.AssociateId, ScheduleFrom: v.ScheduleFrom, ScheduleTo: v.ScheduleTo,
		ShiftDate: v.ShiftDate, ScheduledStart: v.ScheduledStart, ScheduledEnd: v.ScheduledEnd, Status: v.Status, StartedAt: v.StartedAt, EndedAt: v.EndedAt,
		MinutesLate: v.MinutesLate, MinutesEarly: v.MinutesEarly, ShiftCancelled: v.ShiftCancelled, Version: v.Version, EvaluatedAt: v.EvaluatedAt,
	}
}

func toAdherencePageBody(p views.AdherencePage) adherencePageBody {
	out := adherencePageBody{Items: make([]adherenceBody, 0, len(p.Items)), NextCursor: p.NextCursor}
	for _, v := range p.Items {
		out.Items = append(out.Items, toAdherenceBody(v))
	}
	return out
}

func toUnmatchedAttendancePageBody(p views.UnmatchedAttendancePage) unmatchedAttendancePageBody {
	out := unmatchedAttendancePageBody{Count: p.Count, Items: make([]unmatchedAttendanceBody, 0, len(p.Items)), NextCursor: p.NextCursor}
	for _, v := range p.Items {
		out.Items = append(out.Items, unmatchedAttendanceBody{EventID: v.EventId, AssociateID: v.AssociateId, Kind: v.Kind, OccurredAt: v.OccurredAt, ReceivedAt: v.ReceivedAt})
	}
	return out
}
