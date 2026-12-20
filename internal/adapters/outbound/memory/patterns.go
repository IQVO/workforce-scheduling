package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Patterns returns the ports.PatternRepo view of the store.
func (s *Store) Patterns() ports.PatternRepo { return patterns{s} }

type patterns struct{ s *Store }

func keyOf(site shared.SiteCode, code shared.ShiftCode) patternKey {
	return patternKey{site: site.String(), code: code.String()}
}

// Save inserts when expected is 0 and updates when it is the stored version; anything else is
// calendar.ErrConcurrentUpdate.
func (p patterns) Save(ctx context.Context, pat *calendar.ShiftPattern, expected int64) (err error) {
	snap := pat.Snapshot()
	k := patternKey{site: snap.Site, code: snap.Code}
	p.s.locked(ctx, func() {
		cur, exists := p.s.st.patterns[k]
		if (expected == 0 && exists) || (expected != 0 && (!exists || cur.Version != expected)) {
			err = calendar.ErrConcurrentUpdate
			return
		}
		p.s.st.patterns[k] = snap
	})
	return err
}

func (p patterns) Get(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (pat *calendar.ShiftPattern, err error) {
	p.s.locked(ctx, func() {
		snap, ok := p.s.st.patterns[keyOf(site, code)]
		if !ok {
			err = fmt.Errorf("%w: pattern %s at %s", ports.ErrNotFound, code, site)
			return
		}
		pat, err = calendar.RestorePattern(snap)
	})
	return pat, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (p patterns) GetForUpdate(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error) {
	return p.Get(ctx, site, code)
}

func (p patterns) ListBySite(ctx context.Context, site shared.SiteCode, includeRetired bool) (out []*calendar.ShiftPattern, err error) {
	var snaps []calendar.PatternSnapshot
	p.s.locked(ctx, func() {
		for _, snap := range p.s.st.patterns {
			if snap.Site == site.String() && (includeRetired || snap.Status != string(calendar.PatternRetired)) {
				snaps = append(snaps, snap)
			}
		}
	})
	slices.SortFunc(snaps, func(a, b calendar.PatternSnapshot) int { return strings.Compare(a.Code, b.Code) })
	out = make([]*calendar.ShiftPattern, 0, len(snaps))
	for _, snap := range snaps {
		pat, rerr := calendar.RestorePattern(snap)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, pat)
	}
	return out, nil
}
