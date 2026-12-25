package repository

import (
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidAdherenceFilter is returned by an adherence reader for a filter it cannot serve: a non-positive limit, a
// status that is none of the six, a day range that is inverted, or a position that is not a key.
var ErrInvalidAdherenceFilter = errors.New("repository: invalid adherence filter")

// AdherenceFilter narrows a listing of adherence rows. A zero field narrows nothing, except Limit, which must be
// positive. Status is "" or one of the statuses. From and To are local dates of the shift (in the zone of its site),
// both ends inclusive; the zero LocalDate narrows nothing. The listing is ordered by the bytes of (site, scheduled
// shift id, associate) and starts strictly after After.
type AdherenceFilter struct {
	Site      shared.SiteCode
	Associate shared.AssociateId
	Shift     shared.ScheduledShiftId
	Status    adherence.Status
	From, To  shared.LocalDate
	After     *AdherencePosition
	Limit     int
}

// AdherencePosition is a place in the order of a listing: the key of a row and its site.
type AdherencePosition struct {
	Site shared.SiteCode
	Key  adherence.Key
}

// AdherenceEntry is an adherence row as the reader serves it: the stored row and what is read beside it, at the
// moment of the read, from the calendar. ShiftCancelled is true when the calendar holds the scheduled shift and has
// cancelled it: such a row is never judged by the sweeper and stays as it was.
type AdherenceEntry struct {
	adherence.Row
	ShiftCancelled bool
}

// UnmatchedAttendanceFilter pages the stored facts that name no site, in the byte order of their CloudEvents id.
type UnmatchedAttendanceFilter struct {
	After string
	Limit int
}

// UnmatchedAttendance is a stored attendance fact without a site, with the instant it was received.
type UnmatchedAttendance struct {
	adherence.Record
	ReceivedAt time.Time
}
