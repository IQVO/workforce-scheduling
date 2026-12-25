package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AdherenceStore is the pgx-backed ports.AdherenceStore over schedule_adherence and attendance_records (migration 0009).
//
// Concurrency. Every cause of a recompute (a publication, an amendment, a fact, the sweeper) takes its locks in ONE
// order and never waits for a lock it holds an earlier one of: the schedule rows first (the use cases of the roster hold
// theirs with GetForUpdate; a fact takes the schedules around its instant FOR SHARE, which waits for a publication in
// flight and keeps one from starting meanwhile), then the adherence rows FOR UPDATE in the byte order of their keys.
// The sweeper takes one adherence row only, with SKIP LOCKED. The statements that read the facts run AFTER the locks:
// each is its own snapshot under READ COMMITTED, so they see what the writers that held the locks committed.
type AdherenceStore struct {
	pool *pgxpool.Pool
}

// NewAdherenceStore constructs an AdherenceStore over pool.
func NewAdherenceStore(pool *pgxpool.Pool) *AdherenceStore { return &AdherenceStore{pool: pool} }

// adherenceColumns is a row as the statements below return it; the alias a is the table.
const adherenceColumns = `a.scheduled_shift_id::text, a.associate_id, a.site, to_char(a.from_date, 'YYYY-MM-DD'), to_char(a.to_date, 'YYYY-MM-DD'),
	to_char(a.shift_date, 'YYYY-MM-DD'), a.scheduled_start, a.scheduled_end, a.status, a.started_at, a.ended_at, a.minutes_late, a.minutes_early,
	a.evaluated_at, a.version, a.last_missed_announced`

func scanAdherence(row pgx.Row, extra ...any) (adherence.Row, error) {
	var r adherence.Row
	var shift, who, site, from, to, day, status string
	var last *string
	dest := append([]any{&shift, &who, &site, &from, &to, &day, &r.Start, &r.End, &status, &r.StartedAt, &r.EndedAt, &r.MinutesLate, &r.MinutesEarly, &r.EvaluatedAt, &r.Version, &last}, extra...)
	if err := row.Scan(dest...); err != nil {
		return adherence.Row{}, fmt.Errorf("read an adherence row: %w", err)
	}
	var err error
	if r.From, err = shared.ParseLocalDate(from); err != nil {
		return adherence.Row{}, fmt.Errorf("read an adherence row: %w", err)
	}
	if r.To, err = shared.ParseLocalDate(to); err != nil {
		return adherence.Row{}, fmt.Errorf("read an adherence row: %w", err)
	}
	if r.Day, err = shared.ParseLocalDate(day); err != nil {
		return adherence.Row{}, fmt.Errorf("read an adherence row: %w", err)
	}
	r.Key = adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: shared.AssociateId(who)}
	r.Site, r.Status = shared.SiteCode(site), adherence.Status(status)
	r.Start, r.End, r.EvaluatedAt = r.Start.UTC(), r.End.UTC(), r.EvaluatedAt.UTC()
	r.StartedAt, r.EndedAt = utcPtr(r.StartedAt), utcPtr(r.EndedAt)
	if last != nil {
		r.LastMissed = adherence.Status(*last)
	}
	return r, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func queryAdherence(ctx context.Context, q querier, sql string, args ...any) ([]adherence.Row, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []adherence.Row
	for rows.Next() {
		r, err := scanAdherence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, classifyStoreError(rows.Err())
}

// lockScheduleRows holds the stored rows of a schedule until the end of the transaction, in the byte order of their keys
// (the sort sits below the lock), and returns them.
const lockScheduleRows = `SELECT ` + adherenceColumns + ` FROM schedule_adherence a
WHERE a.site = $1 AND a.from_date = $2::date AND a.to_date = $3::date ORDER BY a.scheduled_shift_id, a.associate_id FOR UPDATE`

// scheduleAssignments reads the assignments of a schedule with the window of each shift and whether the calendar
// cancelled it, and the status of the schedule itself.
const scheduleAssignments = `SELECT a.associate_id, a.scheduled_shift_id::text, to_char(a.shift_date, 'YYYY-MM-DD'), a.shift_start, a.shift_end,
	COALESCE(sh.status = 'CANCELLED', false)
FROM work_schedule_assignments a JOIN work_schedules s ON s.site = a.site AND s.from_date = a.from_date AND s.to_date = a.to_date
LEFT JOIN scheduled_shifts sh ON sh.id = a.scheduled_shift_id
WHERE a.site = $1 AND a.from_date = $2::date AND a.to_date = $3::date AND s.status = 'PUBLISHED' ORDER BY a.scheduled_shift_id, a.associate_id`

// LoadSchedule implements ports.AdherenceStore.
func (s *AdherenceStore) LoadSchedule(ctx context.Context, key schedule.ScheduleKey) (adherence.Scope, error) {
	q := queryFor(ctx, s.pool)
	args := []any{key.Site.String(), key.From.String(), key.To.String()}
	var published bool
	err := q.QueryRow(ctx, `SELECT status = 'PUBLISHED' FROM work_schedules WHERE site = $1 AND from_date = $2::date AND to_date = $3::date`, args...).Scan(&published)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !published) {
		return adherence.Scope{}, nil
	}
	if err != nil {
		return adherence.Scope{}, classifyStoreError(err)
	}
	var sc adherence.Scope
	if sc.Assignments, err = s.assignments(ctx, q, scheduleAssignments, key, args...); err != nil {
		return adherence.Scope{}, err
	}
	// the rows are locked after the assignments are read and before the facts are: the schedule row is the caller's
	if sc.Stored, err = queryAdherence(ctx, q, lockScheduleRows, args...); err != nil {
		return adherence.Scope{}, err
	}
	who, from, to := map[string]bool{}, time.Time{}, time.Time{}
	span := func(k adherence.Key, start, end time.Time) {
		who[k.Associate.String()] = true
		if from.IsZero() || start.Before(from) {
			from = start
		}
		if end.After(to) {
			to = end
		}
	}
	for _, a := range sc.Assignments {
		span(a.Key, a.Start, a.End)
	}
	for _, r := range sc.Stored {
		span(r.Key, r.Start, r.End)
	}
	if len(who) == 0 {
		return sc, nil
	}
	ids := make([]string, 0, len(who))
	for w := range who {
		ids = append(ids, w)
	}
	sc.Events, err = s.events(ctx, q, key.Site, ids, from.Add(-adherence.StartLead()), to.Add(adherence.MaxPairSpan()))
	return sc, err
}

func (s *AdherenceStore) assignments(ctx context.Context, q querier, sql string, key schedule.ScheduleKey, args ...any) ([]adherence.Assignment, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []adherence.Assignment
	for rows.Next() {
		var a adherence.Assignment
		var who, shift, day string
		if err := rows.Scan(&who, &shift, &day, &a.Start, &a.End, &a.ShiftCancel); err != nil {
			return nil, fmt.Errorf("read an assignment: %w", err)
		}
		if a.Day, err = shared.ParseLocalDate(day); err != nil {
			return nil, fmt.Errorf("read an assignment: %w", err)
		}
		a.Key = adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: shared.AssociateId(who)}
		a.Site, a.From, a.To, a.Start, a.End = key.Site, key.From, key.To, a.Start.UTC(), a.End.UTC()
		out = append(out, a)
	}
	return out, classifyStoreError(rows.Err())
}

// events reads the facts of the associates at the site from lo to hi, both ends inclusive.
func (s *AdherenceStore) events(ctx context.Context, q querier, site shared.SiteCode, who []string, lo, hi time.Time) ([]adherence.Attendance, error) {
	rows, err := q.Query(ctx, `SELECT event_id, associate_id, kind, occurred_at FROM attendance_records
		WHERE site = $1 AND associate_id = ANY($2::text[]) AND occurred_at >= $3 AND occurred_at <= $4`, site.String(), who, lo, hi)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []adherence.Attendance
	for rows.Next() {
		var a adherence.Attendance
		var id, who, kind string
		if err := rows.Scan(&id, &who, &kind, &a.At); err != nil {
			return nil, fmt.Errorf("read an attendance fact: %w", err)
		}
		a.ID, a.Associate, a.Kind, a.At = id, shared.AssociateId(who), adherence.Kind(kind), a.At.UTC()
		out = append(out, a)
	}
	return out, classifyStoreError(rows.Err())
}

// lockSchedulesAround takes the schedules of the site whose period reaches the days around the instant FOR SHARE, in
// key order. A schedule is at most 42 days long, which bounds the range the primary key is read over.
const lockSchedulesAround = `SELECT 1 FROM work_schedules WHERE site = $1 AND from_date >= $2::date AND from_date <= $3::date AND to_date >= $4::date
ORDER BY from_date, to_date FOR SHARE`

// associateWindows reads the assignments of the associate at the site in published schedules whose window overlaps the
// span, from the exclusion index of the associate's windows.
const associateWindows = `SELECT a.associate_id, a.scheduled_shift_id::text, to_char(a.shift_date, 'YYYY-MM-DD'), a.shift_start, a.shift_end,
	COALESCE(sh.status = 'CANCELLED', false), to_char(a.from_date, 'YYYY-MM-DD'), to_char(a.to_date, 'YYYY-MM-DD')
FROM work_schedule_assignments a JOIN work_schedules s ON s.site = a.site AND s.from_date = a.from_date AND s.to_date = a.to_date
LEFT JOIN scheduled_shifts sh ON sh.id = a.scheduled_shift_id
WHERE a.associate_id = $1 AND a.site = $2 AND s.status = 'PUBLISHED' AND tstzrange(a.shift_start, a.shift_end, '[)') && tstzrange($3, $4, '[)')`

const lockAssociateRows = `SELECT ` + adherenceColumns + ` FROM schedule_adherence a
WHERE a.associate_id = $1 AND a.site = $2 AND a.scheduled_start < $4 AND a.scheduled_end > $3 ORDER BY a.scheduled_shift_id, a.associate_id FOR UPDATE`

// LoadAssociate implements ports.AdherenceStore.
func (s *AdherenceStore) LoadAssociate(ctx context.Context, site shared.SiteCode, who shared.AssociateId, at time.Time) (adherence.Scope, error) {
	q := queryFor(ctx, s.pool)
	lo, hi := at.Add(-adherence.Horizon()), at.Add(adherence.Horizon())
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	// a schedule is at most 42 days long: one that reaches the days around the instant starts no earlier than 42 days before them
	if _, err := q.Exec(ctx, lockSchedulesAround, site.String(), day(lo.AddDate(0, 0, -43)), day(hi.AddDate(0, 0, 1)), day(lo.AddDate(0, 0, -1))); err != nil {
		return adherence.Scope{}, classifyStoreError(err)
	}
	var sc adherence.Scope
	rows, err := q.Query(ctx, associateWindows, who.String(), site.String(), lo, hi)
	if err != nil {
		return sc, classifyStoreError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a adherence.Assignment
		var id, shift, day, from, to string
		if err := rows.Scan(&id, &shift, &day, &a.Start, &a.End, &a.ShiftCancel, &from, &to); err != nil {
			return sc, fmt.Errorf("read an assignment: %w", err)
		}
		a.Key, a.Site, a.Start, a.End = adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: shared.AssociateId(id)}, site, a.Start.UTC(), a.End.UTC()
		if a.Day, err = shared.ParseLocalDate(day); err != nil {
			return sc, err
		}
		if a.From, err = shared.ParseLocalDate(from); err != nil {
			return sc, err
		}
		if a.To, err = shared.ParseLocalDate(to); err != nil {
			return sc, err
		}
		sc.Assignments = append(sc.Assignments, a)
	}
	if err := rows.Err(); err != nil {
		return sc, classifyStoreError(err)
	}
	rows.Close()
	if sc.Stored, err = queryAdherence(ctx, q, lockAssociateRows, who.String(), site.String(), lo, hi); err != nil {
		return adherence.Scope{}, err
	}
	sc.Events, err = s.events(ctx, q, site, []string{who.String()}, lo, hi)
	return sc, err
}
