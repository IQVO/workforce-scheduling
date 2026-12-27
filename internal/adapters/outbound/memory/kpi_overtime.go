package memory

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// OvertimeDays implements ports.KPIReader.
func (s *KPIStore) OvertimeDays(_ context.Context, f repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.overtimeRows(f, false), nil
}

// OvertimeWeeks implements ports.KPIReader.
func (s *KPIStore) OvertimeWeeks(_ context.Context, f repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Statements++
	return s.overtimeRows(f, true), nil
}

// overtimeRows folds the standing assignments of the shifts that stand in the window per day, or per ISO week. An assignment
// that was projected while the site had no regular shift is counted apart and adds no minutes.
func (s *KPIStore) overtimeRows(f repository.KPIFilter, byWeek bool) []kpi.OvertimeRow {
	groups := map[dayKey]*kpi.OvertimeRow{}
	for k, a := range s.assignments {
		sh, ok := s.inWindow(k.shift, f)
		if !ok || sh.Cancelled || !a.present {
			continue
		}
		date := sh.Date
		if byWeek {
			date = kpi.WeekStart(sh.Date)
		}
		g := dayKey{date: date}
		if groups[g] == nil {
			groups[g] = &kpi.OvertimeRow{Date: date}
		}
		if a.regular == 0 {
			groups[g].UncountedHeads++
			continue
		}
		groups[g].Heads++
		groups[g].ScheduledMinutes += a.minutes
		groups[g].OvertimeMinutes += kpi.OvertimeOf(a.minutes, a.regular)
	}
	var rows []kpi.OvertimeRow
	for _, k := range page(sortedKeys(groups), f) {
		rows = append(rows, *groups[k])
	}
	return rows
}
