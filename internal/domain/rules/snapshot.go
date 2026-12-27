package rules

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Snapshot is the persisted form of a WorkRulePolicy.
type Snapshot struct {
	Site               string
	MaxShiftMinutes    int
	MinRestMinutes     int
	MaxWeeklyMinutes   int
	MaxConsecutiveDays int
	PublishNoticeDays  int
	// RegularShiftMinutes is zero when the policy defines none.
	RegularShiftMinutes int
	Version             int64
	DefinedAt           time.Time
	UpdatedAt           time.Time
}

// Snapshot returns the persisted form of the policy. Pending events are not part of it.
func (p WorkRulePolicy) Snapshot() Snapshot {
	return Snapshot{
		Site: p.site.String(), MaxShiftMinutes: p.rules.MaxShiftMinutes, MinRestMinutes: p.rules.MinRestMinutes,
		MaxWeeklyMinutes: p.rules.MaxWeeklyMinutes, MaxConsecutiveDays: p.rules.MaxConsecutiveDays,
		PublishNoticeDays: p.rules.PublishNoticeDays, RegularShiftMinutes: p.rules.RegularShiftMinutes, Version: int64(p.version), DefinedAt: p.definedAt, UpdatedAt: p.updatedAt,
	}
}

// Restore rebuilds a policy from its snapshot and re-checks every invariant; any broken invariant
// is ErrInvalidSnapshot (wrapping the cause when there is one). The restored policy has no pending
// events.
func Restore(snap Snapshot) (*WorkRulePolicy, error) {
	site := shared.SiteCode(snap.Site)
	if !site.Valid() {
		return nil, snapshotError(shared.ErrInvalidSiteCode)
	}
	r := Rules{
		MaxShiftMinutes: snap.MaxShiftMinutes, MinRestMinutes: snap.MinRestMinutes, MaxWeeklyMinutes: snap.MaxWeeklyMinutes,
		MaxConsecutiveDays: snap.MaxConsecutiveDays, PublishNoticeDays: snap.PublishNoticeDays, RegularShiftMinutes: snap.RegularShiftMinutes,
	}
	if err := r.Validate(); err != nil {
		return nil, snapshotError(err)
	}
	if snap.Version < 1 || snap.DefinedAt.IsZero() || snap.UpdatedAt.Before(snap.DefinedAt) {
		return nil, ErrInvalidSnapshot
	}
	return &WorkRulePolicy{
		site: site, rules: r, version: shared.Version(snap.Version), definedAt: snap.DefinedAt, updatedAt: snap.UpdatedAt,
	}, nil
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }
