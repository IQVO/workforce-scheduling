package kpi

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// MaxWindowDays is the longest window a report is asked over, both ends included: a year and a leap day.
const MaxWindowDays = 366

// ErrInvalidWindow marks a window with an end before its start, a missing end or a span above MaxWindowDays.
var ErrInvalidWindow = errors.New("kpi: the window must run from a day to a day on or after it, at most 366 days")

// Window is a range of shift dates, both ends included.
type Window struct{ From, To shared.LocalDate }

// NewWindow checks the window.
func NewWindow(from, to shared.LocalDate) (Window, error) {
	if !from.Valid() || !to.Valid() || to.Before(from) || from.DaysUntil(to)+1 > MaxWindowDays {
		return Window{}, ErrInvalidWindow
	}
	return Window{From: from, To: to}, nil
}

// Days is the number of days of the window.
func (w Window) Days() int { return w.From.DaysUntil(w.To) + 1 }

// WeekStart is the Monday of the ISO week of the day: weeks are cut as the report cuts the stability of a roster.
func WeekStart(d shared.LocalDate) shared.LocalDate {
	return d.AddDays(-((int(d.Weekday()) + 6) % 7))
}

// Ratio is num over den, and false when den is not above zero: a rate over nothing is undefined, never 0.
func Ratio(num, den int) (float64, bool) {
	if den <= 0 {
		return 0, false
	}
	return float64(num) / float64(den), true
}

// Counted is the heads of a roster that count toward a requirement: never more than it requires, so a surplus on one path
// or shift does not pay for a gap on another and the share stays in [0,1].
func Counted(required, published int) int { return min(required, published) }

// CoverageRow is the coverage of one site-day on one path, summed over the shifts of the day. Counted is the sum of
// Counted over those shifts.
type CoverageRow struct {
	Date      shared.LocalDate
	Path      shared.QualificationName
	Required  int
	Published int
	Counted   int
}

// Gap is the heads still missing: required minus counted, never negative.
func (r CoverageRow) Gap() int { return r.Required - r.Counted }

// Surplus is the heads beyond what was required.
func (r CoverageRow) Surplus() int { return r.Published - r.Counted }

// Coverage is counted over required, a share in [0,1]; undefined where nothing is required.
func (r CoverageRow) Coverage() (float64, bool) { return Ratio(r.Counted, r.Required) }

// CoverageTotals is the sum of coverage rows.
type CoverageTotals struct{ Required, Published, Counted int }

// Add folds a row in.
func (t *CoverageTotals) Add(r CoverageRow) {
	t.Required += r.Required
	t.Published += r.Published
	t.Counted += r.Counted
}

// Gap, Surplus and Coverage are the formulas of CoverageRow over the sums.
func (t CoverageTotals) Gap() int                  { return t.Required - t.Counted }
func (t CoverageTotals) Surplus() int              { return t.Published - t.Counted }
func (t CoverageTotals) Coverage() (float64, bool) { return Ratio(t.Counted, t.Required) }

// StabilityRow is the late changes of one site-week (the Monday is Week).
type StabilityRow struct {
	Week           shared.LocalDate
	Added, Removed int
}

// LateChanges is every change made inside the notice window.
func (r StabilityRow) LateChanges() int { return r.Added + r.Removed }

// StabilityTotals is the sum of stability rows.
type StabilityTotals struct{ Added, Removed int }

// Add folds a row in.
func (t *StabilityTotals) Add(r StabilityRow) {
	t.Added += r.Added
	t.Removed += r.Removed
}

// LateChanges is every change made inside the notice window.
func (t StabilityTotals) LateChanges() int { return t.Added + t.Removed }

// AdherenceRow is the misses of one shift of one site-day, as counts of heads: how many of the assignments of the shift
// were scheduled, and of those how many were announced as no show and as late. It never says which.
type AdherenceRow struct {
	Date    shared.LocalDate
	Shift   shared.ShiftCode
	Heads   int
	NoShows int
	Late    int
}

// Misses is the no shows and the late starts.
func (r AdherenceRow) Misses() int { return r.NoShows + r.Late }

// NoShowRate, LateRate and MissRate are shares of the heads; undefined for a shift with none.
func (r AdherenceRow) NoShowRate() (float64, bool) { return Ratio(r.NoShows, r.Heads) }
func (r AdherenceRow) LateRate() (float64, bool)   { return Ratio(r.Late, r.Heads) }
func (r AdherenceRow) MissRate() (float64, bool)   { return Ratio(r.Misses(), r.Heads) }

// AdherenceTotals is the sum of adherence rows.
type AdherenceTotals struct{ Heads, NoShows, Late int }

// Add folds a row in.
func (t *AdherenceTotals) Add(r AdherenceRow) {
	t.Heads += r.Heads
	t.NoShows += r.NoShows
	t.Late += r.Late
}

// NoShowRate, LateRate and MissRate are the formulas of AdherenceRow over the sums.
func (t AdherenceTotals) NoShowRate() (float64, bool) { return Ratio(t.NoShows, t.Heads) }
func (t AdherenceTotals) LateRate() (float64, bool)   { return Ratio(t.Late, t.Heads) }
func (t AdherenceTotals) MissRate() (float64, bool)   { return Ratio(t.NoShows+t.Late, t.Heads) }

// FlexRow is the flex offers of one site-day, by the date of the shift they are on.
//
// VetOpened and VetFilled count offers (an offer is filled when it closed FILLED). VetEndedHeadsOffered and
// VetEndedHeadsAccepted count heads over the VET offers that have ended, whatever the reason (the fill rate of ADR 0019).
// VtoOpened counts VTO offers, VtoHeadsOffered and VtoHeadsAccepted the heads of every VTO offer, open or ended.
type FlexRow struct {
	Date                                         shared.LocalDate
	VetOpened, VetFilled                         int
	VetEndedHeadsOffered, VetEndedHeadsAccepted  int
	VtoOpened, VtoHeadsOffered, VtoHeadsAccepted int
}

// VetFillRate is the VET offers filled over the VET offers opened.
func (r FlexRow) VetFillRate() (float64, bool) { return Ratio(r.VetFilled, r.VetOpened) }

// VetHeadFillRate is the heads taken over the heads offered, over the VET offers that ended.
func (r FlexRow) VetHeadFillRate() (float64, bool) {
	return Ratio(r.VetEndedHeadsAccepted, r.VetEndedHeadsOffered)
}

// VtoUptake is the VTO heads taken over the VTO heads offered.
func (r FlexRow) VtoUptake() (float64, bool) { return Ratio(r.VtoHeadsAccepted, r.VtoHeadsOffered) }

// FlexTotals is the sum of flex rows; it has the rates of a row over the sums.
type FlexTotals struct{ FlexRow }

// Add folds a row in.
func (t *FlexTotals) Add(r FlexRow) {
	t.VetOpened += r.VetOpened
	t.VetFilled += r.VetFilled
	t.VetEndedHeadsOffered += r.VetEndedHeadsOffered
	t.VetEndedHeadsAccepted += r.VetEndedHeadsAccepted
	t.VtoOpened += r.VtoOpened
	t.VtoHeadsOffered += r.VtoHeadsOffered
	t.VtoHeadsAccepted += r.VtoHeadsAccepted
}

// Summary is every KPI of one site over one window, as the sums of the rows the lists serve.
type Summary struct {
	Site      shared.SiteCode
	Window    Window
	Coverage  CoverageTotals
	Stability StabilityTotals
	Adherence AdherenceTotals
	Flex      FlexTotals
}

// Unavailable is a KPI this context cannot compute from its own events: it says so and names the field that is missing.
type Unavailable struct {
	Available    bool
	Reason       string
	MissingField string
}

// OvertimeShare is the overtime share of scheduled hours: scheduled minutes above the regular threshold of the site's work
// rules, over scheduled minutes. The work rules of a site (WorkRulePolicyChanged) carry the longest shift, the rest, the
// WEEKLY MAXIMUM, the consecutive days and the notice, and the roster refuses any week above the maximum: no event says
// where regular time ends and overtime begins, so the figure is not available and is not invented from the maximum.
func OvertimeShare() Unavailable {
	return Unavailable{
		Reason:       "the work rules of a site carry a weekly maximum the roster never lets a week pass, and no regular threshold: nothing says where overtime begins",
		MissingField: "regular_weekly_minutes on WorkRulePolicyChanged (the minutes of a week above which scheduled time is overtime)",
	}
}
