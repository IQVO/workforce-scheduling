package views

// ProposalView is a proposed roster for a window of a schedule: the assignments to add, in the order to add them in, and
// the gaps that could not be filled, with the reason. Nothing in it is stored.
type ProposalView struct {
	Site string
	// From and To are the window asked for; ScheduleFrom, ScheduleTo, ScheduleStatus and ScheduleVersion name the schedule the
	// assignments are for and the version it had when it was read.
	From, To        string
	ScheduleFrom    string
	ScheduleTo      string
	ScheduleStatus  string
	ScheduleVersion int64
	Proposed        []ProposedView
	Unfilled        []UnfilledView
	// Truncated is true when the proposal stopped before it had looked at everything.
	Truncated bool
}

// ProposedView is one assignment to add, shaped as an assignment of a schedule: what the add-assignment call takes, and the day
// and the window of the shift (RFC 3339 in UTC).
type ProposedView struct {
	AssociateId      string
	ScheduledShiftId string
	IntendedPath     string
	ShiftDate        string
	ShiftStart       string
	ShiftEnd         string
}

// UnfilledView is what is left of a gap and why. Rule is empty unless the reason is ALL_QUALIFIED_BREAK_A_WORK_RULE.
type UnfilledView struct {
	ScheduledShiftId string
	PathId           string
	Missing          int
	Reason           string
	Rule             string
}
