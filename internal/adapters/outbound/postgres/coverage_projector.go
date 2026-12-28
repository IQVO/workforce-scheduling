package postgres

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// CoverageProjector is the pgx-backed ports.CoverageProjector over coverage (migration 0008).
type CoverageProjector struct {
	pool *pgxpool.Pool
}

// NewCoverageProjector constructs a CoverageProjector over pool.
func NewCoverageProjector(pool *pgxpool.Pool) *CoverageProjector {
	return &CoverageProjector{pool: pool}
}

// coverageColumns is a coverage row as the statements below return it.
const coverageColumns = `scheduled_shift_id::text, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, last_gap_announced, version, updated_at, evaluated_required, evaluated_published`

// coverageColumnsOfC is the same columns of the alias c, for a statement that has another source of the same names.
const coverageColumnsOfC = `c.scheduled_shift_id::text, c.path_id, c.site, c.required_heads, c.required_version, c.published_heads, c.draft_heads, c.gap_heads, c.site_mismatch, c.last_gap_announced, c.version, c.updated_at, c.evaluated_required, c.evaluated_published`

// measureCTE measures the keys of $1 (shift ids), $2 (paths) and $3 (the sites to create a missing row with) in one
// pass: the plan with the smallest key that names each, the assignments of its shift on its path counted by the
// status of their schedule, and the site of the shift when the calendar holds it. The counts read the assignment
// table through its (scheduled shift, intended path) index.
const measureCTE = `WITH k AS (
	SELECT t.shift::uuid AS shift, t.path, t.site
	FROM unnest($1::text[], $2::text[], $3::text[]) AS t(shift, path, site)
), need AS (
	SELECT DISTINCT ON (r.scheduled_shift_id, r.path_id) r.scheduled_shift_id AS shift, r.path_id AS path, r.site, r.planned_heads, r.version
	FROM labour_plan_requirements r JOIN k ON r.scheduled_shift_id = k.shift AND r.path_id = k.path
	ORDER BY r.scheduled_shift_id, r.path_id, r.site, r.shift_id
), seen AS (
	SELECT a.scheduled_shift_id AS shift, a.intended_path AS path,
		(count(*) FILTER (WHERE s.status = 'PUBLISHED'))::int AS published, (count(*) FILTER (WHERE s.status = 'DRAFT'))::int AS draft
	FROM work_schedule_assignments a
	JOIN work_schedules s ON s.site = a.site AND s.from_date = a.from_date AND s.to_date = a.to_date
	JOIN k ON a.scheduled_shift_id = k.shift AND a.intended_path = k.path
	GROUP BY a.scheduled_shift_id, a.intended_path
), m AS (
	SELECT k.shift, k.path, k.site AS target_site, n.site AS need_site, COALESCE(n.planned_heads, 0) AS required, COALESCE(n.version, 0) AS required_version,
		COALESCE(x.published, 0) AS published, COALESCE(x.draft, 0) AS draft, sh.site AS shift_site
	FROM k
	LEFT JOIN need n ON n.shift = k.shift AND n.path = k.path
	LEFT JOIN seen x ON x.shift = k.shift AND x.path = k.path
	LEFT JOIN scheduled_shifts sh ON sh.id = k.shift
)`

// insertMissing creates, in the byte order of the keys, the rows that are not there, already measured.
const insertMissing = measureCTE + `
INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads,
		site_mismatch, last_gap_announced, version, updated_at)
SELECT m.shift, m.path, COALESCE(m.need_site, m.target_site), m.required, m.required_version, m.published, m.draft, GREATEST(0, m.required - m.published),
	m.shift_site IS NOT NULL AND m.shift_site <> COALESCE(m.need_site, m.target_site), NULL, 1, $4
FROM m ORDER BY m.shift, m.path
ON CONFLICT (scheduled_shift_id, path_id) DO NOTHING
RETURNING ` + coverageColumns

// lockRows holds the rows of the keys until the end of the transaction, in the byte order of the keys (the sort sits
// below the lock): every writer takes the rows it may wait for in the same order, so two never wait in a circle.
const lockRows = `SELECT 1 FROM coverage
WHERE (scheduled_shift_id, path_id) IN (SELECT t.shift::uuid, t.path FROM unnest($1::text[], $2::text[]) AS t(shift, path))
ORDER BY scheduled_shift_id, path_id FOR UPDATE`

// factsDiffer is the test of a row against its measure: whether anything the row says moved (the announcements and the
// version are not facts). mismatchNow is whether the plan is of another site than the shift, which is never evaluated.
const (
	factsDiffer = `(c.site, c.required_heads, c.required_version, c.published_heads, c.draft_heads, c.gap_heads, c.site_mismatch) IS DISTINCT FROM
	(COALESCE(m.need_site, c.site), m.required, m.required_version, m.published, m.draft, GREATEST(0, m.required - m.published),
	 m.shift_site IS NOT NULL AND m.shift_site <> COALESCE(m.need_site, c.site))`
	mismatchNow = `(m.shift_site IS NOT NULL AND m.shift_site <> COALESCE(m.need_site, c.site))`
)

// recompute is the ONE statement that counts from the assignment table: it measures the keys and rewrites, with the version
// bumped, every row whose facts differ from what it holds. A row whose facts did not change keeps its version and its time; it
// is still returned when its evaluation is news (it never was evaluated, or the heads it requires or the heads scheduled on its
// path differ from the last evaluation), so that the caller announces it.
const recompute = measureCTE + `
UPDATE coverage c SET
	site = COALESCE(m.need_site, c.site), required_heads = m.required, required_version = m.required_version,
	published_heads = m.published, draft_heads = m.draft, gap_heads = GREATEST(0, m.required - m.published),
	site_mismatch = m.shift_site IS NOT NULL AND m.shift_site <> COALESCE(m.need_site, c.site),
	version = CASE WHEN ` + factsDiffer + ` THEN c.version + 1 ELSE c.version END,
	updated_at = CASE WHEN ` + factsDiffer + ` THEN $4 ELSE c.updated_at END
FROM m
WHERE c.scheduled_shift_id = m.shift AND c.path_id = m.path
AND (` + factsDiffer + ` OR (NOT ` + mismatchNow + ` AND (c.evaluated_required, c.evaluated_published) IS DISTINCT FROM (m.required, m.published)))
RETURNING ` + coverageColumnsOfC + `

`

// announce records the gap of the events raised as the last one announced, and recordEvaluated the heads of the evaluations raised.
const announce = `UPDATE coverage c SET last_gap_announced = u.gap
FROM unnest($1::text[], $2::text[], $3::int[]) AS u(shift, path, gap)
WHERE c.scheduled_shift_id = u.shift::uuid AND c.path_id = u.path`

const recordEvaluated = `UPDATE coverage c SET evaluated_required = u.required, evaluated_published = u.published
FROM unnest($1::text[], $2::text[], $3::int[], $4::int[]) AS u(shift, path, required, published)
WHERE c.scheduled_shift_id = u.shift::uuid AND c.path_id = u.path`

// Refresh implements ports.CoverageProjector with four statements in the transaction of the caller (or of its own,
// when there is none): it creates the missing rows, locks the rows in key order, recomputes the stale ones with one
// statement and records the gap of the events it raises. A caller refreshes once per unit of work: two refreshes of
// overlapping sets in one transaction could take the locks of the second after the first transaction waited on them.
func (p *CoverageProjector) Refresh(ctx context.Context, targets []coverage.Target, at time.Time) ([]coverage.Event, error) {
	targets = coverage.Normalise(targets)
	if len(targets) == 0 {
		return nil, nil
	}
	if _, ok := pgtx.From(ctx); !ok {
		var evs []coverage.Event
		err := NewUnitOfWork(p.pool).Do(ctx, func(ctx context.Context) (err error) {
			evs, err = p.refresh(ctx, targets, at)
			return err
		})
		return evs, err
	}
	return p.refresh(ctx, targets, at)
}

func (p *CoverageProjector) refresh(ctx context.Context, targets []coverage.Target, at time.Time) ([]coverage.Event, error) {
	q := queryFor(ctx, p.pool)
	shifts, paths, sites := make([]string, len(targets)), make([]string, len(targets)), make([]string, len(targets))
	for i, t := range targets {
		shifts[i], paths[i], sites[i] = t.Key.Shift.String(), t.Key.Path.String(), t.Site.String()
	}
	created, err := queryRows(ctx, q, insertMissing, shifts, paths, sites, at)
	if err != nil {
		return nil, fmt.Errorf("create the coverage rows: %w", err)
	}
	if _, err := q.Exec(ctx, lockRows, shifts, paths); err != nil {
		return nil, classifyStoreError(fmt.Errorf("lock the coverage rows: %w", err))
	}
	updated, err := queryRows(ctx, q, recompute, shifts, paths, sites, at)
	if err != nil {
		return nil, fmt.Errorf("recompute the coverage rows: %w", err)
	}
	return p.announce(ctx, q, touched(created, updated), at)
}

// touched merges the rows the statements wrote: an updated row replaces the one created in the same call.
func touched(created, updated []coverage.Row) []coverage.Row {
	byKey := map[coverage.Key]coverage.Row{}
	for _, r := range created {
		byKey[r.Key] = r
	}
	for _, r := range updated {
		byKey[r.Key] = r
	}
	out := make([]coverage.Row, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	return out
}

// announce decides, row by row in key order, whether the evaluation and the gap are news, records them and returns the events
// (for a row its evaluation, then its gap).
func (p *CoverageProjector) announce(ctx context.Context, q querier, rows []coverage.Row, at time.Time) ([]coverage.Event, error) {
	sortRows(rows)
	var evs []coverage.Event
	var shifts, paths []string
	var gaps []int32
	var evShifts, evPaths []string
	var required, scheduled []int32
	for _, r := range rows {
		evaluate := r.ShouldEvaluate()
		raise := coverage.ShouldRaise(r.Gap, r.Announced, r.LastGap, r.SiteMismatch)
		evs = append(evs, coverage.Raised(r, evaluate, raise, at)...)
		if evaluate {
			evShifts, evPaths = append(evShifts, r.Key.Shift.String()), append(evPaths, r.Key.Path.String())
			required, scheduled = append(required, int32(r.Required)), append(scheduled, int32(r.Published)) //nolint:gosec // heads are non-negative int32 columns
		}
		if raise {
			shifts, paths, gaps = append(shifts, r.Key.Shift.String()), append(paths, r.Key.Path.String()), append(gaps, int32(r.Gap)) //nolint:gosec // a gap is a non-negative int32 column
		}
	}
	if len(evShifts) > 0 {
		if _, err := q.Exec(ctx, recordEvaluated, evShifts, evPaths, required, scheduled); err != nil {
			return nil, fmt.Errorf("record the evaluated coverage: %w", classifyStoreError(err))
		}
	}
	if len(shifts) > 0 {
		if _, err := q.Exec(ctx, announce, shifts, paths, gaps); err != nil {
			return nil, fmt.Errorf("record the announced gaps: %w", err)
		}
	}
	return evs, nil
}

// queryRows runs a statement that returns coverage rows.
func queryRows(ctx context.Context, q querier, sql string, args ...any) ([]coverage.Row, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []coverage.Row
	for rows.Next() {
		r, err := scanCoverage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, classifyStoreError(rows.Err())
}

func scanCoverage(row pgx.Row) (coverage.Row, error) {
	var r coverage.Row
	var shift, path, site string
	var last *int32
	if err := row.Scan(&shift, &path, &site, &r.Required, &r.RequiredVersion, &r.Published, &r.Draft, &r.Gap, &r.SiteMismatch, &last, &r.Version, &r.UpdatedAt, &r.EvaluatedRequired, &r.EvaluatedPublished); err != nil {
		return coverage.Row{}, fmt.Errorf("read a coverage row: %w", err)
	}
	r.Key = coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path)}
	r.Site = shared.SiteCode(site)
	if last != nil {
		r.Announced, r.LastGap = true, int(*last)
	}
	r.UpdatedAt = r.UpdatedAt.UTC()
	return r, nil
}

func sortRows(rows []coverage.Row) {
	slices.SortFunc(rows, func(a, b coverage.Row) int { return a.Key.Compare(b.Key) })
}
