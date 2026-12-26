package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func associateTexts(associates []shared.AssociateId) []string {
	text := make([]string, 0, len(associates))
	for _, a := range associates {
		if a.Valid() { // an id the column cannot hold names nobody
			text = append(text, a.String())
		}
	}
	return text
}

// timeOffDecisionKey is the advisory key of the time off decisions: taken exclusively by an approval, shared by a publication.
const timeOffDecisionKey = `hashtextextended('work_schedule_timeoff_decision', 0)`

// LockForPublication implements ports.RosterFacts: the lock of the time off decisions in SHARED mode, until the end of the
// transaction. Publications hold it together (a publication of a roster of any size takes this one lock, where a lock for each
// associate of 5000 would fill the lock table of the cluster, 6400 slots shared by every service on the defaults), and an
// approval cannot hold it while one does.
func (r *RosterRepo) LockForPublication(ctx context.Context) error {
	if _, err := queryFor(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+timeOffDecisionKey+`)`); err != nil {
		return fmt.Errorf("lock the time off decisions for a publication: %w", err)
	}
	return nil
}

// LockForApproval implements ports.RosterFacts: the same lock EXCLUSIVELY. It waits for the publications in flight, and the
// publications that come after it wait for the approval to commit and then read the request it approved.
func (r *RosterRepo) LockForApproval(ctx context.Context) error {
	if _, err := queryFor(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock(`+timeOffDecisionKey+`)`); err != nil {
		return fmt.Errorf("lock the time off decisions for an approval: %w", err)
	}
	return nil
}

// LockAssociates implements ports.RosterFacts: it takes, until the end of the transaction, the advisory lock of each associate
// (the key the save of an assignment takes, migration 0007 and ADR 0013) in the order of the lock keys, in one statement. It
// is the lock that makes an approval of time off and an assignment of the same associate happen one way only: each takes it
// BEFORE it reads the facts, so the one that comes second waits for the first to commit and then reads what it wrote (a
// statement of READ COMMITTED sees every commit before it starts). One order of keys, taken in one statement, is a total
// order, so two writers never wait for each other in a circle, and a hash collision cannot invert it. A publication does not
// take it: its keys would be as many as the associates of the roster.
func (r *RosterRepo) LockAssociates(ctx context.Context, associates []shared.AssociateId) error {
	text := associateTexts(associates)
	if len(text) == 0 {
		return nil
	}
	if _, err := queryFor(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock(k)
		FROM (SELECT DISTINCT hashtextextended('work_schedule_associate:' || a, 0) AS k FROM unnest($1::text[]) AS a ORDER BY k) AS keys`, text); err != nil {
		return fmt.Errorf("lock the associates of a time off decision: %w", err)
	}
	return nil
}

// ApprovedTimeOff implements ports.RosterFacts: the windows of the APPROVED requests of the associates that overlap the span.
// The associates are joined in by a nested loop, one probe of the partial GiST index (associate, window) each; an associate
// named twice is probed once.
func (r *RosterRepo) ApprovedTimeOff(ctx context.Context, associates []shared.AssociateId, from, to time.Time) (map[shared.AssociateId][]schedule.Window, error) {
	out := map[shared.AssociateId][]schedule.Window{}
	text := associateTexts(associates)
	if len(text) == 0 || !to.After(from) {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT t.associate_id, t.window_start, t.window_end
		FROM (SELECT DISTINCT a FROM unnest($1::text[]) AS a) AS a(id)
		JOIN time_off_requests t ON t.associate_id = a.id AND t.state = 'APPROVED'
			AND tstzrange(t.window_start, t.window_end, '[)') && tstzrange($2, $3, '[)')
		ORDER BY t.associate_id COLLATE "C", t.window_start, t.id`, text, from, to)
	if err != nil {
		return nil, fmt.Errorf("read the approved time off of a roster: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			who        string
			start, end time.Time
		)
		if err := rows.Scan(&who, &start, &end); err != nil {
			return nil, fmt.Errorf("read the approved time off of a roster: %w", err)
		}
		id := shared.AssociateId(who)
		out[id] = append(out[id], schedule.Window{Start: start.UTC(), End: end.UTC()})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the approved time off of a roster: %w", err)
	}
	return out, nil
}

// PublishedAssignments implements ports.RosterFacts: the assignments of the associate in PUBLISHED schedules, whatever the
// site, whose shift window overlaps the window, the first limit in the order of the schedule and the shift, and how many there
// are in all. The overlap is read through the index of the exclusion constraint of the double booking.
func (r *RosterRepo) PublishedAssignments(ctx context.Context, associate shared.AssociateId, window timeoff.Window, limit int) ([]timeoff.AssignmentRef, int, error) {
	if !associate.Valid() || limit < 0 {
		return nil, 0, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT a.site, to_char(a.from_date, 'YYYY-MM-DD'), to_char(a.to_date, 'YYYY-MM-DD'), a.scheduled_shift_id::text, count(*) OVER ()
		FROM work_schedule_assignments a
		JOIN work_schedules s ON s.site = a.site AND s.from_date = a.from_date AND s.to_date = a.to_date AND s.status = 'PUBLISHED'
		WHERE a.associate_id = $1 AND tstzrange(a.shift_start, a.shift_end, '[)') && tstzrange($2, $3, '[)')
		ORDER BY a.site COLLATE "C", a.from_date, a.scheduled_shift_id LIMIT $4`, associate.String(), window.Start, window.End, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("read the published assignments of an associate: %w", err)
	}
	defer rows.Close()
	var (
		refs  []timeoff.AssignmentRef
		total int
	)
	for rows.Next() {
		var site, from, to, shift string
		if err := rows.Scan(&site, &from, &to, &shift, &total); err != nil {
			return nil, 0, fmt.Errorf("read the published assignments of an associate: %w", err)
		}
		key, err := keyFrom(site, from, to)
		if err != nil {
			return nil, 0, err
		}
		refs = append(refs, timeoff.AssignmentRef{Site: key.Site, From: key.From, To: key.To, ScheduledShiftId: shared.ScheduledShiftId(shift)})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read the published assignments of an associate: %w", err)
	}
	return refs, total, nil
}
