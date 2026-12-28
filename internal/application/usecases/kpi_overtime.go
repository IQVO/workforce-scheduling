package usecases

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// OvertimeDays serves the overtime of the site per shift date: the scheduled heads, their minutes and the minutes beyond the
// regular shift of the site (ADR 0023). A daily figure of a shift, never of a person.
func (s *KPIReports) OvertimeDays(ctx context.Context, q KPIQuery) (KPIPage[kpi.OvertimeRow], error) {
	return listKPI(ctx, s, q, kpiNoKey, false, s.Reader.OvertimeDays, overtimePosition)
}

// OvertimeWeeks serves the same figures per ISO week, named by the Monday.
func (s *KPIReports) OvertimeWeeks(ctx context.Context, q KPIQuery) (KPIPage[kpi.OvertimeRow], error) {
	return listKPI(ctx, s, q, kpiNoKey, true, s.Reader.OvertimeWeeks, overtimePosition)
}

func overtimePosition(r kpi.OvertimeRow) repository.KPICursor {
	return repository.KPICursor{Date: r.Date}
}
