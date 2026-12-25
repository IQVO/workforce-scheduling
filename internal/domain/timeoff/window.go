package timeoff

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var midnight = shared.TimeOfDay{}

// InstantWindow is the window between two instants, which must be whole minutes, the end after the start, at most 366 days
// of 24 hours apart and in the years 2000 to 2100. The window is kept in UTC; the offset the instants were written with
// does not matter.
func InstantWindow(start, end time.Time) (Window, error) {
	w := Window{Start: start.UTC(), End: end.UTC()}
	if !wholeMinute(w.Start) || !wholeMinute(w.End) || !inYears(w) {
		return Window{}, ErrInvalidWindow
	}
	if m := w.Minutes(); m < 1 || m > MaxWindowMinutes {
		return Window{}, ErrInvalidWindow
	}
	return w, nil
}

// DateWindow is the window of the local days from..to, both included, in the zone: from the start of the first day to the
// start of the day after the last, so a window of days never loses or gains the hour of a clock change. At most 366 days. A
// zone that has no midnight on one of the two days (the clocks go forward at midnight) refuses it: the rule of the shift
// calendar, which refuses a wall time that never shows. The zone is an IANA name written as the patterns write it.
func DateWindow(zone string, from, to shared.LocalDate) (Window, error) {
	loc, err := calendar.LoadZone(zone)
	if err != nil {
		return Window{}, err
	}
	if !from.Valid() || !to.Valid() {
		return Window{}, shared.ErrInvalidLocalDate
	}
	if days := from.DaysUntil(to) + 1; days < 1 || days > MaxWindowDays {
		return Window{}, ErrInvalidWindow
	}
	start, ok := calendar.WallInstant(loc, from, midnight)
	if !ok {
		return Window{}, ErrInvalidWindow
	}
	end, ok := calendar.WallInstant(loc, to.AddDays(1), midnight)
	if !ok {
		return Window{}, ErrInvalidWindow
	}
	w := Window{Start: start.UTC(), End: end.UTC()}
	if !inYears(w) {
		return Window{}, ErrInvalidWindow
	}
	return w, nil
}

// valid is the shape every window of an aggregate holds, whichever constructor made it, and the shape a snapshot is
// restored by.
func (w Window) valid() bool {
	if !wholeMinute(w.Start) || !wholeMinute(w.End) || !inYears(w) {
		return false
	}
	m := w.Minutes()
	return m >= 1 && m <= MaxElapsedMinutes
}

func wholeMinute(t time.Time) bool { return t.Second() == 0 && t.Nanosecond() == 0 }

func inYears(w Window) bool {
	return w.Start.Year() >= shared.MinYear && w.End.Year() <= shared.MaxYear
}
