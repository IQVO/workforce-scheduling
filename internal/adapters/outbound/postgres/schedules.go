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

// Names of the constraints a refused write is told apart by (migration 0007).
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
