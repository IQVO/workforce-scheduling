package calendar

import (
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Reschedule gives a shift that has not started a new window and breaks on the same local
// date. A cancelled shift is ErrShiftCancelled, a shift whose start is not after now is
// ErrShiftStarted, a window on another local date is ErrShiftDateChanged, and a window and
// breaks equal to the current ones are ErrNoChange (nothing is raised). Otherwise the version
// goes up and ShiftScheduled is raised again with the full current state.
func (s *ScheduledShift) Reschedule(now time.Time, window Window, breaks []PlannedBreak) error {
	if s.status == ShiftStatusCancelled {
		return ErrShiftCancelled
	}
	if !now.Before(s.start) {
		return ErrShiftStarted
	}
	if err := validateWindow(window, breaks); err != nil {
		return err
	}
	if !startsOn(window.Start, s.date) {
		return ErrShiftDateChanged
	}
	if window.Start.Equal(s.start) && window.End.Equal(s.end) && slices.Equal(copyBreaks(breaks), s.breaks) {
		return ErrNoChange
	}
	s.start, s.end, s.breaks = window.Start, window.End, copyBreaks(breaks)
	s.version = s.version.Next()
	s.raiseScheduled(now)
	return nil
}

// Cancel cancels the shift with a reason code. A cancelled shift is ErrAlreadyCancelled
// (callers that need idempotence map it) and a shift whose end is not after now is
// ErrShiftEnded. A shift that is under way can still be cancelled.
func (s *ScheduledShift) Cancel(now time.Time, reason shared.ReasonCode) error {
	if !reason.Valid() {
		return shared.ErrInvalidReasonCode
	}
	if s.status == ShiftStatusCancelled {
		return ErrAlreadyCancelled
	}
	if !now.Before(s.end) {
		return ErrShiftEnded
	}
	s.status, s.cancelReason = ShiftStatusCancelled, reason
	s.version = s.version.Next()
	s.events = append(s.events, ShiftCancelled{
		ScheduledShiftId: s.id, Site: s.site, Date: s.date, Code: s.code, Reason: reason, Version: s.version, OccurredAt: now,
	})
	return nil
}
