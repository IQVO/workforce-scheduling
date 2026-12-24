package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// Names of the constraints a refused write is told apart by (migration 0006).
const (
	schedulePrimaryKey   = "work_schedules_pkey"
	schedulePeriodExcl   = "work_schedules_no_overlapping_periods"
	assignmentDoubleBook = "work_schedule_assignments_no_double_booking"
)

// ScheduleRepo is the pgx-backed ports.ScheduleRepo over work_schedules and work_schedule_assignments.
type ScheduleRepo struct {
	pool *pgxpool.Pool
}

// NewScheduleRepo constructs a ScheduleRepo over pool.
func NewScheduleRepo(pool *pgxpool.Pool) *ScheduleRepo { return &ScheduleRepo{pool: pool} }

// Save implements ports.ScheduleRepo: an insert when expectedVersion is 0, else an update of the row still holding
// that version, then the assignment rows brought in line with the snapshot in the same transaction (the unit of
// work the caller runs in), so a refused update touches none of them.
//
// The three rules the database settles are told apart by the constraint that refused the write: the key of a
// stored schedule is schedule.ErrScheduleExists, a period that overlaps another of the site is
// schedule.ErrScheduleOverlaps and an associate on two overlapping shifts is schedule.ErrDoubleBooked. A writer
// that races another waits for it: when the other commits it is refused, when the other rolls back it goes on.
func (r *ScheduleRepo) Save(ctx context.Context, s *schedule.WorkSchedule, expectedVersion int64) error {
	if _, ok := pgtx.From(ctx); ok {
		return r.save(ctx, s.Snapshot(), expectedVersion)
	}
	// Outside a unit of work the schedule row and its assignment rows are still one change: a refusal of the
	// second must not leave the first behind.
	return NewUnitOfWork(r.pool).Do(ctx, func(ctx context.Context) error { return r.save(ctx, s.Snapshot(), expectedVersion) })
}

func (r *ScheduleRepo) save(ctx context.Context, snap schedule.Snapshot, expectedVersion int64) error {
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		// Inserts of one site take turns: two periods that overlap, written together, would otherwise each wait for
		// the other's uncommitted row and the database would break the tie with a deadlock. Behind the lock the
		// second sees the first's row and is refused with the overlap, as it would be one after the other.
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "work_schedules:"+snap.Site); err != nil {
			return fmt.Errorf("lock the periods of site %s: %w", snap.Site, err)
		}
		_, err := q.Exec(ctx, `INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at, published_at)
			VALUES ($1, $2::date, $3::date, $4, $5, $6, $7, $8, $9)`,
			snap.Site, snap.From, snap.To, snap.Status, snap.Version, snap.LateChanges, snap.OpenedAt, snap.UpdatedAt, publishedAt(snap.PublishedAt))
		if err := mapScheduleWrite(err, snap, "insert"); err != nil {
			return err
		}
		return syncAssignments(ctx, q, snap)
	}
	tag, err := q.Exec(ctx, `UPDATE work_schedules SET status = $4, version = $5, late_changes = $6, updated_at = $7, published_at = $8
		WHERE site = $1 AND from_date = $2::date AND to_date = $3::date AND version = $9`,
		snap.Site, snap.From, snap.To, snap.Status, snap.Version, snap.LateChanges, snap.UpdatedAt, publishedAt(snap.PublishedAt), expectedVersion)
	if err != nil {
		return fmt.Errorf("update work schedule %s: %w", scheduleName(snap), err)
	}
	if tag.RowsAffected() == 0 {
		return schedule.ErrConcurrentUpdate
	}
	return syncAssignments(ctx, q, snap)
}

// publishedAt is the column value of the instant of publication: NULL for a draft.
func publishedAt(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func scheduleName(snap schedule.Snapshot) string { return snap.Site + "/" + snap.From + "/" + snap.To }

// mapScheduleWrite turns the violations of a schedule or assignment write into the sentinels of the port.
func mapScheduleWrite(err error, snap schedule.Snapshot, verb string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.ConstraintName {
		case schedulePrimaryKey:
			return schedule.ErrScheduleExists
		case schedulePeriodExcl:
			return schedule.ErrScheduleOverlaps
		case assignmentDoubleBook:
			return schedule.ErrDoubleBooked
		}
	}
	return fmt.Errorf("%s work schedule %s: %w", verb, scheduleName(snap), err)
}

// lockAssociates takes, until the end of the transaction, a lock for every associate the save is about to book, in
// the order of the lock keys. An EXCLUDE constraint is checked after the row is in the index, so two transactions
// that insert overlapping rows of one associate at the same moment each see the other's uncommitted row and wait
// for it: the database breaks that tie with a deadlock and one of them dies with 40P01. Behind these locks the
// writers of an associate take turns, the second one finds the first's committed rows and is refused with the
// double booking, and because every writer takes its locks in the same total order (the keys themselves, so a hash
// collision cannot invert it) two writers never wait for each other in a circle.
func lockAssociates(ctx context.Context, q querier, associates []string) error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(k)
		FROM (SELECT DISTINCT hashtextextended('work_schedule_associate:' || a, 0) AS k FROM unnest($1::text[]) AS t(a) ORDER BY k) AS keys`, associates); err != nil {
		return fmt.Errorf("lock the associates of a work schedule: %w", err)
	}
	return nil
}

// syncAssignments brings the assignment rows of the schedule in line with the snapshot with two statements: it
// deletes every row the snapshot does not hold exactly as it is (an assignment that was removed, and one whose window
// or path changed, so no row is ever updated in place and a window that moves into the old window of another
// assignment of the associate is never refused for the order the rows were written in), then inserts the rows
// that are not there, in the byte order of the associate and the shift: every writer takes the rows it may wait
// for in the same order, so two writers never wait for each other. A statement that finds no change writes nothing.
func syncAssignments(ctx context.Context, q querier, snap schedule.Snapshot) error {
	n := len(snap.Assignments)
	associates, shifts, paths, days := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
	starts, ends := make([]time.Time, 0, n), make([]time.Time, 0, n)
	for _, a := range snap.Assignments {
		associates, shifts, paths, days = append(associates, a.AssociateId), append(shifts, a.ScheduledShiftId), append(paths, a.IntendedPath), append(days, a.Date)
		starts, ends = append(starts, a.ShiftStart), append(ends, a.ShiftEnd)
	}
	if n > 0 {
		if err := lockAssociates(ctx, q, associates); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM work_schedule_assignments a
		WHERE a.site = $1 AND a.from_date = $2::date AND a.to_date = $3::date
		AND NOT EXISTS (SELECT 1 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::timestamptz[]) AS n(associate_id, shift_id, path, day, start_at, end_at)
			WHERE n.associate_id = a.associate_id AND n.shift_id::uuid = a.scheduled_shift_id AND n.path = a.intended_path
			AND n.day::date = a.shift_date AND n.start_at = a.shift_start AND n.end_at = a.shift_end)`,
		snap.Site, snap.From, snap.To, associates, shifts, paths, days, starts, ends); err != nil {
		return mapScheduleWrite(err, snap, "replace the assignments of")
	}
	if n == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT $1, $2::date, $3::date, n.associate_id, n.shift_id::uuid, n.path, n.day::date, n.start_at, n.end_at
		FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::timestamptz[]) AS n(associate_id, shift_id, path, day, start_at, end_at)
		ORDER BY n.associate_id COLLATE "C", n.shift_id
		ON CONFLICT (site, from_date, to_date, associate_id, scheduled_shift_id) DO NOTHING`,
		snap.Site, snap.From, snap.To, associates, shifts, paths, days, starts, ends)
	return mapScheduleWrite(err, snap, "insert the assignments of")
}
