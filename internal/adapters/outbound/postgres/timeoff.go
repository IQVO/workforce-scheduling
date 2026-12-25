package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// TimeOffRepo is the pgx-backed ports.TimeOffRepo over time_off_requests (migration 0010).
type TimeOffRepo struct {
	pool *pgxpool.Pool
}

// NewTimeOffRepo constructs a TimeOffRepo over pool.
func NewTimeOffRepo(pool *pgxpool.Pool) *TimeOffRepo { return &TimeOffRepo{pool: pool} }

// timeOffColumns is the column list every read selects, in the order scanTimeOff reads it.
const timeOffColumns = `id::text, site, associate_id, window_start, window_end, reason_code, state, version, requested_at,
	approved_at, declined_at, cancelled_at, updated_at`

// timeOffInsertColumns is the same list as the names the insert writes, in the same order.
const timeOffInsertColumns = `id, site, associate_id, window_start, window_end, reason_code, state, version, requested_at,
	approved_at, declined_at, cancelled_at, updated_at`

// Save implements ports.TimeOffRepo: an insert when expectedVersion is 0, else an update of the row still holding that
// version. An id that is stored on insert, a version that moved and a row that is not there on update are all
// timeoff.ErrConcurrentUpdate. The insert is ON CONFLICT DO NOTHING so that a lost race does not abort the transaction of the
// REST edge, which answers it from the same one.
func (r *TimeOffRepo) Save(ctx context.Context, req *timeoff.Request, expectedVersion int64) error {
	snap := req.Snapshot()
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		tag, err := q.Exec(ctx, `INSERT INTO time_off_requests (`+timeOffInsertColumns+`) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (id) DO NOTHING`,
			snap.Id, snap.Site, snap.AssociateId, snap.WindowStart, snap.WindowEnd, snap.Reason, snap.State, snap.Version, snap.RequestedAt,
			stamp(snap.ApprovedAt), stamp(snap.DeclinedAt), stamp(snap.CancelledAt), snap.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert time off request %s: %w", snap.Id, err)
		}
		if tag.RowsAffected() == 0 {
			return timeoff.ErrConcurrentUpdate
		}
		return nil
	}
	tag, err := q.Exec(ctx, `UPDATE time_off_requests SET state = $2, version = $3, approved_at = $4, declined_at = $5, cancelled_at = $6, updated_at = $7
		WHERE id = $1::uuid AND version = $8`,
		snap.Id, snap.State, snap.Version, stamp(snap.ApprovedAt), stamp(snap.DeclinedAt), stamp(snap.CancelledAt), snap.UpdatedAt, expectedVersion)
	if err != nil {
		return fmt.Errorf("update time off request %s: %w", snap.Id, err)
	}
	if tag.RowsAffected() == 0 {
		return timeoff.ErrConcurrentUpdate
	}
	return nil
}

// stamp is the column value of a decision instant: NULL for the zero time of a stamp that does not apply.
func stamp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// Get implements ports.TimeOffRepo: a plain read, no lock.
func (r *TimeOffRepo) Get(ctx context.Context, id timeoff.Id) (*timeoff.Request, error) {
	return r.read(ctx, id, "")
}

// GetForUpdate implements ports.TimeOffRepo: the row is locked until the unit of work ends. A writer that waited for the lock
// reads the row as the winner left it.
func (r *TimeOffRepo) GetForUpdate(ctx context.Context, id timeoff.Id) (*timeoff.Request, error) {
	return r.read(ctx, id, " FOR UPDATE")
}

func (r *TimeOffRepo) read(ctx context.Context, id timeoff.Id, lock string) (*timeoff.Request, error) {
	if !id.Valid() { // an id the uuid column cannot hold is a miss, not a database error
		return nil, fmt.Errorf("%w: time off request %s", ports.ErrNotFound, id)
	}
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+timeOffColumns+` FROM time_off_requests WHERE id = $1::uuid`+lock, id.String())
	snap, err := scanTimeOff(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: time off request %s", ports.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("read time off request %s: %w", id, err)
	}
	return restoreTimeOff(snap)
}

// List implements ports.TimeOffRepo: at most f.Limit requests matching the filter, ordered by (site, associate, id) in byte
// order and strictly after f.After.
func (r *TimeOffRepo) List(ctx context.Context, f repository.TimeOffFilter) ([]*timeoff.Request, error) {
	if f.Limit < 1 || (f.State != "" && !f.State.Valid()) || (!f.From.IsZero() && !f.To.IsZero() && !f.To.After(f.From)) {
		return nil, repository.ErrInvalidTimeOffFilter
	}
	sql, args := timeOffListQuery(f)
	rows, err := queryFor(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list time off requests: %w", err)
	}
	defer rows.Close()
	out := make([]*timeoff.Request, 0, min(f.Limit, 128))
	for rows.Next() {
		snap, err := scanTimeOff(rows)
		if err != nil {
			return nil, fmt.Errorf("read time off requests: %w", err)
		}
		req, err := restoreTimeOff(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list time off requests: %w", err)
	}
	return out, nil
}

// timeOffListQuery builds the listing from constant predicates, one per field the filter sets, with every value bound as a
// parameter. The key comparison and the order name the "C" collation again, so the page boundary is a byte comparison
// whatever the column is declared as (the migration also pins it).
func timeOffListQuery(f repository.TimeOffFilter) (string, []any) {
	var (
		where []string
		args  []any
	)
	bind := func(predicate string, values ...any) {
		for _, v := range values {
			args = append(args, v)
			predicate = strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where = append(where, predicate)
	}
	if f.Site != "" {
		bind("site = ?", f.Site.String())
	}
	if f.Associate != "" {
		bind("associate_id = ?", f.Associate.String())
	}
	if f.State != "" {
		bind("state = ?", string(f.State))
	}
	if !f.From.IsZero() || !f.To.IsZero() { // the range overlap, so the index of the windows serves it; a bound not given is open
		var from, to any
		if !f.From.IsZero() {
			from = f.From
		}
		if !f.To.IsZero() {
			to = f.To
		}
		bind("tstzrange(window_start, window_end, '[)') && tstzrange(?, ?, '[)')", from, to)
	}
	if f.After != nil {
		bind(`(site COLLATE "C", associate_id COLLATE "C", id) > (?, ?, ?::uuid)`, f.After.Site.String(), f.After.Associate.String(), f.After.Id.String())
	}
	sql := `SELECT ` + timeOffColumns + ` FROM time_off_requests`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, ` AND `)
	}
	args = append(args, f.Limit)
	return sql + ` ORDER BY site COLLATE "C", associate_id COLLATE "C", id LIMIT $` + strconv.Itoa(len(args)), args
}

func scanTimeOff(row pgx.Row) (timeoff.Snapshot, error) {
	var (
		snap                          timeoff.Snapshot
		approved, declined, cancelled *time.Time
	)
	if err := row.Scan(&snap.Id, &snap.Site, &snap.AssociateId, &snap.WindowStart, &snap.WindowEnd, &snap.Reason, &snap.State, &snap.Version,
		&snap.RequestedAt, &approved, &declined, &cancelled, &snap.UpdatedAt); err != nil {
		return timeoff.Snapshot{}, err
	}
	snap.WindowStart, snap.WindowEnd = snap.WindowStart.UTC(), snap.WindowEnd.UTC()
	snap.RequestedAt, snap.UpdatedAt = snap.RequestedAt.UTC(), snap.UpdatedAt.UTC()
	for _, p := range []struct {
		from *time.Time
		to   *time.Time
	}{{approved, &snap.ApprovedAt}, {declined, &snap.DeclinedAt}, {cancelled, &snap.CancelledAt}} {
		if p.from != nil {
			*p.to = p.from.UTC()
		}
	}
	return snap, nil
}

// restoreTimeOff rebuilds the aggregate; a row that breaks an invariant the CHECK constraints do not cover (a site with a
// control character) is ErrInvalidSnapshot naming the request, never a panic.
func restoreTimeOff(snap timeoff.Snapshot) (*timeoff.Request, error) {
	req, err := timeoff.Restore(snap)
	if err != nil {
		return nil, fmt.Errorf("restore time off request %s: %w", snap.Id, err)
	}
	return req, nil
}
