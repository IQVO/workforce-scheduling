package memory

import (
	"context"
	"sort"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// inWindow returns the shift when it is of the site and on a day of the window.
func (s *KPIStore) inWindow(id shared.ScheduledShiftId, f repository.KPIFilter) (kpi.ShiftFact, bool) {
	sh, ok := s.shifts[id]
	if !ok || sh.Site != f.Site || sh.Date.Before(f.Window.From) || sh.Date.After(f.Window.To) {
		return kpi.ShiftFact{}, false
	}
	return sh, true
}

// after reports whether a row at (date, key) lies strictly after the cursor in byte order.
func after(c repository.KPICursor, date shared.LocalDate, key string) bool {
	if c == (repository.KPICursor{}) {
		return true
	}
	if !date.Equal(c.Date) {
		return date.After(c.Date)
	}
	return key > c.Key
}

type dayKey struct {
	date shared.LocalDate
	key  string
}

func sortedKeys[V any](m map[dayKey]V) []dayKey {
	keys := make([]dayKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if !keys[i].date.Equal(keys[j].date) {
			return keys[i].date.Before(keys[j].date)
		}
		return keys[i].key < keys[j].key
	})
	return keys
}

// page cuts the ordered keys at the cursor and the limit.
func page(keys []dayKey, f repository.KPIFilter) []dayKey {
	out := make([]dayKey, 0, len(keys))
	for _, k := range keys {
		if after(f.After, k.date, k.key) {
			out = append(out, k)
		}
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out
}

// Coverage implements ports.KPIReader.
func (s *KPIStore) Coverage(_ context.Context, f repository.KPIFilter) ([]kpi.CoverageRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.coverageRows(f), nil
}

func (s *KPIStore) coverageRows(f repository.KPIFilter) []kpi.CoverageRow {
	groups := map[dayKey]*kpi.CoverageRow{}
	for k, c := range s.coverage {
		sh, ok := s.inWindow(k.shift, f)
		if !ok || sh.Cancelled || c.Site != sh.Site {
			continue
		}
		g := dayKey{sh.Date, c.Path.String()}
		if groups[g] == nil {
			groups[g] = &kpi.CoverageRow{Date: sh.Date, Path: c.Path}
		}
		groups[g].Required += c.Required
		groups[g].Published += c.Published
		groups[g].Counted += kpi.Counted(c.Required, c.Published)
		if gap, ok := s.gaps[k]; ok && gap.Gap > 0 {
			groups[g].GapAlerts++
		}
	}
	var rows []kpi.CoverageRow
	for _, k := range page(sortedKeys(groups), f) {
		rows = append(rows, *groups[k])
	}
	return rows
}

// Stability implements ports.KPIReader.
func (s *KPIStore) Stability(_ context.Context, f repository.KPIFilter) ([]kpi.StabilityRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.stabilityRows(f), nil
}

func (s *KPIStore) stabilityRows(f repository.KPIFilter) []kpi.StabilityRow {
	groups := map[dayKey]*kpi.StabilityRow{}
	for _, l := range s.lateChanges {
		sh, ok := s.inWindow(l.shift, f)
		if !ok {
			continue
		}
		week := kpi.WeekStart(sh.Date)
		g := dayKey{date: week}
		if groups[g] == nil {
			groups[g] = &kpi.StabilityRow{Week: week}
		}
		if l.kind == kpi.LateAdded {
			groups[g].Added++
		} else {
			groups[g].Removed++
		}
	}
	var rows []kpi.StabilityRow
	for _, k := range page(sortedKeys(groups), f) {
		rows = append(rows, *groups[k])
	}
	return rows
}

// Adherence implements ports.KPIReader.
func (s *KPIStore) Adherence(_ context.Context, f repository.KPIFilter) ([]kpi.AdherenceRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.adherenceRows(f), nil
}

func (s *KPIStore) adherenceRows(f repository.KPIFilter) []kpi.AdherenceRow {
	groups := map[dayKey]*kpi.AdherenceRow{}
	for k, a := range s.assignments {
		sh, ok := s.inWindow(k.shift, f)
		if !ok || sh.Cancelled || !a.present || a.start.After(f.AsOf) {
			continue
		}
		g := dayKey{sh.Date, sh.Code.String()}
		if groups[g] == nil {
			groups[g] = &kpi.AdherenceRow{Date: sh.Date, Shift: sh.Code}
		}
		groups[g].Heads++
		switch a.outcome {
		case kpi.OutcomeNoShow:
			groups[g].NoShows++
		case kpi.OutcomeLate:
			groups[g].Late++
		}
	}
	var rows []kpi.AdherenceRow
	for _, k := range page(sortedKeys(groups), f) {
		rows = append(rows, *groups[k])
	}
	return rows
}

// Flex implements ports.KPIReader.
func (s *KPIStore) Flex(_ context.Context, f repository.KPIFilter) ([]kpi.FlexRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.flexRows(f), nil
}

func (s *KPIStore) flexRows(f repository.KPIFilter) []kpi.FlexRow {
	groups := map[dayKey]*kpi.FlexRow{}
	for _, o := range s.offers {
		sh, ok := s.inWindow(o.Shift, f)
		if !ok || o.Site != sh.Site {
			continue
		}
		g := dayKey{date: sh.Date}
		if groups[g] == nil {
			groups[g] = &kpi.FlexRow{Date: sh.Date}
		}
		r := groups[g]
		if o.Kind == kpi.KindVET {
			r.VetOpened++
			if o.Filled() {
				r.VetFilled++
			}
			if o.Closed {
				r.VetEndedHeadsOffered += o.Offered
				r.VetEndedHeadsAccepted += o.Accepted
			}
			continue
		}
		r.VtoOpened++
		r.VtoHeadsOffered += o.Offered
		r.VtoHeadsAccepted += o.Accepted
	}
	var rows []kpi.FlexRow
	for _, k := range page(sortedKeys(groups), f) {
		rows = append(rows, *groups[k])
	}
	return rows
}

// Summary implements ports.KPIReader.
func (s *KPIStore) Summary(_ context.Context, f repository.KPIFilter) (kpi.Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	f.After, f.Limit = repository.KPICursor{}, 0
	sum := kpi.Summary{Site: f.Site, Window: f.Window}
	for _, r := range s.coverageRows(f) {
		sum.Coverage.Add(r)
	}
	for _, r := range s.stabilityRows(f) {
		sum.Stability.Add(r)
	}
	for _, r := range s.adherenceRows(f) {
		sum.Adherence.Add(r)
	}
	for _, r := range s.flexRows(f) {
		sum.Flex.Add(r)
	}
	for _, r := range s.overtimeRows(f, false) {
		sum.Overtime.Add(r)
	}
	sum.RegularDefined = s.rules[f.Site].Regular > 0
	return sum, nil
}

// LastEvent implements ports.KPIReader.
func (s *KPIStore) LastEvent(context.Context) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	var last time.Time
	for _, at := range s.claims {
		if at.After(last) {
			last = at
		}
	}
	return last, !last.IsZero(), nil
}
