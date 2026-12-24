package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// CoverageReader is the pgx-backed ports.CoverageReader over coverage and labour_plan_requirements.
type CoverageReader struct {
	pool *pgxpool.Pool
}

// NewCoverageReader constructs a CoverageReader over pool.
func NewCoverageReader(pool *pgxpool.Pool) *CoverageReader { return &CoverageReader{pool: pool} }

// entryColumns is a coverage row with the flag of its shift: the calendar's status is joined at the time of the read, by
// the primary key of the shift, and a shift the database does not hold is not cancelled.
const entryColumns = coverageColumnsOfC + `, COALESCE(s.status = 'CANCELLED', false)`

const entryFrom = ` FROM coverage c LEFT JOIN scheduled_shifts s ON s.id = c.scheduled_shift_id`

func scanEntry(row pgx.Row) (repository.CoverageEntry, error) {
	var cancelled bool
	r, err := scanCoverage(&flagged{row: row, flag: &cancelled})
	return repository.CoverageEntry{Row: r, ShiftCancelled: cancelled}, err
}

// flagged scans the twelve columns of a coverage row and then the flag that follows them.
type flagged struct {
	row  pgx.Row
	flag *bool
}

func (f *flagged) Scan(dest ...any) error { return f.row.Scan(append(dest, f.flag)...) }

// Get implements ports.CoverageReader.
func (c *CoverageReader) Get(ctx context.Context, key coverage.Key) (repository.CoverageEntry, error) {
	entry, err := scanEntry(queryFor(ctx, c.pool).QueryRow(ctx,
		`SELECT `+entryColumns+entryFrom+` WHERE c.scheduled_shift_id = $1::uuid AND c.path_id = $2`, key.Shift.String(), key.Path.String()))
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.CoverageEntry{}, fmt.Errorf("%w: coverage of %s on %s", ports.ErrNotFound, key.Shift, key.Path)
	}
	return entry, err
}

// List implements ports.CoverageReader. The statement is built from constant predicates, one per field the filter
// sets, each a plain comparison on an indexed column, with every value bound as a parameter (an `$1 IS NULL OR`
// form would not survive a generic plan): the keyset comparison is a row comparison on the (site, scheduled shift,
// path) index. The ORDER BY names the table's columns: the shift is selected as text, and a bare name in an ORDER BY
// means the output column, which would sort the text and give up the order of the index. The open-gap filter also
// leaves out the shifts the calendar has cancelled, by the join on the shift's primary key.
func (c *CoverageReader) List(ctx context.Context, f repository.CoverageFilter) ([]repository.CoverageEntry, error) {
	if f.Limit < 1 || (f.Gap != "" && f.Gap != repository.GapOpen && f.Gap != repository.GapClosed) {
		return nil, repository.ErrInvalidCoverageFilter
	}
	var where []string
	var args []any
	bind := func(predicate string, value any) {
		args = append(args, value)
		where = append(where, strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if f.Site != "" {
		bind("c.site = ?", f.Site.String())
	}
	if f.Shift != "" {
		bind("c.scheduled_shift_id = ?::uuid", f.Shift.String())
	}
	if f.Path != "" {
		bind("c.path_id = ?", f.Path.String())
	}
	if f.Gap == repository.GapOpen {
		where = append(where, "c.gap_heads > 0", "s.status IS DISTINCT FROM 'CANCELLED'")
	}
	if f.Gap == repository.GapClosed {
		where = append(where, "c.gap_heads = 0")
	}
	if f.After != nil {
		args = append(args, f.After.Site.String(), f.After.Key.Shift.String(), f.After.Key.Path.String())
		n := len(args)
		where = append(where, fmt.Sprintf("(c.site, c.scheduled_shift_id, c.path_id) > ($%d, $%d::uuid, $%d)", n-2, n-1, n))
	}
	args = append(args, f.Limit)
	sql := `SELECT ` + entryColumns + entryFrom + whereClause(where) + ` ORDER BY c.site, c.scheduled_shift_id, c.path_id LIMIT $` + strconv.Itoa(len(args))
	rows, err := queryFor(ctx, c.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []repository.CoverageEntry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, classifyStoreError(rows.Err())
}

func whereClause(where []string) string {
	if len(where) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(where, " AND ")
}

// Unmatched implements ports.CoverageReader: the stored plans that name no scheduled shift, in the byte order of
// their key, from the partial index that holds exactly them.
func (c *CoverageReader) Unmatched(ctx context.Context, f repository.UnmatchedFilter) ([]coverage.Requirement, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidCoverageFilter
	}
	args := []any{f.Limit}
	sql := `SELECT ` + requirementColumns + ` FROM labour_plan_requirements WHERE scheduled_shift_id IS NULL`
	if f.After != nil {
		args = append(args, f.After.Site.String(), f.After.ShiftId, f.After.Path.String())
		sql += ` AND (site, shift_id, path_id) > ($2, $3, $4)`
	}
	rows, err := queryFor(ctx, c.pool).Query(ctx, sql+` ORDER BY site, shift_id, path_id LIMIT $1`, args...)
	if err != nil {
		return nil, fmt.Errorf("list unmatched labour plans: %w", err)
	}
	defer rows.Close()
	var out []coverage.Requirement
	for rows.Next() {
		r, err := scanRequirement(rows)
		if err != nil {
			return nil, fmt.Errorf("read a labour plan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountUnmatched implements ports.CoverageReader.
func (c *CoverageReader) CountUnmatched(ctx context.Context) (int, error) {
	var n int
	err := queryFor(ctx, c.pool).QueryRow(ctx, `SELECT count(*) FROM labour_plan_requirements WHERE scheduled_shift_id IS NULL`).Scan(&n)
	return n, err
}
