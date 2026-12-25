package views

// TimeOffView is a time off request: the window as two instants in UTC (RFC 3339, the end excluded), the reason code and
// the state. The stamps that do not apply are empty. No name, contact data or free text is in it.
type TimeOffView struct {
	Id          string
	Site        string
	AssociateId string
	From        string
	To          string
	ReasonCode  string
	State       string
	Version     int64
	RequestedAt string
	ApprovedAt  string
	DeclinedAt  string
	CancelledAt string
	UpdatedAt   string
}

// TimeOffPage is one page of a time off listing; NextCursor is empty on the last page.
type TimeOffPage struct {
	Items      []TimeOffView
	NextCursor string
}

// AssignmentRefView names an assignment of a published schedule: the schedule and the scheduled shift.
type AssignmentRefView struct {
	Site             string
	From             string
	To               string
	ScheduledShiftId string
}
