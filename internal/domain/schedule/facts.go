package schedule

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Window is a span of time as two instants: a shift, or a time the associate cannot work.
type Window struct {
	Start time.Time
	End   time.Time
}

// Overlaps reports whether the two windows share a moment. Windows that only touch (one ends when the
// other starts) do not overlap.
func (w Window) Overlaps(o Window) bool { return w.Start.Before(o.End) && o.Start.Before(w.End) }

// Minutes is the length of the window in whole minutes of elapsed time.
func (w Window) Minutes() int { return int(w.End.Sub(w.Start) / time.Minute) }

// ShiftFact is what the roster needs to know of a scheduled shift of the calendar: where it is, when it
// starts and ends, on which local day it starts and whether it was cancelled. The day is the local date
// of the site the calendar gives the shift: weeks and runs of days are counted on it, so the zone and
// the daylight saving changes of the site are already inside it.
type ShiftFact struct {
	Id        shared.ScheduledShiftId
	Site      shared.SiteCode
	Date      shared.LocalDate
	Window    Window
	Cancelled bool
}

// Booking is another assignment of an associate, in any other schedule of any site.
type Booking struct {
	Shift  shared.ScheduledShiftId
	Date   shared.LocalDate
	Window Window
}

// AssociateFact is what the roster needs to know of an associate: the home site and qualifications of the
// work profile, the bookings of the associate in other schedules around the shifts being judged (the
// days of a week and of the longest run of days before and after) and the windows the associate cannot
// work, and the windows of the APPROVED time off of the associate, which block the roster by a rule of their own
// (ErrAssignmentInsideTimeOff) so a refusal says why. A request that is only REQUESTED, declined or cancelled is not
// among them.
type AssociateFact struct {
	HomeSite       shared.SiteCode
	Qualifications []profile.Qualification
	Others         []Booking
	Blocked        []Window
	TimeOff        []Window
}

// Facts are the values a command is judged by. A shift or an associate that is not in the maps does not
// exist: ErrShiftNotSchedulable and ErrNoProfile. Rules is nil for a site without a policy: the rest, weekly
// and consecutive day rules are skipped then, and so is the notice of a late change.
type Facts struct {
	Shifts     map[shared.ScheduledShiftId]ShiftFact
	Associates map[shared.AssociateId]AssociateFact
	Rules      *rules.Rules
}
