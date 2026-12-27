package kpi

import "github.com/claudioed/workforce-scheduling/internal/domain/shared"

// The overtime share is computed per SHIFT, not per week: a shift's minutes up to the regular shift of the site are regular
// and the minutes beyond are overtime. A weekly overtime needs the weekly sum of each associate, and a projection that keeps
// no associate cannot have it (it would be a per-associate series); the per-shift form needs only the length of a shift and
// how many heads work it. Nothing here enforces anything: it decides what a report calls overtime.

// ReasonNoRegularThreshold is why a site's overtime is not available: its work rules define no regular shift.
const ReasonNoRegularThreshold = "no-regular-threshold"

// MissingRegularShift names the field a site must set for its overtime to be computed.
const MissingRegularShift = "regular_shift_minutes on the work rules of the site (WorkRulePolicyChanged)"

// OvertimeOf is the overtime of ONE head on ONE shift: the minutes of the shift beyond the regular shift, never negative.
// A regular shift of 0 is none (a site that defines no threshold): nothing is overtime, and the caller does not count the
// head's minutes at all.
func OvertimeOf(shiftMinutes, regularShiftMinutes int) int {
	if regularShiftMinutes <= 0 || shiftMinutes <= regularShiftMinutes {
		return 0
	}
	return shiftMinutes - regularShiftMinutes
}

// WorkRuleFact is what WorkRulePolicyChanged says that the projection keeps: the regular shift of a site, 0 when the policy
// defines none. The policy is a whole-policy message of its site, so the highest version wins.
type WorkRuleFact struct {
	Site    shared.SiteCode
	Regular int
	Version int64
}

func (WorkRuleFact) isFact() {}

// The bounds of a regular shift: those of the work rules.
const (
	minRegularShiftMinutes = 60
	maxRegularShiftMinutes = 960
)

// Validate implements Fact.
func (f WorkRuleFact) Validate() error {
	if !f.Site.Valid() {
		return invalid("site is not a site code")
	}
	if f.Version < 1 {
		return invalid("version must be at least 1")
	}
	if f.Regular != 0 && (f.Regular < minRegularShiftMinutes || f.Regular > maxRegularShiftMinutes) {
		return invalid("regular_shift_minutes must be absent or 60..960")
	}
	return nil
}

// OvertimeRow is the scheduled heads of one site-day (or site-week): how many, the minutes they are scheduled for, and how
// many of those minutes are overtime. Heads whose shift had no regular shift in effect when they were projected are counted
// apart (UncountedHeads) and are in neither minutes: there is no overtime to speak of for them. It never says which heads.
type OvertimeRow struct {
	Date             shared.LocalDate
	Heads            int
	ScheduledMinutes int
	OvertimeMinutes  int
	UncountedHeads   int
}

// Share is the overtime minutes over the scheduled minutes of the heads that had a regular shift; undefined over none.
func (r OvertimeRow) Share() (float64, bool) { return Ratio(r.OvertimeMinutes, r.ScheduledMinutes) }

// OvertimeTotals is the sum of overtime rows.
type OvertimeTotals struct{ Heads, ScheduledMinutes, OvertimeMinutes, UncountedHeads int }

// Add folds a row in.
func (t *OvertimeTotals) Add(r OvertimeRow) {
	t.Heads += r.Heads
	t.ScheduledMinutes += r.ScheduledMinutes
	t.OvertimeMinutes += r.OvertimeMinutes
	t.UncountedHeads += r.UncountedHeads
}

// Share is the formula of OvertimeRow over the sums (the ratio of the sums, never the mean of the shares).
func (t OvertimeTotals) Share() (float64, bool) { return Ratio(t.OvertimeMinutes, t.ScheduledMinutes) }

// OvertimeAvailability says whether the overtime of ONE site is available, and how many sites the figure covers (this
// projection answers per site: 1 or 0). A site is included when it has heads counted under a regular shift or defines one now.
type OvertimeAvailability struct {
	Available     bool
	SitesIncluded int
	Reason        string
	MissingField  string
}

// Availability judges a site from its totals over the window and whether its work rules define a regular shift now.
func (t OvertimeTotals) Availability(definedNow bool) OvertimeAvailability {
	if t.Heads > 0 || definedNow {
		return OvertimeAvailability{Available: true, SitesIncluded: 1}
	}
	return OvertimeAvailability{Reason: ReasonNoRegularThreshold, MissingField: MissingRegularShift}
}
