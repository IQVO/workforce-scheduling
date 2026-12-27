package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RosterRepo is the pgx-backed ports.RosterFacts: plain reads, no lock, of the shifts of the calendar and of the
// assignments of the schedules, inside the transaction of the caller when it runs in one.
type RosterRepo struct {
	pool *pgxpool.Pool
}

// NewRosterRepo constructs a RosterRepo over pool.
func NewRosterRepo(pool *pgxpool.Pool) *RosterRepo { return &RosterRepo{pool: pool} }

func keyFrom(site, from, to string) (schedule.ScheduleKey, error) {
	f, err := shared.ParseLocalDate(from)
	if err != nil {
		return schedule.ScheduleKey{}, fmt.Errorf("read a work schedule key: %w", err)
	}
	t, err := shared.ParseLocalDate(to)
	if err != nil {
		return schedule.ScheduleKey{}, fmt.Errorf("read a work schedule key: %w", err)
	}
	return schedule.ScheduleKey{Site: shared.SiteCode(site), From: f, To: t}, nil
}

// Shifts implements ports.RosterFacts.
func (r *RosterRepo) Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	return r.shifts(ctx, ids, "")
}

// ShareShift implements ports.FlexSchedules: the shift, with its row held in SHARE mode until the end of the transaction.
func (r *RosterRepo) ShareShift(ctx context.Context, id shared.ScheduledShiftId) (schedule.ShiftFact, bool, error) {
	facts, err := r.shifts(ctx, []shared.ScheduledShiftId{id}, " FOR SHARE")
	if err != nil {
		return schedule.ShiftFact{}, false, err
	}
	fact, ok := facts[id]
	return fact, ok, nil
}

func (r *RosterRepo) shifts(ctx context.Context, ids []shared.ScheduledShiftId, lock string) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	out := make(map[shared.ScheduledShiftId]schedule.ShiftFact, len(ids))
	text := make([]string, 0, len(ids))
	for _, id := range ids {
		if id.Valid() { // an id the uuid column cannot hold is a miss
			text = append(text, id.String())
		}
	}
	if len(text) == 0 {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT id::text, site, to_char(shift_date, 'YYYY-MM-DD'), start_at, end_at, status = 'CANCELLED'
		FROM scheduled_shifts WHERE id = ANY($1::uuid[])`+lock, text)
	if err != nil {
		return nil, fmt.Errorf("read the shifts of a roster: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, site, day string
			start, end    time.Time
			cancelled     bool
		)
		if err := rows.Scan(&id, &site, &day, &start, &end, &cancelled); err != nil {
			return nil, fmt.Errorf("read the shifts of a roster: %w", err)
		}
		date, err := shared.ParseLocalDate(day)
		if err != nil {
			return nil, fmt.Errorf("read the shifts of a roster: %w", err)
		}
		sid := shared.ScheduledShiftId(id)
		out[sid] = schedule.ShiftFact{Id: sid, Site: shared.SiteCode(site), Date: date, Window: schedule.Window{Start: start.UTC(), End: end.UTC()}, Cancelled: cancelled}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the shifts of a roster: %w", err)
	}
	return out, nil
}

// Bookings implements ports.RosterFacts.
func (r *RosterRepo) Bookings(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error) {
	out := map[shared.AssociateId][]schedule.Booking{}
	text := make([]string, 0, len(associates))
	for _, a := range associates {
		if a.Valid() {
			text = append(text, a.String())
		}
	}
	if len(text) == 0 {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT associate_id, scheduled_shift_id::text, to_char(shift_date, 'YYYY-MM-DD'), shift_start, shift_end
		FROM work_schedule_assignments
		WHERE associate_id = ANY($1::text[]) AND shift_date BETWEEN $2::date AND $3::date
		AND NOT (site = $4 AND from_date = $5::date AND to_date = $6::date)
		ORDER BY associate_id, shift_start, scheduled_shift_id`,
		text, from.String(), to.String(), except.Site.String(), except.From.String(), except.To.String())
	if err != nil {
		return nil, fmt.Errorf("read the bookings of a roster: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			who, shift, day string
			start, end      time.Time
		)
		if err := rows.Scan(&who, &shift, &day, &start, &end); err != nil {
			return nil, fmt.Errorf("read the bookings of a roster: %w", err)
		}
		date, err := shared.ParseLocalDate(day)
		if err != nil {
			return nil, fmt.Errorf("read the bookings of a roster: %w", err)
		}
		id := shared.AssociateId(who)
		out[id] = append(out[id], schedule.Booking{Shift: shared.ScheduledShiftId(shift), Date: date, Window: schedule.Window{Start: start.UTC(), End: end.UTC()}})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the bookings of a roster: %w", err)
	}
	return out, nil
}

// CancelledAssignments implements ports.RosterFacts.
func (r *RosterRepo) CancelledAssignments(ctx context.Context, keys []schedule.ScheduleKey) (map[schedule.ScheduleKey]int, error) {
	out := map[schedule.ScheduleKey]int{}
	sites, froms, tos := make([]string, 0, len(keys)), make([]string, 0, len(keys)), make([]string, 0, len(keys))
	for _, k := range keys {
		if k.Site.Valid() {
			sites, froms, tos = append(sites, k.Site.String()), append(froms, k.From.String()), append(tos, k.To.String())
		}
	}
	if len(sites) == 0 {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT a.site, to_char(a.from_date, 'YYYY-MM-DD'), to_char(a.to_date, 'YYYY-MM-DD'), count(*)
		FROM work_schedule_assignments a
		JOIN unnest($1::text[], $2::text[], $3::text[]) AS k(site, from_date, to_date)
			ON a.site = k.site AND a.from_date = k.from_date::date AND a.to_date = k.to_date::date
		JOIN scheduled_shifts s ON s.id = a.scheduled_shift_id AND s.status = 'CANCELLED'
		GROUP BY a.site, a.from_date, a.to_date`, sites, froms, tos)
	if err != nil {
		return nil, fmt.Errorf("count the cancelled assignments of the schedules: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var site, from, to string
		var n int
		if err := rows.Scan(&site, &from, &to, &n); err != nil {
			return nil, fmt.Errorf("count the cancelled assignments of the schedules: %w", err)
		}
		key, err := keyFrom(site, from, to)
		if err != nil {
			return nil, err
		}
		out[key] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count the cancelled assignments of the schedules: %w", err)
	}
	return out, nil
}

// ScheduleCovering implements ports.FlexSchedules: the key of the schedule of the site whose period holds the day, read through the
// index of the exclusion constraint of the periods (no two schedules of a site share a day, so there is at most one).
func (r *RosterRepo) ScheduleCovering(ctx context.Context, site shared.SiteCode, day shared.LocalDate) (schedule.ScheduleKey, bool, error) {
	if !site.Valid() || !day.Valid() {
		return schedule.ScheduleKey{}, false, nil
	}
	var from, to string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT to_char(from_date, 'YYYY-MM-DD'), to_char(to_date, 'YYYY-MM-DD') FROM work_schedules
		WHERE site = $1 AND daterange(from_date, to_date, '[]') @> $2::date`, site.String(), day.String()).Scan(&from, &to)
	if errors.Is(err, pgx.ErrNoRows) {
		return schedule.ScheduleKey{}, false, nil
	}
	if err != nil {
		return schedule.ScheduleKey{}, false, fmt.Errorf("find the schedule of a shift: %w", err)
	}
	key, err := keyFrom(site.String(), from, to)
	return key, err == nil, err
}
