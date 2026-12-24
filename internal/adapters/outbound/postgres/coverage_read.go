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

// Get implements ports.CoverageReader.
func (c *CoverageReader) Get(ctx context.Context, key coverage.Key) (coverage.Row, error) {
	row, err := scanCoverage(queryFor(ctx, c.pool).QueryRow(ctx,
		`SELECT `+coverageColumns+` FROM coverage WHERE scheduled_shift_id = $1::uuid AND path_id = $2`, key.Shift.String(), key.Path.String()))
	if errors.Is(err, pgx.ErrNoRows) {
		return coverage.Row{}, fmt.Errorf("%w: coverage of %s on %s", ports.ErrNotFound, key.Shift, key.Path)
	}
	return row, err
}

// List implements ports.CoverageReader. The statement is built from constant predicates, one per field the filter
// sets, each a plain comparison on an indexed column, with every value bound as a parameter (an `$1 IS NULL OR`
// form would not survive a generic plan): the keyset comparison is a row comparison on the (site, scheduled shift,
// path) index. The ORDER BY names the table's columns: the shift is selected as text, and a bare name in an ORDER BY
// means the output column, which would sort the text and give up the order of the index.
func (c *CoverageReader) List(ctx context.Context, f repository.CoverageFilter) ([]coverage.Row, error) {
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
		bind("site = ?", f.Site.String())
	}
	if f.Shift != "" {
		bind("scheduled_shift_id = ?::uuid", f.Shift.String())
	}
	if f.Path != "" {
		bind("path_id = ?", f.Path.String())
	}
	if f.Gap == repository.GapOpen {
		where = append(where, "gap_heads > 0")
	}
	if f.Gap == repository.GapClosed {
		where = append(where, "gap_heads = 0")
	}
	if f.After != nil {
		args = append(args, f.After.Site.String(), f.After.Key.Shift.String(), f.After.Key.Path.String())
		n := len(args)
		where = append(where, fmt.Sprintf("(site, scheduled_shift_id, path_id) > ($%d, $%d::uuid, $%d)", n-2, n-1, n))
	}
	args = append(args, f.Limit)
	sql := `SELECT ` + coverageColumns + ` FROM coverage` + whereClause(where) + ` ORDER BY coverage.site, coverage.scheduled_shift_id, coverage.path_id LIMIT $` + strconv.Itoa(len(args))
	return queryRows(ctx, queryFor(ctx, c.pool), sql, args...)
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
