package timeoff_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func TestSnapshotRoundTrip(t *testing.T) {
	for _, s := range []timeoff.State{timeoff.StateRequested, timeoff.StateApproved, timeoff.StateDeclined, timeoff.StateCancelled} {
		r := inState(t, s)
		back, err := timeoff.Restore(r.Snapshot())
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if !reflect.DeepEqual(back.Snapshot(), r.Snapshot()) || len(back.PullEvents()) != 0 {
			t.Fatalf("%s: restored %+v, want %+v", s, back.Snapshot(), r.Snapshot())
		}
	}
	// A request that was approved and then cancelled keeps both stamps.
	r := inState(t, timeoff.StateApproved)
	if err := r.Cancel(t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	back, err := timeoff.Restore(r.Snapshot())
	if err != nil || back.Version() != 3 || back.ApprovedAt().IsZero() || back.CancelledAt().IsZero() {
		t.Fatalf("restored %+v, %v", back, err)
	}
	// An instant the database returns in another zone is the same instant in UTC.
	snap := r.Snapshot()
	snap.WindowStart = snap.WindowStart.In(time.FixedZone("x", 7200))
	snap.WindowEnd = snap.WindowEnd.In(time.FixedZone("x", 7200))
	if back, err = timeoff.Restore(snap); err != nil || back.Window() != r.Window() {
		t.Fatalf("restore with offsets: %v", err)
	}
}

func TestRestoreRefusesEveryCombinationTheCodeNeverWrites(t *testing.T) {
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	base := func(state string, version int64) timeoff.Snapshot {
		return timeoff.Snapshot{
			Id: string(id1), Site: "WH1", AssociateId: "assoc-1", WindowStart: week(t).Start, WindowEnd: week(t).End,
			Reason: "ANNUAL_LEAVE", State: state, Version: version, RequestedAt: t0, UpdatedAt: t0,
		}
	}
	with := func(s timeoff.Snapshot, f func(*timeoff.Snapshot)) timeoff.Snapshot { f(&s); return s }
	approved := with(base("APPROVED", 2), func(s *timeoff.Snapshot) { s.ApprovedAt, s.UpdatedAt = at(1), at(1) })
	tests := []struct {
		name string
		snap timeoff.Snapshot
		ok   bool
	}{
		{"requested", base("REQUESTED", 1), true},
		{"approved", approved, true},
		{"declined", with(base("DECLINED", 2), func(s *timeoff.Snapshot) { s.DeclinedAt, s.UpdatedAt = at(1), at(1) }), true},
		{"cancelled before a decision", with(base("CANCELLED", 2), func(s *timeoff.Snapshot) { s.CancelledAt, s.UpdatedAt = at(1), at(1) }), true},
		{"cancelled after an approval", with(approved, func(s *timeoff.Snapshot) {
			s.State, s.Version, s.CancelledAt, s.UpdatedAt = "CANCELLED", 3, at(2), at(2)
		}), true},

		{"a state that is not one", with(base("PENDING", 1), func(*timeoff.Snapshot) {}), false},
		{"requested with an approval stamp", with(base("REQUESTED", 2), func(s *timeoff.Snapshot) { s.ApprovedAt, s.UpdatedAt = at(1), at(1) }), false},
		{"requested with a version of a decided one", base("REQUESTED", 2), false},
		{"approved without its stamp", with(base("APPROVED", 2), func(s *timeoff.Snapshot) { s.UpdatedAt = at(1) }), false},
		{"approved with a cancellation stamp", with(approved, func(s *timeoff.Snapshot) { s.CancelledAt, s.Version, s.UpdatedAt = at(2), 3, at(2) }), false},
		{"approved with a decline stamp", with(approved, func(s *timeoff.Snapshot) { s.DeclinedAt, s.Version, s.UpdatedAt = at(2), 3, at(2) }), false},
		{"declined without its stamp", with(base("DECLINED", 2), func(s *timeoff.Snapshot) { s.UpdatedAt = at(1) }), false},
		{"declined with an approval stamp", with(base("DECLINED", 3), func(s *timeoff.Snapshot) { s.DeclinedAt, s.ApprovedAt, s.UpdatedAt = at(2), at(1), at(2) }), false},
		{"declined with a cancellation stamp", with(base("DECLINED", 3), func(s *timeoff.Snapshot) { s.DeclinedAt, s.CancelledAt, s.UpdatedAt = at(1), at(2), at(2) }), false},
		{"cancelled without its stamp", with(base("CANCELLED", 2), func(s *timeoff.Snapshot) { s.UpdatedAt = at(1) }), false},
		{"cancelled after a decline", with(base("CANCELLED", 3), func(s *timeoff.Snapshot) { s.DeclinedAt, s.CancelledAt, s.UpdatedAt = at(1), at(2), at(2) }), false},
		{"the version is not one plus the decisions", with(approved, func(s *timeoff.Snapshot) { s.Version = 3 }), false},
		{"version 0", with(base("REQUESTED", 0), func(*timeoff.Snapshot) {}), false},
		{"an approval before the request", with(approved, func(s *timeoff.Snapshot) { s.ApprovedAt, s.UpdatedAt = at(-1), at(-1) }), false},
		{"a cancellation before the approval", with(approved, func(s *timeoff.Snapshot) {
			s.State, s.Version, s.CancelledAt, s.UpdatedAt = "CANCELLED", 3, at(0), at(0)
		}), false},
		{"an update time that is not the last stamp", with(approved, func(s *timeoff.Snapshot) { s.UpdatedAt = at(5) }), false},
		{"an update time before the last stamp", with(approved, func(s *timeoff.Snapshot) { s.UpdatedAt = at(0) }), false},
		{"no request time", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.RequestedAt, s.UpdatedAt = time.Time{}, time.Time{} }), false},
		{"a bad id", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.Id = "x" }), false},
		{"a bad site", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.Site = "" }), false},
		{"a bad associate", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.AssociateId = " a" }), false},
		{"a bad reason", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.Reason = "SICK" }), false},
		{"an empty window", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) { s.WindowEnd = s.WindowStart }), false},
		{"a window over the bound", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) {
			s.WindowEnd = s.WindowStart.Add(time.Duration(timeoff.MaxElapsedMinutes+1) * time.Minute)
		}), false},
		{"a window at the bound", with(base("REQUESTED", 1), func(s *timeoff.Snapshot) {
			s.WindowEnd = s.WindowStart.Add(time.Duration(timeoff.MaxElapsedMinutes) * time.Minute)
		}), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := timeoff.Restore(tc.snap)
			if tc.ok != (err == nil) || (err != nil && !errors.Is(err, timeoff.ErrInvalidSnapshot)) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}
