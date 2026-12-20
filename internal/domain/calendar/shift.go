package calendar

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ShiftStatus is the lifecycle state of a ScheduledShift.
type ShiftStatus string

const (
	// ShiftStatusScheduled is a shift that is going to happen.
	ShiftStatusScheduled ShiftStatus = "SCHEDULED"
	// ShiftStatusCancelled is a shift that was cancelled and never changes again.
	ShiftStatusCancelled ShiftStatus = "CANCELLED"
)

// ScheduledShift is one dated shift. Its identity is the id; its natural key is the site,
// the local date it starts on and the shift code.
type ScheduledShift struct {
	id             shared.ScheduledShiftId
	site           shared.SiteCode
	date           shared.LocalDate
	code           shared.ShiftCode
	start          time.Time
	end            time.Time
	breaks         []PlannedBreak
	status         ShiftStatus
	cancelReason   shared.ReasonCode
	patternVersion shared.Version
	version        shared.Version
	events         []Event
}

// ScheduleFromPattern schedules the occurrence of a pattern on a local date. It copies the
// pattern's breaks and records the pattern version it was built from. ErrPatternDoesNotRun
// is returned when the pattern does not run that weekday and ErrPatternRetired for a
// retired pattern, ErrInvalidPattern for no pattern. now is the time the command happens and stamps the event.
func ScheduleFromPattern(now time.Time, id shared.ScheduledShiftId, p *ShiftPattern, date shared.LocalDate) (*ScheduledShift, error) {
	if p == nil {
		return nil, ErrInvalidPattern
	}
	window, err := p.Occurrence(date)
	if err != nil {
		return nil, err
	}
	return newShift(now, id, p.site, date, p.code, window, p.def.Breaks, p.version)
}

// DeclareShift schedules a one-off shift that belongs to no pattern (its pattern version is zero).
func DeclareShift(now time.Time, id shared.ScheduledShiftId, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode, window Window, breaks []PlannedBreak) (*ScheduledShift, error) {
	return newShift(now, id, site, date, code, window, breaks, 0)
}

func newShift(now time.Time, id shared.ScheduledShiftId, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode, window Window, breaks []PlannedBreak, patternVersion shared.Version) (*ScheduledShift, error) {
	s := &ScheduledShift{
		id: id, site: site, date: date, code: code, start: window.Start, end: window.End,
		breaks: copyBreaks(breaks), status: ShiftStatusScheduled, patternVersion: patternVersion, version: 1,
	}
	if err := s.validateShape(); err != nil {
		return nil, err
	}
	s.raiseScheduled(now)
	return s, nil
}

// validateShape checks the invariants of the identity, the window and the breaks.
func (s *ScheduledShift) validateShape() error {
	if !s.id.Valid() {
		return shared.ErrInvalidScheduledShiftId
	}
	if !s.site.Valid() {
		return shared.ErrInvalidSiteCode
	}
	if !s.code.Valid() {
		return shared.ErrInvalidShiftCode
	}
	if !s.date.Valid() {
		return shared.ErrInvalidLocalDate
	}
	if err := validateWindow(Window{Start: s.start, End: s.end}, s.breaks); err != nil {
		return err
	}
	if !startsOn(s.start, s.date) {
		return ErrInvalidWindow
	}
	return nil
}

// validateWindow checks a window and the breaks against its real length.
func validateWindow(w Window, breaks []PlannedBreak) error {
	if !wholeMinute(w.Start) || !wholeMinute(w.End) || !w.End.After(w.Start) {
		return ErrInvalidWindow
	}
	length := lengthMinutes(w.Start, w.End)
	if !lengthInRange(length) {
		return ErrInvalidWindow
	}
	return ValidateBreaks(breaks, length)
}

func wholeMinute(t time.Time) bool { return t.Second() == 0 && t.Nanosecond() == 0 }

// startsOn reports whether the instant falls on the date in the offset it carries.
func startsOn(start time.Time, date shared.LocalDate) bool {
	y, m, d := start.Date()
	return y == date.Year && m == date.Month && d == date.Day
}

func (s *ScheduledShift) raiseScheduled(now time.Time) {
	s.events = append(s.events, ShiftScheduled{
		ScheduledShiftId: s.id, Site: s.site, Date: s.date, Code: s.code, Start: s.start, End: s.end,
		Breaks: copyBreaks(s.breaks), PatternVersion: s.patternVersion, Version: s.version, OccurredAt: now,
	})
}

// PullEvents returns the events raised since the last call and forgets them.
func (s *ScheduledShift) PullEvents() []Event {
	events := s.events
	s.events = nil
	return events
}

// Id returns the id of the shift.
func (s ScheduledShift) Id() shared.ScheduledShiftId { return s.id }

// Site returns the site.
func (s ScheduledShift) Site() shared.SiteCode { return s.site }

// Date returns the local date the shift starts on.
func (s ScheduledShift) Date() shared.LocalDate { return s.date }

// Code returns the shift code.
func (s ScheduledShift) Code() shared.ShiftCode { return s.code }

// Window returns the start and end instants, each with its zone offset.
func (s ScheduledShift) Window() Window { return Window{Start: s.start, End: s.end} }

// Breaks returns a copy of the planned breaks.
func (s ScheduledShift) Breaks() []PlannedBreak { return copyBreaks(s.breaks) }

// Status returns the lifecycle state.
func (s ScheduledShift) Status() ShiftStatus { return s.status }

// CancelReason returns the reason of the cancellation, empty unless cancelled.
func (s ScheduledShift) CancelReason() shared.ReasonCode { return s.cancelReason }

// PatternVersion returns the pattern version the shift was built from, zero for a one-off shift.
func (s ScheduledShift) PatternVersion() shared.Version { return s.patternVersion }

// Version returns the version of the shift.
func (s ScheduledShift) Version() shared.Version { return s.version }
