package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var errLimit = errors.New("postgres: the limit of a shift listing must be positive")

// List implements ports.ShiftRepo: at most f.Limit shifts matching the filter, ordered by (date,
// start instant, id) ascending and strictly after f.After.
func (r *ShiftRepo) List(ctx context.Context, f repository.ShiftFilter) ([]*calendar.ScheduledShift, error) {
	if f.Limit < 1 {
		return nil, errLimit
	}
	sql, args := listQuery(f)
	rows, err := queryFor(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list shifts: %w", err)
	}
	defer rows.Close()
	out := make([]*calendar.ScheduledShift, 0, min(f.Limit, 128))
	for rows.Next() {
		snap, err := scanShift(rows)
		if err != nil {
			return nil, fmt.Errorf("read shifts: %w", err)
		}
		s, err := restoreShift(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list shifts: %w", err)
	}
	return out, nil
}

// listQuery builds the listing from constant predicates, one per field the filter sets, with
// every value bound as a parameter. Each predicate is a plain comparison on an indexed column,
// so the planner can use the (site, shift_date, start_at, id) index (an `$1 IS NULL OR` form
// would not survive a generic plan).
func listQuery(f repository.ShiftFilter) (string, []any) {
	var (
		where []string
		args  []any
	)
	bind := func(predicate string, value any) {
		args = append(args, value)
		where = append(where, strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if f.Site != "" {
		bind("site = ?", f.Site.String())
	}
	if f.Code != "" {
		bind("code = ?", f.Code.String())
	}
	if f.Status != "" {
		bind("status = ?", string(f.Status))
	}
	if f.From != (shared.LocalDate{}) {
		bind("shift_date >= ?::date", f.From.String())
	}
	if f.To != (shared.LocalDate{}) {
		bind("shift_date <= ?::date", f.To.String())
	}
	if f.After != nil {
		args = append(args, f.After.Date.String(), f.After.Start, f.After.Id.String())
		n := len(args)
		where = append(where, fmt.Sprintf("(shift_date, start_at, id) > ($%d::date, $%d, $%d::uuid)", n-2, n-1, n))
	}
	sql := `SELECT ` + shiftColumns + ` FROM scheduled_shifts`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, ` AND `)
	}
	args = append(args, f.Limit)
	return sql + ` ORDER BY shift_date, start_at, id LIMIT $` + strconv.Itoa(len(args)), args
}
