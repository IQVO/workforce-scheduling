package views

// CoverageView is the coverage of one (scheduled shift, path): the heads a plan requires against the heads of the
// published schedules, the heads of the drafts beside them. RequiredVersion is 0 while no plan names the key. ShiftCancelled is true when the calendar has cancelled the shift: the heads of its roster still count, but its gap is not one to act on.
// UpdatedAt is an RFC 3339 instant in UTC.
type CoverageView struct {
	Site             string
	ScheduledShiftId string
	PathId           string
	RequiredHeads    int
	RequiredVersion  int64
	PublishedHeads   int
	DraftHeads       int
	GapHeads         int
	SiteMismatch     bool
	ShiftCancelled   bool
	Version          int64
	UpdatedAt        string
}

// CoveragePage is one page of a coverage listing; NextCursor is empty on the last page.
type CoveragePage struct {
	Items      []CoverageView
	NextCursor string
}

// UnmatchedPlanView is a stored labour plan that names no scheduled shift, so it feeds no coverage row.
// ShiftStart is empty when the plan has none.
type UnmatchedPlanView struct {
	Site         string
	ShiftId      string
	PathId       string
	PlannedHeads int
	Hours        float64
	ShiftStart   string
	HeadsSource  string
	Version      int64
}

// UnmatchedPage is one page of the unmatched plans with the count of all of them.
type UnmatchedPage struct {
	Count      int
	Items      []UnmatchedPlanView
	NextCursor string
}
