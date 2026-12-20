// Package views holds the read DTOs the application layer hands to its callers: plain strings,
// numbers and value structs, so no domain type leaks out of a query. Dates are YYYY-MM-DD, clock
// times HH:MM and instants RFC 3339 with their zone offset.
package views

// BreakView is one planned break; OffsetMinutes counts from the shift start.
type BreakView struct {
	OffsetMinutes int
	Minutes       int
	Paid          bool
}

// PatternView is a shift pattern. Weekdays are upper-case English names (MONDAY..SUNDAY) in
// calendar order from Sunday.
type PatternView struct {
	Site            string
	Code            string
	Name            string
	Zone            string
	Weekdays        []string
	Start           string
	End             string
	CrossesMidnight bool
	Breaks          []BreakView
	Status          string
	Version         int64
}

// ShiftView is one scheduled shift. CancelReason is empty unless the shift is cancelled and
// PatternVersion is zero for a one-off shift.
type ShiftView struct {
	Id             string
	Site           string
	Date           string
	Code           string
	Start          string
	End            string
	Breaks         []BreakView
	Status         string
	CancelReason   string
	PatternVersion int64
	Version        int64
}

// ShiftPage is one page of a shift listing; NextCursor is empty on the last page.
type ShiftPage struct {
	Items      []ShiftView
	NextCursor string
}

// RangeView is the outcome of scheduling a pattern over a range of dates: the shifts created,
// and the dates (YYYY-MM-DD) skipped because a shift with that natural key existed already.
type RangeView struct {
	Created []ShiftView
	Skipped []string
}
