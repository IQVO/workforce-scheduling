package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// updateRows rewrites the rows of the arrays whose stored version is the one before theirs (the rows are held, so the
// guard only ever refuses a bug), and insertRows adds the rows of version 1 that are not stored.
const (
	updateRows = `UPDATE schedule_adherence a SET site = u.site, from_date = u.from_date, to_date = u.to_date, shift_date = u.shift_date,
	scheduled_start = u.start, scheduled_end = u.finish, status = u.status, started_at = u.started_at, ended_at = u.ended_at,
	minutes_late = u.late, minutes_early = u.early, evaluated_at = u.evaluated_at, version = u.version, last_missed_announced = u.announced
FROM ` + unnestRows + ` WHERE a.scheduled_shift_id = u.shift AND a.associate_id = u.associate AND a.version = u.version - 1`
	insertRows = `INSERT INTO schedule_adherence (scheduled_shift_id, associate_id, site, from_date, to_date, shift_date, scheduled_start, scheduled_end,
	status, started_at, ended_at, minutes_late, minutes_early, evaluated_at, version, last_missed_announced)
SELECT u.shift, u.associate, u.site, u.from_date, u.to_date, u.shift_date, u.start, u.finish, u.status, u.started_at, u.ended_at, u.late, u.early,
	u.evaluated_at, u.version, u.announced
FROM ` + unnestRows + ` WHERE u.version = 1 ORDER BY u.shift, u.associate ON CONFLICT (scheduled_shift_id, associate_id) DO NOTHING`
	unnestRows = `unnest($1::uuid[], $2::text[], $3::text[], $4::date[], $5::date[], $6::date[], $7::timestamptz[], $8::timestamptz[], $9::text[],
	$10::timestamptz[], $11::timestamptz[], $12::int[], $13::int[], $14::timestamptz[], $15::bigint[], $16::text[])
	AS u(shift, associate, site, from_date, to_date, shift_date, start, finish, status, started_at, ended_at, late, early, evaluated_at, version, announced)`
)

// Save implements ports.AdherenceStore.
func (s *AdherenceStore) Save(ctx context.Context, rows []adherence.Row) error {
	if len(rows) == 0 {
		return nil
	}
	n := len(rows)
	shifts, who, sites, from, to, days := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	start, finish, evaluated := make([]time.Time, n), make([]time.Time, n), make([]time.Time, n)
	started, ended := make([]*time.Time, n), make([]*time.Time, n)
	status, announced := make([]string, n), make([]*string, n)
	late, early, versions := make([]int32, n), make([]int32, n), make([]int64, n)
	for i, r := range rows {
		shifts[i], who[i], sites[i] = r.Shift.String(), r.Associate.String(), r.Site.String()
		from[i], to[i], days[i] = r.From.String(), r.To.String(), r.Day.String()
		start[i], finish[i], evaluated[i], started[i], ended[i] = r.Start.UTC(), r.End.UTC(), r.EvaluatedAt.UTC(), r.StartedAt, r.EndedAt
		status[i], late[i], early[i], versions[i] = string(r.Status), int32(r.MinutesLate), int32(r.MinutesEarly), r.Version //nolint:gosec // minutes of a shift are far below 2^31
		if r.LastMissed != "" {
			l := string(r.LastMissed)
			announced[i] = &l
		}
	}
	args := []any{shifts, who, sites, from, to, days, start, finish, status, started, ended, late, early, evaluated, versions, announced}
	q := queryFor(ctx, s.pool)
	updated, err := q.Exec(ctx, updateRows, args...)
	if err != nil {
		return classifyStoreError(fmt.Errorf("update the adherence rows: %w", err))
	}
	inserted, err := q.Exec(ctx, insertRows, args...)
	if err != nil {
		return classifyStoreError(fmt.Errorf("insert the adherence rows: %w", err))
	}
	if got := int(updated.RowsAffected() + inserted.RowsAffected()); got != n {
		return fmt.Errorf("%w: %d of %d adherence rows were written over the version they were read at", shared.ErrConcurrentUpdate, got, n)
	}
	return nil
}

// claimDue takes the earliest pending row whose window started at or before the cutoff, with the flag of its shift. The
// partial index on pending rows is read in the order of the start; a row another transaction holds is skipped.
const claimDue = `SELECT ` + adherenceColumns + `, COALESCE(sh.status = 'CANCELLED', false)
FROM schedule_adherence a LEFT JOIN scheduled_shifts sh ON sh.id = a.scheduled_shift_id
WHERE a.status = 'pending' AND a.scheduled_start <= $1 ORDER BY a.scheduled_start, a.scheduled_shift_id, a.associate_id LIMIT 1 FOR UPDATE OF a SKIP LOCKED`

// ClaimDue implements ports.AdherenceStore.
func (s *AdherenceStore) ClaimDue(ctx context.Context, now time.Time, noShowAfter time.Duration) (repository.AdherenceEntry, bool, error) {
	var cancelled bool
	row, err := scanAdherence(queryFor(ctx, s.pool).QueryRow(ctx, claimDue, now.Add(-noShowAfter)), &cancelled)
	if isNoRows(err) {
		return repository.AdherenceEntry{}, false, nil
	}
	if err != nil {
		return repository.AdherenceEntry{}, false, classifyStoreError(err)
	}
	return repository.AdherenceEntry{Row: row, ShiftCancelled: cancelled}, true, nil
}

// AttendanceRepo is the pgx-backed ports.AttendanceCopy over attendance_records.
type AttendanceRepo struct {
	pool *pgxpool.Pool
}

// NewAttendanceRepo constructs the attendance copy over pool.
func NewAttendanceRepo(pool *pgxpool.Pool) *AttendanceRepo { return &AttendanceRepo{pool: pool} }

// Record implements ports.AttendanceCopy. A fact without a site is stored with a NULL site.
func (a *AttendanceRepo) Record(ctx context.Context, r adherence.Record, receivedAt time.Time) error {
	var site *string
	if r.Site != "" {
		v := r.Site.String()
		site = &v
	}
	_, err := queryFor(ctx, a.pool).Exec(ctx,
		`INSERT INTO attendance_records (event_id, associate_id, site, kind, occurred_at, received_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		r.ID, r.Associate.String(), site, string(r.Kind), r.At.UTC(), receivedAt.UTC())
	return classifyStoreError(err)
}
