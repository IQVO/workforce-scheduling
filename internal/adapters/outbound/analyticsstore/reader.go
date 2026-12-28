package analyticsstore

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Reader is the reader of the KPI projection: the Postgres ports.KPIReader, over a pool opened with NewReadOnlyPool. Every
// method is ONE statement whatever the data holds (a list is a bounded keyset page, a summary is one statement of four
// aggregates), and no statement reads a column that names an associate: there is none.
type Reader struct{ pool *pgxpool.Pool }

var _ ports.KPIReader = (*Reader)(nil)

// NewReader returns the reader over the pool.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

// The statements of the reports. Each lists the shifts of ONE site on the days of the window through kpi_shifts_by_site_date
// and joins what the report counts through the key of that table's index; a cursor is a lower bound on the date and a row
// comparison on the key, so a page costs the page and not the window after it.
const (
	coverageSQL = `SELECT s.shift_date, c.path_id, sum(c.required_heads)::int, sum(c.published_heads)::int, sum(least(c.published_heads, c.required_heads))::int,
			count(*) FILTER (WHERE g.gap_heads > 0)::int
		FROM kpi_shifts s JOIN kpi_coverage c ON c.scheduled_shift_id = s.scheduled_shift_id AND c.site = s.site
			LEFT JOIN kpi_coverage_gaps g ON g.scheduled_shift_id = c.scheduled_shift_id AND g.path_id = c.path_id
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date >= $4::date AND NOT s.cancelled
			AND (s.shift_date, c.path_id) > ($4::date, $5::text)
		GROUP BY s.shift_date, c.path_id ORDER BY s.shift_date, c.path_id LIMIT $6`
	stabilitySQL = `SELECT s.shift_date - (extract(isodow FROM s.shift_date)::int - 1) AS week_start,
			count(*) FILTER (WHERE l.kind = 'added')::int, count(*) FILTER (WHERE l.kind = 'removed')::int
		FROM kpi_shifts s JOIN kpi_late_changes l ON l.scheduled_shift_id = s.scheduled_shift_id
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date - (extract(isodow FROM s.shift_date)::int - 1) > $4::date
		GROUP BY week_start ORDER BY week_start LIMIT $5`
	adherenceSQL = `SELECT s.shift_date, s.shift_code, count(*)::int, count(*) FILTER (WHERE a.miss_outcome = 'no_show')::int, count(*) FILTER (WHERE a.miss_outcome = 'late')::int
		FROM kpi_shifts s JOIN kpi_assignments a ON a.scheduled_shift_id = s.scheduled_shift_id
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date >= $4::date AND NOT s.cancelled
			AND (s.shift_date, s.shift_code) > ($4::date, $5::text) AND a.present AND a.shift_start <= $6::timestamptz
		GROUP BY s.shift_date, s.shift_code ORDER BY s.shift_date, s.shift_code LIMIT $7`
	flexSQL = `SELECT s.shift_date,
			count(*) FILTER (WHERE o.kind = 'VET')::int, count(*) FILTER (WHERE o.kind = 'VET' AND o.close_reason = 'FILLED')::int,
			coalesce(sum(o.heads_offered) FILTER (WHERE o.kind = 'VET' AND o.close_reason IS NOT NULL), 0)::int,
			coalesce(sum(o.heads_accepted) FILTER (WHERE o.kind = 'VET' AND o.close_reason IS NOT NULL), 0)::int,
			count(*) FILTER (WHERE o.kind = 'VTO')::int,
			coalesce(sum(o.heads_offered) FILTER (WHERE o.kind = 'VTO'), 0)::int, coalesce(sum(o.heads_accepted) FILTER (WHERE o.kind = 'VTO'), 0)::int
		FROM kpi_shifts s JOIN kpi_flex_offers o ON o.scheduled_shift_id = s.scheduled_shift_id AND o.site = s.site
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.shift_date > $4::date
		GROUP BY s.shift_date ORDER BY s.shift_date LIMIT $5`
	// summarySQL is the four reports without the grouping, in one statement and so one snapshot.
	summarySQL = `WITH shifts AS (SELECT scheduled_shift_id, site, shift_date, shift_code, cancelled FROM kpi_shifts
			WHERE site = $1 AND shift_date BETWEEN $2::date AND $3::date),
		cov AS (SELECT coalesce(sum(c.required_heads), 0)::int AS required, coalesce(sum(c.published_heads), 0)::int AS published,
				coalesce(sum(least(c.published_heads, c.required_heads)), 0)::int AS counted, count(*) FILTER (WHERE g.gap_heads > 0)::int AS gap_alerts
			FROM shifts s JOIN kpi_coverage c ON c.scheduled_shift_id = s.scheduled_shift_id AND c.site = s.site
				LEFT JOIN kpi_coverage_gaps g ON g.scheduled_shift_id = c.scheduled_shift_id AND g.path_id = c.path_id WHERE NOT s.cancelled),
		stab AS (SELECT count(*) FILTER (WHERE l.kind = 'added')::int AS added, count(*) FILTER (WHERE l.kind = 'removed')::int AS removed
			FROM shifts s JOIN kpi_late_changes l ON l.scheduled_shift_id = s.scheduled_shift_id),
		adh AS (SELECT count(*)::int AS heads, count(*) FILTER (WHERE a.miss_outcome = 'no_show')::int AS no_shows, count(*) FILTER (WHERE a.miss_outcome = 'late')::int AS late
			FROM shifts s JOIN kpi_assignments a ON a.scheduled_shift_id = s.scheduled_shift_id WHERE NOT s.cancelled AND a.present AND a.shift_start <= $4::timestamptz),
		flx AS (SELECT count(*) FILTER (WHERE o.kind = 'VET')::int AS vet_opened, count(*) FILTER (WHERE o.kind = 'VET' AND o.close_reason = 'FILLED')::int AS vet_filled,
				coalesce(sum(o.heads_offered) FILTER (WHERE o.kind = 'VET' AND o.close_reason IS NOT NULL), 0)::int AS vet_offered,
				coalesce(sum(o.heads_accepted) FILTER (WHERE o.kind = 'VET' AND o.close_reason IS NOT NULL), 0)::int AS vet_accepted,
				count(*) FILTER (WHERE o.kind = 'VTO')::int AS vto_opened,
				coalesce(sum(o.heads_offered) FILTER (WHERE o.kind = 'VTO'), 0)::int AS vto_offered, coalesce(sum(o.heads_accepted) FILTER (WHERE o.kind = 'VTO'), 0)::int AS vto_accepted
			FROM shifts s JOIN kpi_flex_offers o ON o.scheduled_shift_id = s.scheduled_shift_id AND o.site = s.site),
		ot AS (SELECT count(*) FILTER (WHERE a.regular_minutes IS NOT NULL)::int AS heads,
				coalesce(sum(a.shift_minutes) FILTER (WHERE a.regular_minutes IS NOT NULL), 0)::int AS scheduled,
				coalesce(sum(greatest(0, a.shift_minutes - a.regular_minutes)) FILTER (WHERE a.regular_minutes IS NOT NULL), 0)::int AS overtime,
				count(*) FILTER (WHERE a.regular_minutes IS NULL)::int AS uncounted
			FROM shifts s JOIN kpi_assignments a ON a.scheduled_shift_id = s.scheduled_shift_id WHERE NOT s.cancelled AND a.present),
		rule AS (SELECT EXISTS (SELECT 1 FROM kpi_work_rules WHERE site = $1 AND regular_shift_minutes IS NOT NULL) AS defined)
		SELECT cov.required, cov.published, cov.counted, cov.gap_alerts, stab.added, stab.removed, adh.heads, adh.no_shows, adh.late,
			flx.vet_opened, flx.vet_filled, flx.vet_offered, flx.vet_accepted, flx.vto_opened, flx.vto_offered, flx.vto_accepted,
			ot.heads, ot.scheduled, ot.overtime, ot.uncounted, rule.defined
		FROM cov, stab, adh, flx, ot, rule`
	lastEventSQL = `SELECT event_time FROM kpi_consumed_events ORDER BY event_time DESC LIMIT 1`
)

// lowerBound is the first day a page can hold: the day of its cursor, or the first day of the window. (A page of weeks
// starts after the week of the cursor, and a week that begins before the window ends inside it, so for those the bound is
// the cursor itself, or the day before any week of the window.)
func lowerBound(f repository.KPIFilter) shared.LocalDate {
	if f.After.Date.IsZero() {
		return f.Window.From
	}
	return f.After.Date
}

// weekBound is the week a stability page starts strictly after: the cursor, or a week before any week of the window.
func weekBound(f repository.KPIFilter) shared.LocalDate {
	if f.After.Date.IsZero() {
		return f.Window.From.AddDays(-8)
	}
	return f.After.Date
}

// dayBound is the day a flex page starts strictly after: the cursor, or the day before the window.
func dayBound(f repository.KPIFilter) shared.LocalDate {
	if f.After.Date.IsZero() {
		return f.Window.From.AddDays(-1)
	}
	return f.After.Date
}

// afterKey is the key of a page that starts after a day: for a cursor-less page, below any key; the row comparison
// (date, key) > (bound, "") is then true of every key on every day after the bound, and the lower bound on the date keeps the
// page on the window.
func afterKey(f repository.KPIFilter) string {
	if f.After.Date.IsZero() {
		return ""
	}
	return f.After.Key
}

func scanAll[T any](rows pgx.Rows, scan func(pgx.Rows) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Coverage implements ports.KPIReader.
func (r *Reader) Coverage(ctx context.Context, f repository.KPIFilter) ([]kpi.CoverageRow, error) {
	// a cursor-less page compares (date, path) with (the first day, "") and the first day holds only keys above "".
	rows, err := r.pool.Query(ctx, coverageSQL, f.Site.String(), f.Window.From.String(), f.Window.To.String(), lowerBound(f).String(), afterKey(f), f.Limit)
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(rs pgx.Rows) (kpi.CoverageRow, error) {
		var date time.Time
		var path string
		var row kpi.CoverageRow
		err := rs.Scan(&date, &path, &row.Required, &row.Published, &row.Counted, &row.GapAlerts)
		row.Date, row.Path = localDay(date), shared.QualificationName(path)
		return row, err
	})
}

// Stability implements ports.KPIReader.
func (r *Reader) Stability(ctx context.Context, f repository.KPIFilter) ([]kpi.StabilityRow, error) {
	rows, err := r.pool.Query(ctx, stabilitySQL, f.Site.String(), f.Window.From.String(), f.Window.To.String(), weekBound(f).String(), f.Limit)
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(rs pgx.Rows) (kpi.StabilityRow, error) {
		var week time.Time
		var row kpi.StabilityRow
		err := rs.Scan(&week, &row.Added, &row.Removed)
		row.Week = localDay(week)
		return row, err
	})
}

// Adherence implements ports.KPIReader.
func (r *Reader) Adherence(ctx context.Context, f repository.KPIFilter) ([]kpi.AdherenceRow, error) {
	rows, err := r.pool.Query(ctx, adherenceSQL, f.Site.String(), f.Window.From.String(), f.Window.To.String(), lowerBound(f).String(), afterKey(f), f.AsOf, f.Limit)
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(rs pgx.Rows) (kpi.AdherenceRow, error) {
		var date time.Time
		var code string
		var row kpi.AdherenceRow
		err := rs.Scan(&date, &code, &row.Heads, &row.NoShows, &row.Late)
		row.Date, row.Shift = localDay(date), shared.ShiftCode(code)
		return row, err
	})
}

// Flex implements ports.KPIReader.
func (r *Reader) Flex(ctx context.Context, f repository.KPIFilter) ([]kpi.FlexRow, error) {
	rows, err := r.pool.Query(ctx, flexSQL, f.Site.String(), f.Window.From.String(), f.Window.To.String(), dayBound(f).String(), f.Limit)
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(rs pgx.Rows) (kpi.FlexRow, error) {
		var date time.Time
		var row kpi.FlexRow
		err := rs.Scan(&date, &row.VetOpened, &row.VetFilled, &row.VetEndedHeadsOffered, &row.VetEndedHeadsAccepted, &row.VtoOpened, &row.VtoHeadsOffered, &row.VtoHeadsAccepted)
		row.Date = localDay(date)
		return row, err
	})
}

// Summary implements ports.KPIReader.
func (r *Reader) Summary(ctx context.Context, f repository.KPIFilter) (kpi.Summary, error) {
	s := kpi.Summary{Site: f.Site, Window: f.Window}
	var flex kpi.FlexRow
	err := r.pool.QueryRow(ctx, summarySQL, f.Site.String(), f.Window.From.String(), f.Window.To.String(), f.AsOf).Scan(
		&s.Coverage.Required, &s.Coverage.Published, &s.Coverage.Counted, &s.Coverage.GapAlerts, &s.Stability.Added, &s.Stability.Removed,
		&s.Adherence.Heads, &s.Adherence.NoShows, &s.Adherence.Late,
		&flex.VetOpened, &flex.VetFilled, &flex.VetEndedHeadsOffered, &flex.VetEndedHeadsAccepted, &flex.VtoOpened, &flex.VtoHeadsOffered, &flex.VtoHeadsAccepted,
		&s.Overtime.Heads, &s.Overtime.ScheduledMinutes, &s.Overtime.OvertimeMinutes, &s.Overtime.UncountedHeads, &s.RegularDefined)
	s.Flex = kpi.FlexTotals{FlexRow: flex}
	return s, err
}

// LastEvent implements ports.KPIReader.
func (r *Reader) LastEvent(ctx context.Context) (time.Time, bool, error) {
	var at time.Time
	err := r.pool.QueryRow(ctx, lastEventSQL).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return at.UTC(), err == nil, err
}

// localDay is the calendar day of a date column (pgx hands it back at midnight UTC).
func localDay(t time.Time) shared.LocalDate {
	return shared.LocalDate{Year: t.Year(), Month: t.Month(), Day: t.Day()}
}
