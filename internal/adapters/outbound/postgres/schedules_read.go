package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// scheduleColumns selects the schedule and ALL of its assignments, as one JSON array sorted by associate and shift
// in byte order, in ONE statement: a reader sees one snapshot of the row and its assignments. The days are text
// built by to_char, so the read does not depend on the session's DateStyle; the instants of the schedule are left
// to pgx and those of an assignment travel as RFC 3339 text in UTC with microseconds.
const scheduleColumns = `s.site, to_char(s.from_date, 'YYYY-MM-DD'), to_char(s.to_date, 'YYYY-MM-DD'), s.status, s.version, s.late_changes,
	s.opened_at, s.updated_at, s.published_at,
	COALESCE((SELECT jsonb_agg(jsonb_build_object('associate_id', a.associate_id, 'shift_id', a.scheduled_shift_id::text, 'path', a.intended_path,
			'day', to_char(a.shift_date, 'YYYY-MM-DD'), 'start', to_char(a.shift_start AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'end', to_char(a.shift_end AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')) ORDER BY a.associate_id, a.scheduled_shift_id::text)
		FROM work_schedule_assignments a WHERE a.site = s.site AND a.from_date = s.from_date AND a.to_date = s.to_date), '[]'::jsonb)`

// Get implements ports.ScheduleRepo: a plain read, no lock.
func (r *ScheduleRepo) Get(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	return r.read(ctx, key)
}

// GetForUpdate implements ports.ScheduleRepo: the schedule row is locked until the unit of work ends. The lock is
// taken by a statement of its own and the schedule is read by the next one: in one statement a writer that waited
// for the lock would read the schedule row as the winner left it and the assignment rows, which that statement
// does not lock, as they were when it began, and its save would drop what the winner added. A statement that
// starts after the lock is granted sees everything the winner committed.
func (r *ScheduleRepo) GetForUpdate(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	if !key.Site.Valid() {
		return nil, fmt.Errorf("%w: work schedule %s", ports.ErrNotFound, key)
	}
	var locked string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT site FROM work_schedules WHERE site = $1 AND from_date = $2::date AND to_date = $3::date FOR UPDATE`,
		key.Site.String(), key.From.String(), key.To.String()).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: work schedule %s", ports.ErrNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("lock work schedule %s: %w", key, err)
	}
	return r.read(ctx, key)
}

func (r *ScheduleRepo) read(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	if !key.Site.Valid() { // a site no row can hold (a NUL byte, invalid UTF-8) is a miss, not a database error
		return nil, fmt.Errorf("%w: work schedule %s", ports.ErrNotFound, key)
	}
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+scheduleColumns+` FROM work_schedules s
		WHERE s.site = $1 AND s.from_date = $2::date AND s.to_date = $3::date`, key.Site.String(), key.From.String(), key.To.String())
	snap, err := scanSchedule(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: work schedule %s", ports.ErrNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("read work schedule %s: %w", key, err)
	}
	sc, err := schedule.Restore(snap)
	if err != nil {
		return nil, fmt.Errorf("restore work schedule %s: %w", key, err)
	}
	return sc, nil
}

type assignmentJSON struct {
	AssociateID string `json:"associate_id"`
	ShiftID     string `json:"shift_id"`
	Path        string `json:"path"`
	Day         string `json:"day"`
	Start       string `json:"start"`
	End         string `json:"end"`
}

func scanSchedule(row pgx.Row) (schedule.Snapshot, error) {
	var (
		snap        schedule.Snapshot
		published   *time.Time
		assignments []byte
	)
	if err := row.Scan(&snap.Site, &snap.From, &snap.To, &snap.Status, &snap.Version, &snap.LateChanges, &snap.OpenedAt, &snap.UpdatedAt, &published, &assignments); err != nil {
		return schedule.Snapshot{}, err
	}
	snap.OpenedAt, snap.UpdatedAt = snap.OpenedAt.UTC(), snap.UpdatedAt.UTC()
	if published != nil {
		snap.PublishedAt = published.UTC()
	}
	var rows []assignmentJSON
	if err := json.Unmarshal(assignments, &rows); err != nil {
		return schedule.Snapshot{}, fmt.Errorf("decode the assignments: %w", err)
	}
	snap.Assignments = make([]schedule.AssignmentSnapshot, 0, len(rows))
	for _, a := range rows {
		start, err := time.Parse(time.RFC3339Nano, a.Start)
		if err != nil {
			return schedule.Snapshot{}, fmt.Errorf("decode the start of an assignment: %w", err)
		}
		end, err := time.Parse(time.RFC3339Nano, a.End)
		if err != nil {
			return schedule.Snapshot{}, fmt.Errorf("decode the end of an assignment: %w", err)
		}
		snap.Assignments = append(snap.Assignments, schedule.AssignmentSnapshot{
			AssociateId: a.AssociateID, ScheduledShiftId: a.ShiftID, IntendedPath: a.Path, Date: a.Day, ShiftStart: start.UTC(), ShiftEnd: end.UTC(),
		})
	}
	return snap, nil
}

// List implements ports.ScheduleRepo: at most f.Limit summaries ordered by site in byte order and then by first day,
// strictly after f.After. The comparison and the order name the "C" collation again, so the page boundary is a byte
// comparison whatever the column is declared as (the migration also pins it).
func (r *ScheduleRepo) List(ctx context.Context, f repository.ScheduleFilter) ([]repository.ScheduleSummary, error) {
	if f.Limit < 1 || (f.Status != "" && f.Status != schedule.StatusDraft && f.Status != schedule.StatusPublished) {
		return nil, repository.ErrInvalidScheduleFilter
	}
	afterSite, afterFrom := "", ""
	if f.After != nil {
		afterSite, afterFrom = f.After.Site.String(), f.After.From.String()
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT s.site, to_char(s.from_date, 'YYYY-MM-DD'), to_char(s.to_date, 'YYYY-MM-DD'), s.status, s.version,
			s.late_changes, (SELECT count(*) FROM work_schedule_assignments a WHERE a.site = s.site AND a.from_date = s.from_date AND a.to_date = s.to_date),
			s.opened_at, s.updated_at, s.published_at
		FROM work_schedules s
		WHERE ($1 = '' OR s.site = $1) AND ($2 = '' OR s.status = $2)
		AND ($3::text IS NULL OR (s.site COLLATE "C", s.from_date) > ($3::text COLLATE "C", $4::date))
		ORDER BY s.site COLLATE "C", s.from_date LIMIT $5`,
		f.Site.String(), string(f.Status), nullIf(f.After == nil, afterSite), nullIf(f.After == nil, afterFrom), f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list work schedules: %w", err)
	}
	defer rows.Close()
	out := make([]repository.ScheduleSummary, 0, min(f.Limit, 128))
	for rows.Next() {
		sum, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list work schedules: %w", err)
	}
	return out, nil
}

// nullIf is nil when skip, else the value: the keyset position of the first page is no position at all.
func nullIf(skip bool, v string) *string {
	if skip {
		return nil
	}
	return &v
}

func scanSummary(row pgx.Row) (repository.ScheduleSummary, error) {
	var (
		site, from, to, status string
		s                      repository.ScheduleSummary
		published              *time.Time
	)
	if err := row.Scan(&site, &from, &to, &status, &s.Version, &s.LateChanges, &s.AssignmentCount, &s.OpenedAt, &s.UpdatedAt, &published); err != nil {
		return repository.ScheduleSummary{}, fmt.Errorf("read work schedules: %w", err)
	}
	key, err := keyFrom(site, from, to)
	if err != nil {
		return repository.ScheduleSummary{}, err
	}
	s.Key, s.Status = key, schedule.Status(status)
	s.OpenedAt, s.UpdatedAt = s.OpenedAt.UTC(), s.UpdatedAt.UTC()
	if published != nil {
		s.PublishedAt = published.UTC()
	}
	return s, nil
}
