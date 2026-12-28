package analyticsstore

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// The overtime reports: the standing assignments of the shifts that stand, one row per day or per ISO week. A head projected
// while its site had no regular shift (regular_minutes NULL) is counted apart and adds no minutes. The statements read the
// columns of the assignment and of its shift and nothing else: there is no associate in either.
const (
	overtimeColumns = `count(*) FILTER (WHERE a.regular_minutes IS NOT NULL)::int,
			coalesce(sum(a.shift_minutes) FILTER (WHERE a.regular_minutes IS NOT NULL), 0)::int,
			coalesce(sum(greatest(0, a.shift_minutes - a.regular_minutes)) FILTER (WHERE a.regular_minutes IS NOT NULL), 0)::int,
			count(*) FILTER (WHERE a.regular_minutes IS NULL)::int`
	overtimeDaysSQL = `SELECT s.shift_date, ` + overtimeColumns + `
		FROM kpi_shifts s JOIN kpi_assignments a ON a.scheduled_shift_id = s.scheduled_shift_id
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date > $4::date AND NOT s.cancelled AND a.present
		GROUP BY s.shift_date ORDER BY s.shift_date LIMIT $5`
	overtimeWeeksSQL = `SELECT s.shift_date - (extract(isodow FROM s.shift_date)::int - 1) AS week_start, ` + overtimeColumns + `
		FROM kpi_shifts s JOIN kpi_assignments a ON a.scheduled_shift_id = s.scheduled_shift_id
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date - (extract(isodow FROM s.shift_date)::int - 1) > $4::date
			AND NOT s.cancelled AND a.present
		GROUP BY week_start ORDER BY week_start LIMIT $5`
)

// OvertimeDays implements ports.KPIReader.
func (r *Reader) OvertimeDays(ctx context.Context, f repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	return r.overtime(ctx, overtimeDaysSQL, f, dayBound(f).String())
}

// OvertimeWeeks implements ports.KPIReader.
func (r *Reader) OvertimeWeeks(ctx context.Context, f repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	return r.overtime(ctx, overtimeWeeksSQL, f, weekBound(f).String())
}

func (r *Reader) overtime(ctx context.Context, sql string, f repository.KPIFilter, bound string) ([]kpi.OvertimeRow, error) {
	rows, err := r.pool.Query(ctx, sql, f.Site.String(), f.Window.From.String(), f.Window.To.String(), bound, f.Limit)
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(rs pgx.Rows) (kpi.OvertimeRow, error) {
		var date time.Time
		var row kpi.OvertimeRow
		err := rs.Scan(&date, &row.Heads, &row.ScheduledMinutes, &row.OvertimeMinutes, &row.UncountedHeads)
		row.Date = localDay(date)
		return row, err
	})
}
