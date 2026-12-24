package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// requirementRow is a stored plan with the instant it was received.
type requirementRow struct {
	req        coverage.Requirement
	receivedAt time.Time
}

// Coverage returns the ports.CoverageProjector view of the store: it recomputes a row from the schedules, the plans
// and the shifts the store holds, in the same unit of work as the change that made it stale.
func (s *Store) Coverage() ports.CoverageProjector { return projector{s} }

type projector struct{ s *Store }

// Refresh implements ports.CoverageProjector. The twin holds the whole store for the length of a unit of work, so
// it takes no row locks; it walks the targets in the byte order of their keys all the same.
func (p projector) Refresh(ctx context.Context, targets []coverage.Target, at time.Time) (evs []coverage.CoverageGapDetected, err error) {
	p.s.locked(ctx, func() {
		for _, t := range coverage.Normalise(targets) {
			if ev, raised := p.refresh(t, at); raised {
				evs = append(evs, ev)
			}
		}
	})
	return evs, nil
}

func (p projector) refresh(t coverage.Target, at time.Time) (coverage.CoverageGapDetected, bool) {
	var prev *coverage.Row
	if row, ok := p.s.st.coverage[t.Key]; ok {
		prev = &row
	}
	next, _, raise := coverage.Recompute(prev, t.Key, t.Site, p.measure(t.Key), at)
	p.s.st.coverage[t.Key] = next
	return next.Event(at), raise
}

// measure reads, from the state, what a recompute of the key needs: the plan with the smallest key that names it, the
// heads of the published and of the draft schedules whose assignments name the path, and the site of the shift.
func (p projector) measure(k coverage.Key) coverage.Measure {
	m := coverage.Measure{}
	var best *coverage.Requirement
	for _, row := range p.s.st.requirements {
		r := row.req
		if key, ok := r.CoverageKey(); ok && key == k && (best == nil || planBefore(r.Key, best.Key)) {
			best = &r
		}
	}
	if best != nil {
		m.Need = &coverage.Need{Site: best.Key.Site, Heads: best.PlannedHeads, Version: best.Version}
	}
	for _, sch := range p.s.st.schedules {
		n := countAssignments(sch.snap, k)
		if sch.snap.Status == string(schedule.StatusPublished) {
			m.Published += n
		} else {
			m.Draft += n
		}
	}
	if sh, ok := p.s.st.shifts[k.Shift.String()]; ok {
		m.ShiftSite = shared.SiteCode(sh.snap.Site)
	}
	return m
}

func planBefore(a, b coverage.PlanKey) bool {
	return cmp.Or(cmp.Compare(a.Site.String(), b.Site.String()), cmp.Compare(a.ShiftId, b.ShiftId), cmp.Compare(a.Path.String(), b.Path.String())) < 0
}

func countAssignments(snap schedule.Snapshot, k coverage.Key) int {
	n := 0
	for _, a := range snap.Assignments {
		if a.ScheduledShiftId == k.Shift.String() && a.IntendedPath == k.Path.String() {
			n++
		}
	}
	return n
}

// Requirements returns the ports.RequirementCopy view of the store.
func (s *Store) Requirements() ports.RequirementCopy { return requirements{s} }

type requirements struct{ s *Store }

// GetForUpdate implements ports.RequirementCopy; a unit of work holds the whole store, so the key is held already.
func (r requirements) GetForUpdate(ctx context.Context, key coverage.PlanKey) (out coverage.Requirement, found bool, err error) {
	r.s.locked(ctx, func() {
		var row requirementRow
		if row, found = r.s.st.requirements[key]; found {
			out = row.req
		}
	})
	return out, found, nil
}

// Save implements ports.RequirementCopy: a stored plan is replaced only by a higher version.
func (r requirements) Save(ctx context.Context, req coverage.Requirement, receivedAt time.Time) (changed bool, err error) {
	r.s.locked(ctx, func() {
		cur, found := r.s.st.requirements[req.Key]
		if found && cur.req.Version >= req.Version {
			return
		}
		r.s.st.requirements[req.Key] = requirementRow{req: req.Normalised(), receivedAt: receivedAt.UTC()}
		changed = true
	})
	return changed, nil
}

// ConsumedEvents returns the ports.ConsumedEvents view of the store.
func (s *Store) ConsumedEvents() ports.ConsumedEvents { return claims{s} }

type claims struct{ s *Store }

// Claim implements ports.ConsumedEvents. The claim lives in the state, so a unit of work that fails releases it.
func (c claims) Claim(ctx context.Context, consumer, eventId string) (isNew bool, err error) {
	c.s.locked(ctx, func() {
		k := consumer + "\x00" + eventId
		if isNew = !c.s.st.claims[k]; isNew {
			c.s.st.claims[k] = true
		}
	})
	return isNew, nil
}

// CoverageReader returns the ports.CoverageReader view of the store.
func (s *Store) CoverageReader() ports.CoverageReader { return coverageReader{s} }

type coverageReader struct{ s *Store }

func (c coverageReader) Get(ctx context.Context, key coverage.Key) (row coverage.Row, err error) {
	c.s.locked(ctx, func() {
		var ok bool
		if row, ok = c.s.st.coverage[key]; !ok {
			err = fmt.Errorf("%w: coverage of %s", ports.ErrNotFound, key.Shift)
		}
	})
	return row, err
}

func (c coverageReader) List(ctx context.Context, f repository.CoverageFilter) ([]coverage.Row, error) {
	if f.Limit < 1 || (f.Gap != "" && f.Gap != repository.GapOpen && f.Gap != repository.GapClosed) {
		return nil, repository.ErrInvalidCoverageFilter
	}
	var rows []coverage.Row
	c.s.locked(ctx, func() {
		for _, row := range c.s.st.coverage {
			if matchesCoverage(row, f) {
				rows = append(rows, row)
			}
		}
	})
	slices.SortFunc(rows, cmpRows)
	return rows[:min(f.Limit, len(rows))], nil
}

func cmpRows(a, b coverage.Row) int {
	return cmp.Or(cmp.Compare(a.Site.String(), b.Site.String()), a.Key.Compare(b.Key))
}

func matchesCoverage(r coverage.Row, f repository.CoverageFilter) bool {
	if (f.Site != "" && r.Site != f.Site) || (f.Shift != "" && r.Key.Shift != f.Shift) || (f.Path != "" && r.Key.Path != f.Path) {
		return false
	}
	if (f.Gap == repository.GapOpen && r.Gap == 0) || (f.Gap == repository.GapClosed && r.Gap != 0) {
		return false
	}
	if f.After == nil {
		return true
	}
	return cmpRows(r, coverage.Row{Site: f.After.Site, Key: f.After.Key}) > 0
}

func (c coverageReader) Unmatched(ctx context.Context, f repository.UnmatchedFilter) ([]coverage.Requirement, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidCoverageFilter
	}
	var out []coverage.Requirement
	c.s.locked(ctx, func() {
		for _, row := range c.s.st.requirements {
			if !row.req.Matched() && (f.After == nil || planBefore(*f.After, row.req.Key)) {
				out = append(out, row.req)
			}
		}
	})
	slices.SortFunc(out, func(a, b coverage.Requirement) int {
		if planBefore(a.Key, b.Key) {
			return -1
		}
		return 1
	})
	return out[:min(f.Limit, len(out))], nil
}

func (c coverageReader) CountUnmatched(ctx context.Context) (n int, err error) {
	c.s.locked(ctx, func() {
		for _, row := range c.s.st.requirements {
			if !row.req.Matched() {
				n++
			}
		}
	})
	return n, nil
}
