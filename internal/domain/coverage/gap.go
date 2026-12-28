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
	// EvaluatedRequired and EvaluatedPublished are the heads of the last CoverageEvaluated raised for the row (the required
	// heads and the heads scheduled on the path); both are 0 until one was: a key that requires nothing and has nothing
	// scheduled says nothing a consumer lacks.
	EvaluatedRequired  int
	EvaluatedPublished int
	// Version grows by one with every change of what the row says, so a consumer keeps the highest.
	Version   int64
	UpdatedAt time.Time
}

// Event is a domain event of the coverage: CoverageGapDetected or CoverageEvaluated.
type Event interface{ EventName() string }

// Raised is the events of a recomputed row, in the order they are put on the outbox: its evaluation, when that is news, then
// its gap, when that is.
func Raised(r Row, evaluate, raise bool, at time.Time) []Event {
	var out []Event
	if evaluate {
		out = append(out, r.Evaluation(at))
	}
	if raise {
		out = append(out, r.Event(at))
	}
	return out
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

// ShouldEvaluate decides whether the row says something a consumer has not been told: the heads it requires or the heads
// scheduled on its path differ from the last evaluation (the first computation of a key included, a fully covered key
// included; a key of 0 and 0 is the nothing a consumer holds already). A row whose plan is of another site than its
// shift is never evaluated. What a draft roster holds, the version of the plan and the gap (a function of those two heads) are
// not news to an evaluation.
func (r Row) ShouldEvaluate() bool {
	if r.SiteMismatch {
		return false
	}
	return r.EvaluatedRequired != r.Required || r.EvaluatedPublished != r.Published
}

// Recompute returns the row after a recompute. prev is the stored row, nil when none is; site names the new row
// when there is none (the site of the roster or of the plan that caused the recompute). at stamps a changed row.
// changed is whether anything the row says moved, in which case the version is one higher (a new row starts at 1);
// raise is whether the gap is news, in which case the row already records it as announced at its new version; evaluate is
// whether the evaluation is news (ShouldEvaluate), in which case the row already records it. A row that was never evaluated
// and did not change is evaluated at the version it holds: the evaluation is not a change of the row.
func Recompute(prev *Row, key Key, site shared.SiteCode, m Measure, at time.Time) (next Row, changed, raise, evaluate bool) {
	next = Row{Key: key, Site: site, Published: m.Published, Draft: m.Draft}
	if prev != nil {
		next.Site, next.Announced, next.LastGap, next.Version, next.UpdatedAt = prev.Site, prev.Announced, prev.LastGap, prev.Version, prev.UpdatedAt
		next.EvaluatedRequired, next.EvaluatedPublished = prev.EvaluatedRequired, prev.EvaluatedPublished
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
	if evaluate = next.ShouldEvaluate(); evaluate {
		next.EvaluatedRequired, next.EvaluatedPublished = next.Required, next.Published
	}
	return next, changed, raise, evaluate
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

// CoverageEvaluated is raised whenever the required heads or the heads scheduled on a (scheduled shift, path) change, the
// first computation of the key and a fully covered key included: it says how covered a key is, where CoverageGapDetected only
// says that a gap opened or closed. Counted is the scheduled heads that count towards the requirement, never above it. It carries
// the version of the row it was raised at: a consumer keeps the highest per key.
type CoverageEvaluated struct {
	Site             shared.SiteCode
	ScheduledShiftId shared.ScheduledShiftId
	Path             shared.QualificationName
	Required         int
	Scheduled        int
	Counted          int
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "CoverageEvaluated".
func (CoverageEvaluated) EventName() string { return "CoverageEvaluated" }

// Evaluation is the evaluation of a row that was just recomputed.
func (r Row) Evaluation(at time.Time) CoverageEvaluated {
	return CoverageEvaluated{
		Site: r.Site, ScheduledShiftId: r.Key.Shift, Path: r.Key.Path, Required: r.Required, Scheduled: r.Published,
		Counted: min(r.Published, r.Required), Version: shared.Version(r.Version), OccurredAt: at,
	}
}
