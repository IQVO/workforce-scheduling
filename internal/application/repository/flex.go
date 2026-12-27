package repository

import (
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidFlexFilter is returned by a flex offer repository for a filter it cannot serve: a non-positive limit, a kind or a
// state that is not one, or a position that is not a key.
var ErrInvalidFlexFilter = errors.New("repository: invalid flex offer filter")

// FlexCursor is the key a listing of offers is ordered by: the site, the scheduled shift, the path and the id, each in byte order.
type FlexCursor struct {
	Site  shared.SiteCode
	Shift shared.ScheduledShiftId
	Path  shared.QualificationName
	Id    flex.Id
}

// FlexFilter narrows a listing of offers. A zero field narrows nothing, except Limit, which must be positive. The listing is
// ordered by (site, scheduled shift, path, id) in byte order and starts strictly after After.
type FlexFilter struct {
	Site  shared.SiteCode
	Shift shared.ScheduledShiftId
	Path  shared.QualificationName
	Kind  flex.Kind
	State flex.State
	After *FlexCursor
	Limit int
}

// FlexSummary is an offer as a listing serves it: everything but the acceptances, with how many there are.
type FlexSummary struct {
	Id            flex.Id
	Site          shared.SiteCode
	Shift         shared.ScheduledShiftId
	Path          shared.QualificationName
	Kind          flex.Kind
	Heads         int
	HeadsAccepted int
	Opens         time.Time
	Closes        time.Time
	Reason        flex.Reason
	State         flex.State
	CloseReason   flex.CloseReason
	Version       int64
	OpenedAt      time.Time
	ClosedAt      time.Time
	UpdatedAt     time.Time
}
