package views

// ScheduleView is a schedule without its assignments. From and To are YYYY-MM-DD; the instants are RFC 3339 in
// UTC; PublishedAt is empty for a draft. CancelledAssignments counts the assignments on a shift the calendar has
// cancelled since: they stay in the roster as history until the planner removes them.
type ScheduleView struct {
	Site                 string
	From                 string
	To                   string
	Status               string
	Version              int64
	AssignmentCount      int
	LateChanges          int
	CancelledAssignments int
	OpenedAt             string
	UpdatedAt            string
	PublishedAt          string
}

// AssignmentView is one assignment of a schedule: the day of the shift in the zone of the site and its window
// in UTC. IntendedPath is empty when there is none.
type AssignmentView struct {
	AssociateId      string
	ScheduledShiftId string
	IntendedPath     string
	ShiftDate        string
	ShiftStart       string
	ShiftEnd         string
}

// ScheduleDetailView is a schedule with its assignments, sorted by associate and shift.
type ScheduleDetailView struct {
	ScheduleView
	Assignments []AssignmentView
}

// AssignedView is the answer of an assignment: the assignment and the version of the schedule it produced.
type AssignedView struct {
	AssignmentView
	ScheduleVersion int64
}

// SchedulePage is one page of a schedule listing; NextCursor is empty on the last page.
type SchedulePage struct {
	Items      []ScheduleView
	NextCursor string
}
