package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// List implements ports.ProfileRepo: at most f.Limit profiles matching the filter, ordered by associate id
// in byte order and strictly after f.After. Every row carries all of its qualifications, not only the
// one that matched.
func (r *ProfileRepo) List(ctx context.Context, f repository.ProfileFilter) ([]*profile.WorkProfile, error) {
	if f.Limit < 1 || (f.QualifiedFor == "") != f.On.IsZero() {
		return nil, repository.ErrInvalidProfileFilter
	}
	sql, args := profileListQuery(f)
	rows, err := queryFor(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list work profiles: %w", err)
	}
	defer rows.Close()
	out := make([]*profile.WorkProfile, 0, min(f.Limit, 128))
	for rows.Next() {
		snap, err := scanProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("read work profiles: %w", err)
		}
		p, err := restoreProfile(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list work profiles: %w", err)
	}
	return out, nil
}

// profileListQuery builds the listing from constant predicates, one per field the filter sets, with every
// value bound as a parameter. The key comparison and the order name the "C" collation again, so the page
// boundary is a byte comparison whatever the column is declared as (the migration also pins it).
func profileListQuery(f repository.ProfileFilter) (string, []any) {
	var (
		where []string
		args  []any
	)
	// bind appends the values as parameters and numbers the "?" of the predicate in order.
	bind := func(predicate string, values ...any) {
		for _, v := range values {
			args = append(args, v)
			predicate = strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where = append(where, predicate)
	}
	if f.Site != "" {
		bind("p.home_site = ?", f.Site.String())
	}
	if f.Employment != "" {
		bind("p.employment = ?", string(f.Employment))
	}
	if f.QualifiedFor != "" {
		// Both ends of the window are inclusive; no valid_until never expires.
		bind(`EXISTS (SELECT 1 FROM work_profile_qualifications f WHERE f.associate_id = p.associate_id AND f.name = ?
			AND f.valid_from <= ?::date AND (f.valid_until IS NULL OR f.valid_until >= ?::date))`,
			f.QualifiedFor.String(), f.On.String(), f.On.String())
	}
	if f.After != "" {
		bind(`p.associate_id COLLATE "C" > ?`, f.After.String())
	}
	sql := `SELECT ` + profileColumns + ` FROM work_profiles p`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, ` AND `)
	}
	args = append(args, f.Limit)
	return sql + ` ORDER BY p.associate_id COLLATE "C" LIMIT $` + strconv.Itoa(len(args)), args
}
