package views

// WorkRulesView is the work rule policy of one site. The two instants are RFC 3339 in UTC.
type WorkRulesView struct {
	Site               string
	MaxShiftMinutes    int
	MinRestMinutes     int
	MaxWeeklyMinutes   int
	MaxConsecutiveDays int
	PublishNoticeDays  int
	// RegularShiftMinutes is zero when the site defines no regular shift.
	RegularShiftMinutes int
	Version             int64
	DefinedAt           string
	UpdatedAt           string
}

// WorkRulesPage is one page of a policy listing; NextCursor is empty on the last page.
type WorkRulesPage struct {
	Items      []WorkRulesView
	NextCursor string
}
