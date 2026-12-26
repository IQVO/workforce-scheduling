package calendar

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// LoadZone loads a zone by its canonical IANA name with the rule the patterns use: ErrInvalidZone for a name that is not
// one (a legacy link, a name in the wrong case, "Local"). Other packages that write a wall clock in a zone read the zone
// through it, so a zone is accepted in one way in the whole context.
func LoadZone(name string) (*time.Location, error) { return loadZone(name) }

// WallInstant returns the instant at which the wall clock of the zone shows the local time on the date, and false when
// it never does (the hour skipped when clocks go forward). A time shown twice (the hour repeated when clocks go back)
// is the earlier instant: the daylight-saving rule of Occurrence, for every caller that turns a local day into time.
func WallInstant(loc *time.Location, date shared.LocalDate, at shared.TimeOfDay) (time.Time, bool) {
	return resolveWall(loc, date, at)
}
