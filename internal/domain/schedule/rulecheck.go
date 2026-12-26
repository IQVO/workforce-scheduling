package schedule

import (
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// breach is one rule an assignment breaks and what to tell about it: counts and minutes only.
type breach struct {
	err    error
	detail string
}

func (b breach) Error() string { return b.err.Error() + ": " + b.detail }

// Unwrap lets errors.Is find the rule.
func (b breach) Unwrap() error { return b.err }

// slot is a shift of the same associate the entry is judged against.
type slot struct {
	date   shared.LocalDate
	window Window
}

// check judges one entry against the facts and the other shifts of its associate, in the order of the
// rules: the shift, the profile, the home site, the qualification, the unavailable windows, the approved time
// off, the double booking, the rest, the weekly minutes and the consecutive days. It returns every breach; a shift that is
// not schedulable or an associate with no profile stops the check, since nothing else can be said.
func check(site shared.SiteCode, e Entry, peers []slot, f Facts) []breach {
	if shift, ok := f.Shifts[e.Shift]; !ok || shift.Cancelled {
		return []breach{{ErrShiftNotSchedulable, "the shift is cancelled or unknown"}}
	}
	af, ok := f.Associates[e.Associate]
	if !ok {
		return []breach{{ErrNoProfile, "the associate has no work profile"}}
	}
	var out []breach
	if af.HomeSite != site {
		out = append(out, breach{ErrHomeSiteMismatch, "the home site of the associate is not the site of the schedule"})
	}
	if e.IntendedPath != "" && !holds(af, e) {
		out = append(out, breach{ErrQualificationMissing, "the qualification of the intended path is not held on the day of the shift"})
	}
	for _, w := range af.Blocked {
		if w.Overlaps(e.Window) {
			out = append(out, breach{ErrAssociateUnavailable, "the shift overlaps a window the associate cannot work"})
			break
		}
	}
	for _, w := range af.TimeOff {
		if w.Overlaps(e.Window) {
			out = append(out, breach{ErrAssignmentInsideTimeOff, "the shift overlaps approved time off of the associate"})
			break
		}
	}
	if overlaps(e, peers) {
		out = append(out, breach{ErrDoubleBooked, "the shift overlaps another shift of the associate"})
	}
	if f.Rules == nil {
		return out
	}
	return append(out, limits(e, peers, *f.Rules)...)
}

func holds(af AssociateFact, e Entry) bool {
	for _, q := range af.Qualifications {
		if q.Name == e.IntendedPath && q.HeldOn(e.Date) {
			return true
		}
	}
	return false
}

func overlaps(e Entry, peers []slot) bool {
	for _, p := range peers {
		if p.window.Overlaps(e.Window) {
			return true
		}
	}
	return false
}

// limits are the rules of the policy: rest, weekly minutes, consecutive days.
func limits(e Entry, peers []slot, r rules.Rules) []breach {
	var out []breach
	if gap, ok := shortestRest(e, peers); ok && gap < r.MinRestMinutes {
		out = append(out, breach{ErrRestRule, fmt.Sprintf("%d minutes of rest to the nearest shift, the site requires %d", gap, r.MinRestMinutes)})
	}
	if total := weekMinutes(e, peers); total > r.MaxWeeklyMinutes {
		out = append(out, breach{ErrWeeklyMinutes, fmt.Sprintf("%d minutes in the week, the site allows %d", total, r.MaxWeeklyMinutes)})
	}
	if run := consecutiveRun(e, peers); run > r.MaxConsecutiveDays {
		out = append(out, breach{ErrConsecutiveDays, fmt.Sprintf("%d consecutive days, the site allows %d", run, r.MaxConsecutiveDays)})
	}
	return out
}

// shortestRest is the shortest gap, in minutes, between the entry and a shift of the same associate that
// does not overlap it; false when there is none.
func shortestRest(e Entry, peers []slot) (int, bool) {
	var gaps []int
	for _, p := range peers {
		if p.window.Overlaps(e.Window) {
			continue
		}
		gap := p.window.Start.Sub(e.Window.End)
		if gap < 0 {
			gap = e.Window.Start.Sub(p.window.End)
		}
		gaps = append(gaps, int(gap/time.Minute))
	}
	if len(gaps) == 0 {
		return 0, false
	}
	return slices.Min(gaps), true
}

// weekMinutes adds the minutes of the entry and of the peers that start in the same ISO week (Monday to
// Sunday of the local day the shift starts on).
func weekMinutes(e Entry, peers []slot) int {
	monday := e.Date.AddDays(-((int(e.Date.Weekday()) + 6) % 7))
	sunday := monday.AddDays(6)
	total := e.Window.Minutes()
	for _, p := range peers {
		if !p.date.Before(monday) && !p.date.After(sunday) {
			total += p.window.Minutes()
		}
	}
	return total
}

// consecutiveRun counts the days in a row, the day of the entry included, on which the associate starts a shift.
func consecutiveRun(e Entry, peers []slot) int {
	worked := map[shared.LocalDate]bool{e.Date: true}
	for _, p := range peers {
		worked[p.date] = true
	}
	run := 1
	for d := e.Date.AddDays(-1); worked[d]; d = d.AddDays(-1) {
		run++
	}
	for d := e.Date.AddDays(1); worked[d]; d = d.AddDays(1) {
		run++
	}
	return run
}
