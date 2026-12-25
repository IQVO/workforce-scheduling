package views

// AdherenceView is the adherence of one assignment of a published schedule. Instants are RFC 3339 in UTC; StartedAt
// and EndedAt are empty until a start or an end was matched to the assignment. ShiftCancelled is true when the
// calendar cancelled the shift.
type AdherenceView struct {
	Site             string
	ScheduledShiftId string
	AssociateId      string
	ScheduleFrom     string
	ScheduleTo       string
	ShiftDate        string
	ScheduledStart   string
	ScheduledEnd     string
	Status           string
	StartedAt        string
	EndedAt          string
	MinutesLate      int
	MinutesEarly     int
	ShiftCancelled   bool
	Version          int64
	EvaluatedAt      string
}

// AdherencePage is one page of an adherence listing; NextCursor is empty on the last page.
type AdherencePage struct {
	Items      []AdherenceView
	NextCursor string
}

// UnmatchedAttendanceView is a stored attendance fact that named no site, so it feeds no adherence row.
type UnmatchedAttendanceView struct {
	EventId     string
	AssociateId string
	Kind        string
	OccurredAt  string
	ReceivedAt  string
}

// UnmatchedAttendancePage is one page of the unmatched facts with the count of all of them.
type UnmatchedAttendancePage struct {
	Count      int
	Items      []UnmatchedAttendanceView
	NextCursor string
}
