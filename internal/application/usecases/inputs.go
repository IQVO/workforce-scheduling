package usecases

import (
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// BreakInput is one planned break of a command; OffsetMinutes counts from the shift start.
type BreakInput struct {
	OffsetMinutes int
	Minutes       int
	Paid          bool
}

// WindowInput is the span of a shift as two RFC 3339 instants; the offset each carries is kept.
type WindowInput struct {
	Start string
	End   string
}

// PatternSpec holds the definable fields of a pattern as plain text: weekdays by English name in
// any case (Monday), clock times as HH:MM.
type PatternSpec struct {
	Name            string
	Zone            string
	Weekdays        []string
	Start           string
	End             string
	CrossesMidnight bool
	Breaks          []BreakInput
}

// DefinePatternCmd defines a pattern at a site under a shift code.
type DefinePatternCmd struct {
	Site string
	Code string
	PatternSpec
}

// RedefinePatternCmd replaces every definable field of the pattern of a site and shift code.
type RedefinePatternCmd struct {
	Site string
	Code string
	PatternSpec
}

// DeclareShiftCmd declares a one-off shift that belongs to no pattern.
type DeclareShiftCmd struct {
	Site   string
	Code   string
	Date   string
	Window WindowInput
	Breaks []BreakInput
}

// ShiftQuery filters a listing of shifts. Site is required; the other fields narrow when set.
// From and To are inclusive local dates (YYYY-MM-DD), Status is SCHEDULED or CANCELLED, Limit is
// 1..MaxListLimit (0 means DefaultListLimit) and Cursor is the NextCursor of the previous page.
type ShiftQuery struct {
	Site   string
	From   string
	To     string
	Code   string
	Status string
	Limit  int
	Cursor string
}

func plannedBreaks(in []BreakInput) []calendar.PlannedBreak {
	if len(in) == 0 {
		return nil
	}
	out := make([]calendar.PlannedBreak, 0, len(in))
	for _, b := range in {
		out = append(out, calendar.PlannedBreak{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out
}

// window reads the two instants; text that is not RFC 3339 is calendar.ErrInvalidWindow.
func (w WindowInput) window() (calendar.Window, error) {
	start, err := time.Parse(time.RFC3339, w.Start)
	if err != nil {
		return calendar.Window{}, calendar.ErrInvalidWindow
	}
	end, err := time.Parse(time.RFC3339, w.End)
	if err != nil {
		return calendar.Window{}, calendar.ErrInvalidWindow
	}
	return calendar.Window{Start: start, End: end}, nil
}

// definition reads the spec into a domain definition; a weekday that is not an English day name
// is calendar.ErrInvalidWeekdays.
func (p PatternSpec) definition() (calendar.PatternDefinition, error) {
	start, err := shared.ParseTimeOfDay(p.Start)
	if err != nil {
		return calendar.PatternDefinition{}, err
	}
	end, err := shared.ParseTimeOfDay(p.End)
	if err != nil {
		return calendar.PatternDefinition{}, err
	}
	days, err := weekdays(p.Weekdays)
	if err != nil {
		return calendar.PatternDefinition{}, err
	}
	return calendar.PatternDefinition{
		Name: p.Name, Zone: p.Zone, Weekdays: days, Start: start, End: end,
		CrossesMidnight: p.CrossesMidnight, Breaks: plannedBreaks(p.Breaks),
	}, nil
}

func weekdays(names []string) ([]time.Weekday, error) {
	out := make([]time.Weekday, 0, len(names))
	for _, n := range names {
		day, ok := weekday(n)
		if !ok {
			return nil, calendar.ErrInvalidWeekdays
		}
		out = append(out, day)
	}
	return out, nil
}

func weekday(name string) (time.Weekday, bool) {
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(d.String(), name) {
			return d, true
		}
	}
	return 0, false
}

// patternKey parses the identity of a pattern.
func patternKey(site, code string) (shared.SiteCode, shared.ShiftCode, error) {
	st, err := shared.NewSiteCode(site)
	if err != nil {
		return "", "", err
	}
	c, err := shared.NewShiftCode(code)
	if err != nil {
		return "", "", err
	}
	return st, c, nil
}
