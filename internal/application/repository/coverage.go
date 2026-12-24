package repository

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidCoverageFilter is returned by a coverage reader for a filter it cannot serve: a non-positive limit, a
// gap that is neither open nor closed, or a position that is not a key.
var ErrInvalidCoverageFilter = errors.New("repository: invalid coverage filter")

// Gap filters of a coverage listing.
const (
	GapOpen   = "open"
	GapClosed = "closed"
)

// CoverageFilter narrows a listing of coverage rows. A zero field narrows nothing, except Limit, which must be
// positive. Gap is "", GapOpen (the gap is above zero) or GapClosed (it is zero). The listing is ordered by the
// bytes of (site, scheduled shift id, path) and starts strictly after After.
type CoverageFilter struct {
	Site  shared.SiteCode
	Shift shared.ScheduledShiftId
	Path  shared.QualificationName
	Gap   string
	After *CoveragePosition
	Limit int
}

// CoveragePosition is a place in the order of a listing: the key of a row and its site.
type CoveragePosition struct {
	Site shared.SiteCode
	Key  coverage.Key
}

// UnmatchedFilter pages the stored plans that name no scheduled shift, in the byte order of their key.
type UnmatchedFilter struct {
	After *coverage.PlanKey
	Limit int
}

// CoverageEntry is a coverage row as the reader serves it: the stored row and what is read beside it, at the moment of
// the read, from the calendar. ShiftCancelled is true when the calendar holds the scheduled shift and has cancelled it
// (a shift this database does not hold is not cancelled). It is not part of the row: the coverage counts the
// assignments of a cancelled shift as they stand, because the schedule keeps them (ADR 0013).
type CoverageEntry struct {
	coverage.Row
	ShiftCancelled bool
}
