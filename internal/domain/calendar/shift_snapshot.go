package calendar

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ShiftSnapshot is the persisted form of a ScheduledShift.
type ShiftSnapshot struct {
	Id             string
	Site           string
	Date           string
	Code           string
	Start          time.Time
	End            time.Time
	Breaks         []PlannedBreak
	Status         string
	CancelReason   string
	PatternVersion int64
	Version        int64
}

// Snapshot returns the persisted form of the shift. Pending events are not part of it.
func (s ScheduledShift) Snapshot() ShiftSnapshot {
	return ShiftSnapshot{
		Id: s.id.String(), Site: s.site.String(), Date: s.date.String(), Code: s.code.String(),
		Start: s.start, End: s.end, Breaks: copyBreaks(s.breaks), Status: string(s.status),
		CancelReason: s.cancelReason.String(), PatternVersion: int64(s.patternVersion), Version: int64(s.version),
	}
}

// RestoreShift rebuilds a shift from its snapshot and re-checks every invariant; any broken
// invariant is ErrInvalidSnapshot (wrapping the cause when there is one). The restored
// shift has no pending events.
func RestoreShift(snap ShiftSnapshot) (*ScheduledShift, error) {
	date, err := shared.ParseLocalDate(snap.Date)
	if err != nil {
		return nil, snapshotError(err)
	}
	s := &ScheduledShift{
		id: shared.ScheduledShiftId(snap.Id), site: shared.SiteCode(snap.Site), date: date, code: shared.ShiftCode(snap.Code),
		start: snap.Start, end: snap.End, breaks: copyBreaks(snap.Breaks), status: ShiftStatus(snap.Status),
		cancelReason: shared.ReasonCode(snap.CancelReason), patternVersion: shared.Version(snap.PatternVersion),
		version: shared.Version(snap.Version),
	}
	if err := s.validateShape(); err != nil {
		return nil, snapshotError(err)
	}
	if !s.validLifecycle() {
		return nil, ErrInvalidSnapshot
	}
	return s, nil
}

// validLifecycle checks the fields that depend on the status and the counters.
func (s *ScheduledShift) validLifecycle() bool {
	if s.patternVersion < 0 {
		return false
	}
	if s.status == ShiftStatusScheduled {
		return s.cancelReason == "" && s.version >= 1
	}
	return s.status == ShiftStatusCancelled && s.cancelReason.Valid() && s.version >= 2
}
