package coverage

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Row is the coverage of one (scheduled shift, path).
type Row struct {
	Key  Key
	Site shared.SiteCode
	// Required and RequiredVersion are the heads of the plan the row was computed from, and its version; both are
	// zero while no plan names the key (the row exists because a roster did).
	Required        int
	RequiredVersion int64
	// Published counts the assignments of PUBLISHED schedules whose intended path is the path; Draft the same for
	// DRAFT schedules. Only Published counts towards the gap, as only a published roster is announced.
	Published int
	Draft     int
	Gap       int
	// SiteMismatch marks a plan of a site other than the one of the shift: the row is kept and never announced.
	SiteMismatch bool
	// Announced is whether an event was ever raised for the row; LastGap is the gap of the last one.
	Announced bool
	LastGap   int
	// Version grows by one with every change of what the row says, so a consumer keeps the highest.
	Version   int64
	UpdatedAt time.Time
}

// Need is the plan a recompute found for a key.
type Need struct {
	Site    shared.SiteCode
	Heads   int
	Version int64
}

// Measure is what a recompute read for one key: the plan that names it (nil when none), the heads of the published
// and of the draft schedules, and the site of the shift (empty when the shift is not known here).
type Measure struct {
	Need      *Need
	Published int
	Draft     int
	ShiftSite shared.SiteCode
}

// Gap is the heads still missing: the required heads less the published ones, never below zero.
func Gap(required, published int) int { return max(0, required-published) }

// ShouldRaise decides whether a gap is news: a row that never raised an event raises one for a gap above zero (a
// first computation with no gap raises nothing), a row that did raises one whenever the gap differs from the one it
// announced last, so the fall back to zero is announced once and a gap that opens again is announced again, and
// never twice for one value. A row whose plan is of another site than its shift raises nothing.
func ShouldRaise(gap int, announced bool, last int, mismatch bool) bool {
	if mismatch {
		return false
	}
	if !announced {
		return gap > 0
	}
	return gap != last
}

// Recompute returns the row after a recompute. prev is the stored row, nil when none is; site names the new row
// when there is none (the site of the roster or of the plan that caused the recompute). at stamps a changed row.
// changed is whether anything the row says moved, in which case the version is one higher (a new row starts at 1);
// raise is whether the gap is news, in which case the row already records it as announced at its new version.
func Recompute(prev *Row, key Key, site shared.SiteCode, m Measure, at time.Time) (next Row, changed, raise bool) {
	next = Row{Key: key, Site: site, Published: m.Published, Draft: m.Draft}
	if prev != nil {
		next.Site, next.Announced, next.LastGap, next.Version, next.UpdatedAt = prev.Site, prev.Announced, prev.LastGap, prev.Version, prev.UpdatedAt
	}
	if m.Need != nil {
		next.Site, next.Required, next.RequiredVersion = m.Need.Site, m.Need.Heads, m.Need.Version
	}
	next.Gap = Gap(next.Required, next.Published)
	next.SiteMismatch = m.ShiftSite != "" && m.ShiftSite != next.Site
	changed = prev == nil || differs(*prev, next)
	if changed {
		next.Version, next.UpdatedAt = next.Version+1, at
	}
	raise = ShouldRaise(next.Gap, next.Announced, next.LastGap, next.SiteMismatch)
	if raise {
		next.Announced, next.LastGap = true, next.Gap
	}
	return next, changed, raise
}

// differs reports whether the facts of two rows differ; the announcement and the version are not facts.
func differs(a, b Row) bool {
	return a.Site != b.Site || a.Required != b.Required || a.RequiredVersion != b.RequiredVersion ||
		a.Published != b.Published || a.Draft != b.Draft || a.Gap != b.Gap || a.SiteMismatch != b.SiteMismatch
}

// CoverageGapDetected is raised when the gap of a (scheduled shift, path) is news (see ShouldRaise), and when it falls back
// to zero. It carries the version of the row it was raised at: a consumer keeps the highest per key.
type CoverageGapDetected struct {
	Site             shared.SiteCode
	ScheduledShiftId shared.ScheduledShiftId
	Path             shared.QualificationName
	Required         int
	Published        int
	Gap              int
	RequiredVersion  int64
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "CoverageGapDetected".
func (CoverageGapDetected) EventName() string { return "CoverageGapDetected" }

// Event is the event of a row that was just recomputed.
func (r Row) Event(at time.Time) CoverageGapDetected {
	return CoverageGapDetected{
		Site: r.Site, ScheduledShiftId: r.Key.Shift, Path: r.Key.Path, Required: r.Required, Published: r.Published,
		Gap: r.Gap, RequiredVersion: r.RequiredVersion, Version: shared.Version(r.Version), OccurredAt: at,
	}
}
