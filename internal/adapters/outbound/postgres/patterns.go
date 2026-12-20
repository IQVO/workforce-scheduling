package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// PatternRepo is the pgx-backed ports.PatternRepo over shift_patterns.
type PatternRepo struct {
	pool *pgxpool.Pool
}

// NewPatternRepo constructs a PatternRepo over pool.
func NewPatternRepo(pool *pgxpool.Pool) *PatternRepo { return &PatternRepo{pool: pool} }

const patternColumns = `site, code, name, zone, weekdays, start_time, end_time, crosses_midnight, breaks, status, version`

// Save implements ports.PatternRepo: an insert when expectedVersion is 0, else an update of the
// row still holding that version. A key that exists, a version that moved or a row that is not
// there is calendar.ErrConcurrentUpdate.
func (r *PatternRepo) Save(ctx context.Context, p *calendar.ShiftPattern, expectedVersion int64) error {
	snap := p.Snapshot()
	breaks, err := encodeBreaks(snap.Breaks)
	if err != nil {
		return err
	}
	weekdays := make([]int, 0, len(snap.Weekdays))
	for _, d := range snap.Weekdays {
		weekdays = append(weekdays, int(d))
	}
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		_, err = q.Exec(ctx, `INSERT INTO shift_patterns (`+patternColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			snap.Site, snap.Code, snap.Name, snap.Zone, weekdays, snap.Start, snap.End, snap.CrossesMidnight, breaks, snap.Status, snap.Version)
		if violatedConstraint(err) != "" {
			return calendar.ErrConcurrentUpdate
		}
		if err != nil {
			return fmt.Errorf("insert pattern %s at %s: %w", snap.Code, snap.Site, err)
		}
		return nil
	}
	tag, err := q.Exec(ctx, `UPDATE shift_patterns SET name = $3, zone = $4, weekdays = $5, start_time = $6, end_time = $7,
			crosses_midnight = $8, breaks = $9, status = $10, version = $11, updated_at = now()
		WHERE site = $1 AND code = $2 AND version = $12`,
		snap.Site, snap.Code, snap.Name, snap.Zone, weekdays, snap.Start, snap.End, snap.CrossesMidnight, breaks, snap.Status, snap.Version, expectedVersion)
	if err != nil {
		return fmt.Errorf("update pattern %s at %s: %w", snap.Code, snap.Site, err)
	}
	if tag.RowsAffected() == 0 {
		return calendar.ErrConcurrentUpdate
	}
	return nil
}

// Get implements ports.PatternRepo.
func (r *PatternRepo) Get(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error) {
	return r.get(ctx, site, code, "")
}

// GetForUpdate implements ports.PatternRepo: the row is locked until the unit of work ends.
func (r *PatternRepo) GetForUpdate(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error) {
	return r.get(ctx, site, code, " FOR UPDATE")
}

func (r *PatternRepo) get(ctx context.Context, site shared.SiteCode, code shared.ShiftCode, lock string) (*calendar.ShiftPattern, error) {
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+patternColumns+` FROM shift_patterns WHERE site = $1 AND code = $2`+lock, site.String(), code.String())
	snap, err := scanPattern(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: pattern %s at %s", ports.ErrNotFound, code, site)
	}
	if err != nil {
		return nil, fmt.Errorf("read pattern %s at %s: %w", code, site, err)
	}
	return restorePattern(snap)
}

// ListBySite implements ports.PatternRepo: ordered by shift code, bytewise (the column's C collation).
func (r *PatternRepo) ListBySite(ctx context.Context, site shared.SiteCode, includeRetired bool) ([]*calendar.ShiftPattern, error) {
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT `+patternColumns+` FROM shift_patterns
		WHERE site = $1 AND ($2 OR status <> 'RETIRED') ORDER BY code`, site.String(), includeRetired)
	if err != nil {
		return nil, fmt.Errorf("list patterns of %s: %w", site, err)
	}
	defer rows.Close()
	out := []*calendar.ShiftPattern{}
	for rows.Next() {
		snap, err := scanPattern(rows)
		if err != nil {
			return nil, fmt.Errorf("read patterns of %s: %w", site, err)
		}
		p, err := restorePattern(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list patterns of %s: %w", site, err)
	}
	return out, nil
}

func scanPattern(row pgx.Row) (calendar.PatternSnapshot, error) {
	var (
		snap     calendar.PatternSnapshot
		weekdays []int16
		breaks   []byte
	)
	if err := row.Scan(&snap.Site, &snap.Code, &snap.Name, &snap.Zone, &weekdays, &snap.Start, &snap.End, &snap.CrossesMidnight, &breaks, &snap.Status, &snap.Version); err != nil {
		return calendar.PatternSnapshot{}, err
	}
	for _, d := range weekdays {
		snap.Weekdays = append(snap.Weekdays, time.Weekday(d))
	}
	var err error
	if snap.Breaks, err = decodeBreaks(breaks); err != nil {
		return calendar.PatternSnapshot{}, fmt.Errorf("pattern %s at %s: %w", snap.Code, snap.Site, err)
	}
	return snap, nil
}

// restorePattern rebuilds the aggregate; a row that breaks an invariant is ErrInvalidSnapshot
// naming the key, never a panic.
func restorePattern(snap calendar.PatternSnapshot) (*calendar.ShiftPattern, error) {
	p, err := calendar.RestorePattern(snap)
	if err != nil {
		return nil, fmt.Errorf("restore pattern %s at %s: %w", snap.Code, snap.Site, err)
	}
	return p, nil
}
