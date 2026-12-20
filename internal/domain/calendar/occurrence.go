package calendar

import (
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunsOn reports whether the pattern's weekdays include the weekday of the date.
func (p ShiftPattern) RunsOn(date shared.LocalDate) bool {
	return slices.Contains(p.def.Weekdays, date.Weekday())
}

// Occurrence returns the window of the shift that STARTS on the local date. The clock
// times are the wall-clock times of the pattern's zone on their own dates, so across a
// DST change the local times hold and the real length may differ from the nominal one;
// the end falls on the next date when the shift crosses midnight. A wall-clock time that
// does not exist (the hour skipped when clocks go forward) is refused with
// ErrInvalidWindow; a wall-clock time that exists twice (the hour repeated when clocks go
// back) resolves to its first occurrence. ErrInvalidWindow is also returned when the real
// length leaves 30 minutes..16 hours. A retired pattern returns ErrPatternRetired and a
// date outside the pattern's weekdays ErrPatternDoesNotRun.
func (p ShiftPattern) Occurrence(date shared.LocalDate) (Window, error) {
	if p.status == PatternRetired {
		return Window{}, ErrPatternRetired
	}
	if !date.Valid() {
		return Window{}, shared.ErrInvalidLocalDate
	}
	if !p.RunsOn(date) {
		return Window{}, ErrPatternDoesNotRun
	}
	endDate := date
	if p.def.CrossesMidnight {
		endDate = date.AddDays(1)
	}
	start, startOk := resolveWall(p.loc, date, p.def.Start)
	end, endOk := resolveWall(p.loc, endDate, p.def.End)
	if !startOk || !endOk || !end.After(start) || !lengthInRange(lengthMinutes(start, end)) {
		return Window{}, ErrInvalidWindow
	}
	return Window{Start: start, End: end}, nil
}

// DatesBetween returns, ascending, the dates in the inclusive range on which the pattern
// runs. A range that ends before it starts or spans more than MaxScheduleRangeDays days
// is ErrInvalidRange.
func (p ShiftPattern) DatesBetween(from, to shared.LocalDate) ([]shared.LocalDate, error) {
	if !from.Valid() || !to.Valid() || to.Before(from) || from.DaysUntil(to)+1 > MaxScheduleRangeDays {
		return nil, ErrInvalidRange
	}
	var dates []shared.LocalDate
	for d := from; !d.After(to); d = d.AddDays(1) {
		if p.RunsOn(d) {
			dates = append(dates, d)
		}
	}
	return dates, nil
}

// resolveWall returns the instant at which the zone's wall clock shows the local time on
// the date, and false when the wall clock never shows it. A time shown twice resolves to
// the earlier instant. The result does not depend on how time.Date picks between the two.
func resolveWall(loc *time.Location, date shared.LocalDate, at shared.TimeOfDay) (time.Time, bool) {
	wall := time.Date(date.Year, date.Month, date.Day, at.Hour, at.Minute, 0, 0, time.UTC)
	var best time.Time
	found := false
	for _, probe := range [2]time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, offset := wall.Add(probe).In(loc).Zone()
		candidate := wall.Add(-time.Duration(offset) * time.Second).In(loc)
		if !showsWall(candidate, date, at) {
			continue
		}
		if !found || candidate.Before(best) {
			best, found = candidate, true
		}
	}
	return best, found
}

func showsWall(t time.Time, date shared.LocalDate, at shared.TimeOfDay) bool {
	y, m, d := t.Date()
	return y == date.Year && m == date.Month && d == date.Day && t.Hour() == at.Hour && t.Minute() == at.Minute
}
