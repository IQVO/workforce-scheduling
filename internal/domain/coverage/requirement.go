package coverage

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MaxTokenLength is the longest site, shift or path id, in bytes: they are btree keys in Postgres.
	MaxTokenLength = 64
	// MaxHeads is the most heads a plan may require: the largest value a 32-bit column holds.
	MaxHeads = math.MaxInt32
)

// HeadsSource says where the planned heads came from, as warehouse-planning publishes it.
type HeadsSource string

const (
	// SourceRequest means the caller of the plan sent the heads.
	SourceRequest HeadsSource = "request"
	// SourceForecast means the heads were derived from the stored workload forecast.
	SourceForecast HeadsSource = "forecast"
)

// PlanKey is the key of a labour plan in warehouse-planning: the site, the legacy shift id and the process path.
// Its text, site/shift/path, is the subject and the Kafka key of the event that carries it.
type PlanKey struct {
	Site    shared.SiteCode
	ShiftId string
	Path    shared.QualificationName
}

// String returns site/shift/path.
func (k PlanKey) String() string { return string(k.Site) + "/" + k.ShiftId + "/" + string(k.Path) }

// Requirement is the local copy of one LabourPlanCommitted: the heads a process path needs for one shift, at the
// version of the plan it was published at. ScheduledShift is empty for a legacy plan that names only a shift id.
type Requirement struct {
	Key            PlanKey
	PlannedHeads   int
	Hours          float64
	ShiftStart     time.Time // the zero time when the plan has none; otherwise UTC at microsecond precision
	HeadsSource    HeadsSource
	ScheduledShift shared.ScheduledShiftId
	Version        int64
}

// Matched reports whether the plan names a scheduled shift, and so takes part in the coverage.
func (r Requirement) Matched() bool { return r.ScheduledShift != "" }

// CoverageKey returns the coverage row the plan feeds; false for a legacy plan.
func (r Requirement) CoverageKey() (Key, bool) {
	return Key{Shift: r.ScheduledShift, Path: r.Key.Path}, r.Matched()
}

// Supersedes reports whether the requirement replaces the stored one: only a HIGHER version does, so a redelivered
// or reordered older message never rolls the copy back. found is false when nothing is stored.
func (r Requirement) Supersedes(stored int64, found bool) bool { return !found || r.Version > stored }

// Normalised returns the requirement with the shift start in UTC at the microsecond a database keeps.
func (r Requirement) Normalised() Requirement {
	if !r.ShiftStart.IsZero() {
		r.ShiftStart = r.ShiftStart.UTC().Truncate(time.Microsecond)
	}
	return r
}

// Validate checks the requirement against the published contract: the ids well formed, heads from 0 to MaxHeads,
// hours above zero, a known source and a version from 1.
func (r Requirement) Validate() error {
	if !r.Key.Site.Valid() || !validToken(r.Key.ShiftId) || !r.Key.Path.Valid() {
		return fmt.Errorf("%w: site, shift and path must each be 1..%d bytes of valid UTF-8, trimmed, without control characters", ErrInvalidRequirement, MaxTokenLength)
	}
	if r.PlannedHeads < 0 || r.PlannedHeads > MaxHeads {
		return fmt.Errorf("%w: planned_heads %d is outside 0..%d", ErrInvalidRequirement, r.PlannedHeads, MaxHeads)
	}
	if !(r.Hours > 0) || math.IsInf(r.Hours, 0) {
		return fmt.Errorf("%w: hours must be a number above zero", ErrInvalidRequirement)
	}
	if r.HeadsSource != SourceRequest && r.HeadsSource != SourceForecast {
		return fmt.Errorf("%w: heads_source %q is neither request nor forecast", ErrInvalidRequirement, r.HeadsSource)
	}
	if r.Version < 1 {
		return fmt.Errorf("%w: version %d is below 1", ErrInvalidRequirement, r.Version)
	}
	if r.ScheduledShift != "" && !r.ScheduledShift.Valid() {
		return fmt.Errorf("%w: scheduled_shift_id is not a canonical lower-case version 7 uuid", ErrInvalidRequirement)
	}
	return nil
}

// validToken is the rule of every opaque id of the fleet: 1..64 bytes of valid UTF-8, trimmed, no control character.
func validToken(v string) bool {
	return v != "" && len(v) <= MaxTokenLength && utf8.ValidString(v) && v == strings.TrimSpace(v) &&
		!strings.ContainsFunc(v, unicode.IsControl)
}
