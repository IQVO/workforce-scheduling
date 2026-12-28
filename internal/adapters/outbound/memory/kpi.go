package memory

import (
	"context"
	"sync"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// KPIStore is the in-memory twin of the KPI projection and of its reader. It folds the same facts with the same version
// guards as the Postgres adapter and answers the same reports, and it is held to the same contract suite. It holds no
// associate id: an assignment is a row of an AssociateRef, as in the database.
type KPIStore struct {
	mu          sync.Mutex
	claims      map[string]time.Time
	shifts      map[shared.ScheduledShiftId]kpi.ShiftFact
	coverage    map[coverageKey]kpi.CoverageFact
	gaps        map[coverageKey]kpi.GapFact
	rules       map[shared.SiteCode]kpi.WorkRuleFact
	assignments map[assignmentKey]*assignmentRow
	lateChanges map[string]lateRow
	offers      map[string]kpi.OfferFact
	// Statements counts the units of work and reads the store ran, so a test can assert that a report costs a constant number.
	Statements int
}

type coverageKey struct {
	shift shared.ScheduledShiftId
	path  shared.QualificationName
}

type assignmentKey struct {
	shift shared.ScheduledShiftId
	ref   string
}

type assignmentRow struct {
	present       bool
	start         time.Time
	minutes       int // the length of the shift of the assignment
	regular       int // the regular shift in effect when the assignment was projected; 0 when there was none
	assignVersion int64
	outcome       kpi.Outcome
	missVersion   int64
}

type lateRow struct {
	shift shared.ScheduledShiftId
	kind  kpi.LateKind
}

var (
	_ ports.KPIProjection = (*KPIStore)(nil)
	_ ports.KPIReader     = (*KPIStore)(nil)
)

// NewKPIStore returns an empty store.
func NewKPIStore() *KPIStore {
	return &KPIStore{
		claims: map[string]time.Time{}, shifts: map[shared.ScheduledShiftId]kpi.ShiftFact{}, coverage: map[coverageKey]kpi.CoverageFact{}, gaps: map[coverageKey]kpi.GapFact{}, rules: map[shared.SiteCode]kpi.WorkRuleFact{},
		assignments: map[assignmentKey]*assignmentRow{}, lateChanges: map[string]lateRow{}, offers: map[string]kpi.OfferFact{},
	}
}

// Apply implements ports.KPIProjection.
func (s *KPIStore) Apply(_ context.Context, ev repository.KPIEvent, fact kpi.Fact) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	if _, ok := s.claims[ev.ID]; ok {
		return false, nil
	}
	s.claims[ev.ID] = ev.Time
	s.keep(ev, fact)
	return true, nil
}

// keep folds one fact into the table of its kind: for every kind but the assignment the highest version wins.
func (s *KPIStore) keep(ev repository.KPIEvent, fact kpi.Fact) {
	switch f := fact.(type) {
	case kpi.ShiftFact:
		if held, ok := s.shifts[f.Shift]; !ok || kpi.Newer(held.Version, f.Version) {
			s.shifts[f.Shift] = f
		}
	case kpi.CoverageFact:
		s.keepCoverage(f)
	case kpi.GapFact:
		s.keepGap(f)
	case kpi.WorkRuleFact:
		if held, ok := s.rules[f.Site]; !ok || kpi.Newer(held.Version, f.Version) {
			s.rules[f.Site] = f
		}
	case kpi.AssignmentFact:
		s.applyAssignment(ev, f)
	case kpi.MissFact:
		row := s.row(f.Shift, f.Associate)
		if kpi.Newer(row.missVersion, f.Version) {
			row.outcome, row.missVersion = f.Outcome, f.Version
		}
	case kpi.OfferFact:
		if held, ok := s.offers[f.Offer]; !ok || kpi.Newer(held.Version, f.Version) {
			s.offers[f.Offer] = f
		}
	}
}

func (s *KPIStore) keepCoverage(f kpi.CoverageFact) {
	k := coverageKey{f.Shift, f.Path}
	if held, ok := s.coverage[k]; !ok || kpi.Newer(held.Version, f.Version) {
		s.coverage[k] = f
	}
}

func (s *KPIStore) keepGap(f kpi.GapFact) {
	k := coverageKey{f.Shift, f.Path}
	if held, ok := s.gaps[k]; !ok || kpi.Newer(held.Version, f.Version) {
		s.gaps[k] = f
	}
}

func (s *KPIStore) row(shift shared.ScheduledShiftId, a shared.AssociateId) *assignmentRow {
	k := assignmentKey{shift, kpi.AssociateRef(a)}
	if s.assignments[k] == nil {
		s.assignments[k] = &assignmentRow{}
	}
	return s.assignments[k]
}

func (s *KPIStore) applyAssignment(ev repository.KPIEvent, f kpi.AssignmentFact) {
	row := s.row(f.Shift, f.Associate)
	if kpi.Newer(row.assignVersion, f.Version) {
		row.present, row.start, row.assignVersion = f.Present, f.Start, f.Version
		// the length and the regular shift are read when the fact is projected, so a later policy never rewrites it
		row.minutes, row.regular = f.Minutes(), s.rules[f.Site].Regular
	}
	if kind, late := f.LateChange(); late {
		s.lateChanges[ev.ID] = lateRow{shift: f.Shift, kind: kind}
	}
}
