package schedule_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

func TestSnapshotRestoreRoundTripsADraftAndAPublishedSchedule(t *testing.T) {
	w := newWorld(t)
	a, b := w.person("b1"), w.person("A1")
	w.qualify(b, "PICK", "2026-01-01", "")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	draft := w.open()
	must(t, draft.Assign(schedule.Assignment{Associate: b, Shift: sh, IntendedPath: "PICK"}, w.facts, t0.Add(time.Hour)))
	must(t, draft.Assign(put(a, sh), w.facts, t0.Add(2*time.Hour)))
	pub := w.published(put(a, sh))
	must(t, pub.Assign(put(b, w.shift("2026-12-22", "08:00", "16:00")), w.facts, t0.Add(3*time.Hour)))
	for name, s := range map[string]*schedule.WorkSchedule{"draft": draft, "published": pub} {
		t.Run(name, func(t *testing.T) {
			snap := s.Snapshot()
			if snap.Assignments[0].AssociateId != "A1" && name == "draft" {
				t.Fatalf("not sorted: %+v", snap.Assignments)
			}
			back, err := schedule.Restore(snap)
			must(t, err)
			if !reflect.DeepEqual(snap, back.Snapshot()) || len(back.PullEvents()) != 0 {
				t.Fatalf("round trip: %+v vs %+v", snap, back.Snapshot())
			}
			if back.Key() != s.Key() || back.Version() != s.Version() || back.Status() != s.Status() || back.LateChanges() != s.LateChanges() {
				t.Fatal("accessors differ")
			}
		})
	}
	if snap := pub.Snapshot(); snap.Status != "PUBLISHED" || snap.PublishedAt.IsZero() || snap.LateChanges != 1 {
		t.Fatalf("published snapshot: %+v", snap)
	}
}

func TestRestoreRefusesCorruptState(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	draft := w.open()
	must(t, draft.Assign(put(a, sh), w.facts, t0))
	pub := w.published(put(a, sh))
	good, pubGood := draft.Snapshot(), pub.Snapshot()
	asg := func(f func(*schedule.AssignmentSnapshot)) schedule.Snapshot {
		s := good
		s.Assignments = append([]schedule.AssignmentSnapshot(nil), good.Assignments...)
		f(&s.Assignments[0])
		return s
	}
	with := func(base schedule.Snapshot, f func(*schedule.Snapshot)) schedule.Snapshot { f(&base); return base }
	dup := with(good, func(s *schedule.Snapshot) { s.Assignments = append(s.Assignments, s.Assignments[0]) })
	tooMany := with(good, func(s *schedule.Snapshot) {
		s.Assignments = make([]schedule.AssignmentSnapshot, schedule.MaxAssignments+1)
		for i := range s.Assignments {
			s.Assignments[i] = good.Assignments[0]
			s.Assignments[i].AssociateId = "A" + time.Duration(i).String()
		}
	})
	for name, snap := range map[string]schedule.Snapshot{
		"bad site":                      with(good, func(s *schedule.Snapshot) { s.Site = " WH1" }),
		"bad from":                      with(good, func(s *schedule.Snapshot) { s.From = "2026-13-01" }),
		"bad to":                        with(good, func(s *schedule.Snapshot) { s.To = "x" }),
		"to before from":                with(good, func(s *schedule.Snapshot) { s.To = "2026-12-20" }),
		"a 43 day period":               with(good, func(s *schedule.Snapshot) { s.To = "2027-02-01" }),
		"unknown status":                with(good, func(s *schedule.Snapshot) { s.Status = "OPEN" }),
		"version zero":                  with(good, func(s *schedule.Snapshot) { s.Version = 0 }),
		"late changes in a draft":       with(good, func(s *schedule.Snapshot) { s.LateChanges = 1 }),
		"negative late changes":         with(pubGood, func(s *schedule.Snapshot) { s.LateChanges = -1 }),
		"a draft with a publication":    with(good, func(s *schedule.Snapshot) { s.PublishedAt = t0 }),
		"published with no time":        with(pubGood, func(s *schedule.Snapshot) { s.PublishedAt = time.Time{} }),
		"published at version one":      with(pubGood, func(s *schedule.Snapshot) { s.Version = 1 }),
		"published before opened":       with(pubGood, func(s *schedule.Snapshot) { s.PublishedAt = s.OpenedAt.Add(-time.Second) }),
		"published after last change":   with(pubGood, func(s *schedule.Snapshot) { s.PublishedAt = s.UpdatedAt.Add(time.Second) }),
		"never opened":                  with(good, func(s *schedule.Snapshot) { s.OpenedAt = time.Time{} }),
		"updated before opened":         with(good, func(s *schedule.Snapshot) { s.UpdatedAt = s.OpenedAt.Add(-time.Second) }),
		"bad associate":                 asg(func(a *schedule.AssignmentSnapshot) { a.AssociateId = "" }),
		"bad shift id":                  asg(func(a *schedule.AssignmentSnapshot) { a.ScheduledShiftId = "x" }),
		"bad path":                      asg(func(a *schedule.AssignmentSnapshot) { a.IntendedPath = " P" }),
		"bad date":                      asg(func(a *schedule.AssignmentSnapshot) { a.Date = "2026-02-30" }),
		"date before the period":        asg(func(a *schedule.AssignmentSnapshot) { a.Date = "2026-12-20" }),
		"date after the period":         asg(func(a *schedule.AssignmentSnapshot) { a.Date = "2027-01-18" }),
		"window with no start":          asg(func(a *schedule.AssignmentSnapshot) { a.ShiftStart = time.Time{} }),
		"window that ends at its start": asg(func(a *schedule.AssignmentSnapshot) { a.ShiftEnd = a.ShiftStart }),
		"the same assignment twice":     dup,
		"too many assignments":          tooMany,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := schedule.Restore(snap)
			if got != nil || !errors.Is(err, schedule.ErrInvalidSnapshot) {
				t.Fatalf("Restore = %v, %v", got, err)
			}
		})
	}
	full := with(good, func(s *schedule.Snapshot) {
		s.Assignments = make([]schedule.AssignmentSnapshot, schedule.MaxAssignments)
		for i := range s.Assignments {
			s.Assignments[i] = good.Assignments[0]
			s.Assignments[i].AssociateId = "A" + time.Duration(i).String()
		}
	})
	if _, err := schedule.Restore(full); err != nil {
		t.Fatalf("a snapshot of exactly 5000 assignments is refused: %v", err)
	}
	if _, err := schedule.Restore(pubGood); err != nil {
		t.Fatalf("the published snapshot does not restore: %v", err)
	}
	last := with(good, func(s *schedule.Snapshot) {
		s.Assignments[0].Date = "2027-01-17"
		s.Assignments[0].ShiftStart = s.Assignments[0].ShiftStart.AddDate(0, 0, 27)
		s.Assignments[0].ShiftEnd = s.Assignments[0].ShiftEnd.AddDate(0, 0, 27)
	})
	if _, err := schedule.Restore(last); err != nil {
		t.Fatalf("a shift on the last day: %v", err)
	}
}
