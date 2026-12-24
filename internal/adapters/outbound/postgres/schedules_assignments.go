package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// assignmentColumns is the snapshot's assignments as one array per column, the shape the statements unnest.
type assignmentColumns struct {
	associates, shifts, paths, days []string
	starts, ends                    []time.Time
}

func columnsOf(snap schedule.Snapshot) assignmentColumns {
	n := len(snap.Assignments)
	c := assignmentColumns{
		associates: make([]string, 0, n), shifts: make([]string, 0, n), paths: make([]string, 0, n), days: make([]string, 0, n),
		starts: make([]time.Time, 0, n), ends: make([]time.Time, 0, n),
	}
	for _, a := range snap.Assignments {
		c.associates, c.shifts, c.paths, c.days = append(c.associates, a.AssociateId), append(c.shifts, a.ScheduledShiftId), append(c.paths, a.IntendedPath), append(c.days, a.Date)
		c.starts, c.ends = append(c.starts, a.ShiftStart), append(c.ends, a.ShiftEnd)
	}
	return c
}

// lockAssociatesOfNewRows takes, until the end of the transaction, a lock for every associate of a row the save is
// about to write (a row of the snapshot that is not stored exactly as it is), in the order of the lock keys, in one
// statement. An EXCLUDE constraint is checked after the row is in the index, so two transactions that insert
// overlapping rows of one associate at the same moment each see the other's uncommitted row and wait for it: the
// database breaks that tie with a deadlock and one of them dies with 40P01. Behind these locks the writers of an
// associate take turns, the second one finds the first's committed rows and is refused with the double booking, and
// because every writer takes its locks in the same total order (the keys themselves, so a hash collision cannot
// invert it) two writers never wait for each other in a circle.
//
// Only the rows that will be written take locks: a row that is already stored cannot conflict with anything new, and a
// lock per associate of the whole roster would hold thousands of slots of the lock table, which every service of the
// cluster shares, for the length of a transaction that adds one assignment.
func lockAssociatesOfNewRows(ctx context.Context, q querier, snap schedule.Snapshot, c assignmentColumns) error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(k)
		FROM (SELECT DISTINCT hashtextextended('work_schedule_associate:' || n.associate_id, 0) AS k
			FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::timestamptz[]) AS n(associate_id, shift_id, path, day, start_at, end_at)
			WHERE NOT EXISTS (SELECT 1 FROM work_schedule_assignments a
				WHERE a.site = $1 AND a.from_date = $2::date AND a.to_date = $3::date
				AND a.associate_id = n.associate_id AND a.scheduled_shift_id = n.shift_id::uuid AND a.intended_path = n.path
				AND a.shift_date = n.day::date AND a.shift_start = n.start_at AND a.shift_end = n.end_at)
			ORDER BY k) AS keys`,
		snap.Site, snap.From, snap.To, c.associates, c.shifts, c.paths, c.days, c.starts, c.ends); err != nil {
		return fmt.Errorf("lock the associates of a work schedule: %w", err)
	}
	return nil
}

// syncAssignments brings the assignment rows of the schedule in line with the snapshot with three statements: it
// locks the associates of the rows to be written, removes every row the snapshot does not hold exactly as it is (an
// assignment that was removed, and one whose window or path changed, so no row is ever updated in place and a window
// that moves into the old window of another assignment of the associate is never refused for the order the rows were
// written in), then inserts the rows that are not there, in the byte order of the associate and the shift: every
// writer takes the rows it may wait for in the same order, so two writers never wait for each other. A statement that
// finds no change writes nothing.
func syncAssignments(ctx context.Context, q querier, snap schedule.Snapshot) error {
	c := columnsOf(snap)
	if len(c.associates) > 0 {
		if err := lockAssociatesOfNewRows(ctx, q, snap, c); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM work_schedule_assignments a
		WHERE a.site = $1 AND a.from_date = $2::date AND a.to_date = $3::date
		AND NOT EXISTS (SELECT 1 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::timestamptz[]) AS n(associate_id, shift_id, path, day, start_at, end_at)
			WHERE n.associate_id = a.associate_id AND n.shift_id::uuid = a.scheduled_shift_id AND n.path = a.intended_path
			AND n.day::date = a.shift_date AND n.start_at = a.shift_start AND n.end_at = a.shift_end)`,
		snap.Site, snap.From, snap.To, c.associates, c.shifts, c.paths, c.days, c.starts, c.ends); err != nil {
		return mapScheduleWrite(err, snap, "replace the assignments of")
	}
	if len(c.associates) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT $1, $2::date, $3::date, n.associate_id, n.shift_id::uuid, n.path, n.day::date, n.start_at, n.end_at
		FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::timestamptz[]) AS n(associate_id, shift_id, path, day, start_at, end_at)
		ORDER BY n.associate_id COLLATE "C", n.shift_id
		ON CONFLICT (site, from_date, to_date, associate_id, scheduled_shift_id) DO NOTHING`,
		snap.Site, snap.From, snap.To, c.associates, c.shifts, c.paths, c.days, c.starts, c.ends)
	return mapScheduleWrite(err, snap, "insert the assignments of")
}
