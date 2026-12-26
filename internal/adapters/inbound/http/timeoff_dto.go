package http

import (
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func timeOffLocation(id string) string { return "/time-off-requests/" + url.PathEscape(id) }

// timeOffBody is a time off request as the API answers it: the window as two instants in UTC (the end excluded), the reason
// code and the state, and the stamps of the decisions taken, absent for a decision not taken. No name, contact data or free
// text is in it.
type timeOffBody struct {
	ID          string `json:"id"`
	Site        string `json:"site"`
	AssociateID string `json:"associate_id"`
	From        string `json:"from"`
	To          string `json:"to"`
	ReasonCode  string `json:"reason_code"`
	State       string `json:"state"`
	Version     int64  `json:"version"`
	RequestedAt string `json:"requested_at"`
	ApprovedAt  string `json:"approved_at,omitempty"`
	DeclinedAt  string `json:"declined_at,omitempty"`
	CancelledAt string `json:"cancelled_at,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

// timeOffPageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type timeOffPageBody struct {
	Items      []timeOffBody `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

func toTimeOffBody(v views.TimeOffView) timeOffBody {
	return timeOffBody{
		ID: v.Id, Site: v.Site, AssociateID: v.AssociateId, From: v.From, To: v.To, ReasonCode: v.ReasonCode, State: v.State, Version: v.Version,
		RequestedAt: v.RequestedAt, ApprovedAt: v.ApprovedAt, DeclinedAt: v.DeclinedAt, CancelledAt: v.CancelledAt, UpdatedAt: v.UpdatedAt,
	}
}

// assignmentRefBody names an assignment of a published schedule that stands in the way of an approval: the schedule (site and
// period) and the scheduled shift, which is what the unassignment takes.
type assignmentRefBody struct {
	Site             string `json:"site"`
	From             string `json:"from"`
	To               string `json:"to"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
}

// overlapsOf lists the assignments of a refused approval (the first timeoff.MaxListedAssignments) and how many there are in
// all; nil and 0 for any other error.
func overlapsOf(err error) ([]assignmentRefBody, int) {
	o, ok := timeoff.AsOverlapsSchedule(err)
	if !ok {
		return nil, 0
	}
	out := make([]assignmentRefBody, 0, len(o.Assignments))
	for _, a := range o.Assignments {
		out = append(out, assignmentRefBody{Site: a.Site.String(), From: a.From.String(), To: a.To.String(), ScheduledShiftID: a.ScheduledShiftId.String()})
	}
	return out, o.Total
}
