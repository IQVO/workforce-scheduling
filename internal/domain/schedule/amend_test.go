package schedule_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// amendAt is the moment of the amendments of these tests, the notice of the policy is 7 days.
var amendAt = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func scheduled(t *testing.T, evs []schedule.Event) schedule.AssociateScheduled {
	t.Helper()
	if len(evs) != 1 {
		t.Fatalf("events = %v", evs)
	}
	ev, ok := evs[0].(schedule.AssociateScheduled)
	if !ok {
		t.Fatalf("event = %T", evs[0])
	}
	return ev
}

func TestAnAssignmentAfterThePublicationIsAnAmendmentThatAnnouncesItself(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	w.qualify(a, "PICK", "2026-01-01", "")
	s := w.published()
	sh := w.shift("2027-01-12", "08:00", "16:00") // three weeks away
	must(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "PICK"}, w.facts, amendAt))
	ev := scheduled(t, s.PullEvents())
	if ev.Version != 3 || s.Version() != 3 || ev.Late || s.LateChanges() != 0 || ev.IntendedPath != "PICK" || ev.AssociateId != a || ev.ScheduledShiftId != sh {
		t.Fatalf("event %+v, schedule %+v", ev, s.Snapshot())
	}
	if ev.Site != site || ev.From != s.Key().From || ev.To != s.Key().To || !ev.OccurredAt.Equal(amendAt) {
		t.Fatalf("event %+v", ev)
	}
	if !ev.ShiftStart.Equal(w.facts.Shifts[sh].Window.Start) || !ev.ShiftEnd.Equal(w.facts.Shifts[sh].Window.End) || ev.ShiftStart.Location() != time.UTC {
		t.Fatalf("window %v - %v", ev.ShiftStart, ev.ShiftEnd)
	}
}

func TestAnAmendmentIsLateWhenTheShiftStartsBeforeTheNoticeAndNotAtTheNoticeExactly(t *testing.T) {
	notice := amendAt.AddDate(0, 0, 7) // 2026-12-28 12:00
	for name, tc := range map[string]struct {
		date, start string
		late        bool
	}{
		"a minute before the notice ends": {"2026-12-28", "11:59", true},
		"exactly at the notice":           {"2026-12-28", "12:00", false},
		"a minute after":                  {"2026-12-28", "12:01", false},
		"inside the notice":               {"2026-12-22", "08:00", true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			a := w.person("A1")
			s := w.published()
			sh := w.shift(tc.date, tc.start, "20:00")
			if !w.facts.Shifts[sh].Window.Start.Equal(notice) && tc.start == "12:00" {
				t.Fatal("the fixture is not at the notice")
			}
			must(t, s.Assign(put(a, sh), w.facts, amendAt))
			ev := scheduled(t, s.PullEvents())
			wantLate := 0
			if tc.late {
				wantLate = 1
			}
			if ev.Late != tc.late || s.LateChanges() != wantLate {
				t.Fatalf("late = %v, counted %d", ev.Late, s.LateChanges())
			}
		})
	}
}

func TestTheNoticeDaysOfThePolicyDecideAndWithoutAPolicyThereIsNone(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.PublishNoticeDays = 60
	a := w.person("A1")
	s := w.published()
	must(t, s.Assign(put(a, w.shift("2027-01-12", "08:00", "16:00")), w.facts, amendAt))
	if ev := scheduled(t, s.PullEvents()); !ev.Late {
		t.Fatal("60 days of notice: late")
	}
	w.facts.Rules = nil
	must(t, s.Assign(put(a, w.shift("2027-01-13", "08:00", "16:00")), w.facts, amendAt))
	if ev := scheduled(t, s.PullEvents()); ev.Late {
		t.Fatal("no policy, no notice: not late")
	}
	must(t, s.Assign(put(a, w.shift("2026-12-21", "11:59", "20:00")), w.facts, amendAt)) // started before now
	if ev := scheduled(t, s.PullEvents()); !ev.Late || s.LateChanges() != 2 {
		t.Fatalf("a shift that has started is late: %+v, counted %d", ev, s.LateChanges())
	}
}

func unscheduled(t *testing.T, s *schedule.WorkSchedule) schedule.AssociateUnscheduled {
	t.Helper()
	evs := s.PullEvents()
	if len(evs) != 1 {
		t.Fatalf("events = %v", evs)
	}
	ev, ok := evs[0].(schedule.AssociateUnscheduled)
	if !ok {
		t.Fatalf("event = %T", evs[0])
	}
	return ev
}

func TestUnassigningFromAPublishedScheduleIsAnAmendmentWithItsOwnEvent(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	far := w.shift("2027-01-12", "08:00", "16:00")
	s := w.published(put(a, far))
	must(t, s.Unassign(a, far, w.facts, amendAt))
	ev := unscheduled(t, s)
	if ev.Late || ev.Version != 4 || ev.AssociateId != a || ev.ScheduledShiftId != far || s.Has(a, far) || s.LateChanges() != 0 {
		t.Fatalf("event %+v", ev)
	}
	if ev.Site != site || ev.To != s.Key().To || ev.From != s.Key().From || !ev.OccurredAt.Equal(amendAt) {
		t.Fatalf("event %+v", ev)
	}
	if !ev.ShiftStart.Equal(w.facts.Shifts[far].Window.Start) || !ev.ShiftEnd.Equal(w.facts.Shifts[far].Window.End) {
		t.Fatalf("window %v - %v", ev.ShiftStart, ev.ShiftEnd)
	}
}

func TestUnassigningInsideTheNoticeIsLateAndAnAssignmentCanBeMadeAgain(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	far, near := w.shift("2027-01-12", "08:00", "16:00"), w.shift("2026-12-22", "08:00", "16:00")
	s := w.published(put(a, far), put(a, near))
	must(t, s.Unassign(a, near, w.facts, amendAt))
	if ev := unscheduled(t, s); !ev.Late || ev.Version != 5 || s.LateChanges() != 1 || len(s.Entries()) != 1 {
		t.Fatalf("event %+v, counted %d", ev, s.LateChanges())
	}
	// It can be assigned again: a new version, a new event.
	must(t, s.Assign(put(a, near), w.facts, amendAt))
	if ev := scheduled(t, s.PullEvents()); ev.Version != 6 || !ev.Late || s.LateChanges() != 2 {
		t.Fatalf("event %+v, counted %d", ev, s.LateChanges())
	}
}

func TestADraftRaisesNothingWhateverIsDoneToIt(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-22", "08:00", "16:00") // inside the notice, and nobody minds in a draft
	s := w.open()
	must(t, s.Assign(put(a, sh), w.facts, amendAt))
	must(t, s.Unassign(a, sh, w.facts, amendAt))
	if len(s.PullEvents()) != 0 || s.LateChanges() != 0 || s.Version() != 3 {
		t.Fatalf("draft: %+v", s.Snapshot())
	}
}

func TestARefusedAmendmentChangesNothingAndRaisesNothing(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2027-01-12", "08:00", "16:00")
	s := w.published(put(a, sh))
	before := s.Snapshot()
	for name, err := range map[string]error{
		"assigned twice":   s.Assign(put(a, sh), w.facts, amendAt),
		"no such profile":  s.Assign(put("GHOST", sh), w.facts, amendAt),
		"overlap":          s.Assign(put(a, w.shift("2027-01-12", "10:00", "18:00")), w.facts, amendAt),
		"not assigned":     s.Unassign("A2", sh, w.facts, amendAt),
		"unassign no time": s.Unassign(a, sh, w.facts, time.Time{}),
		"bad associate":    s.Unassign("", sh, w.facts, amendAt),
		"bad shift":        s.Unassign(a, "x", w.facts, amendAt),
	} {
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
	}
	assertErr(t, s.Unassign("A2", sh, w.facts, amendAt), schedule.ErrNotAssigned)
	assertErr(t, s.Unassign(a, sh, w.facts, time.Time{}), schedule.ErrInvalidInstant)
	assertErr(t, s.Unassign("", sh, w.facts, amendAt), shared.ErrInvalidAssociateId)
	assertErr(t, s.Unassign(a, "x", w.facts, amendAt), shared.ErrInvalidScheduledShiftId)
	if !reflect.DeepEqual(before, s.Snapshot()) || len(s.PullEvents()) != 0 {
		t.Fatalf("a refused amendment changed the schedule: %+v", s.Snapshot())
	}
}

func TestEventsOfAPublishedScheduleNeverGoBackInTime(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	s := w.published()
	must(t, s.Assign(put(a, w.shift("2027-01-12", "08:00", "16:00")), w.facts, amendAt))
	s.PullEvents()
	must(t, s.Assign(put(a, w.shift("2027-01-13", "08:00", "16:00")), w.facts, amendAt.Add(-time.Hour)))
	if ev := scheduled(t, s.PullEvents()); !ev.OccurredAt.Equal(amendAt) || !s.UpdatedAt().Equal(amendAt) {
		t.Fatalf("occurred %v updated %v", ev.OccurredAt, s.UpdatedAt())
	}
}
