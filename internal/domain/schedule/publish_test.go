package schedule_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestPublishAnnouncesThePublicationFirstAndEveryAssignmentAtTheSameVersion(t *testing.T) {
	w := newWorld(t)
	a, b := w.person("A1"), w.person("A2")
	s1, s2 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-22", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(put(b, s2), w.facts, t0))
	must(t, s.Assign(schedule.Assignment{Associate: a, Shift: s1}, w.facts, t0))
	must(t, s.Assign(put(a, s2), w.facts, t0))
	at := t0.Add(2 * time.Hour)
	must(t, s.Publish(w.facts, at))
	if s.Status() != schedule.StatusPublished || s.Version() != 5 || !s.PublishedAt().Equal(at) || !s.UpdatedAt().Equal(at) {
		t.Fatalf("published schedule: %+v", s.Snapshot())
	}
	evs := s.PullEvents()
	if len(evs) != 4 {
		t.Fatalf("%d events: %v", len(evs), evs)
	}
	want := schedule.SchedulePublished{Site: site, From: day(t, "2026-12-21"), To: day(t, periodTo), Version: 5, AssignmentCount: 3, OccurredAt: at}
	if evs[0] != want {
		t.Fatalf("first event %+v, want %+v", evs[0], want)
	}
	for i, wantKey := range [][2]string{{"A1", string(s1)}, {"A1", string(s2)}, {"A2", string(s2)}} {
		assertPublicationEvent(t, w, evs[i+1], wantKey, want)
	}
	if len(s.PullEvents()) != 0 {
		t.Fatal("PullEvents did not forget the events")
	}
}

func assertPublicationEvent(t *testing.T, w *world, got schedule.Event, key [2]string, pub schedule.SchedulePublished) {
	t.Helper()
	ev, ok := got.(schedule.AssociateScheduled)
	if !ok || ev.AssociateId.String() != key[0] || ev.ScheduledShiftId.String() != key[1] || ev.Version != pub.Version || ev.Late || !ev.OccurredAt.Equal(pub.OccurredAt) {
		t.Fatalf("event = %+v, want %v at version %d", got, key, pub.Version)
	}
	if ev.Site != site || ev.From != pub.From || ev.To != pub.To || !ev.ShiftStart.Equal(w.facts.Shifts[ev.ScheduledShiftId].Window.Start) {
		t.Fatalf("event = %+v", ev)
	}
}

func TestPublishingAnEmptyRosterAnnouncesOnlyThePublication(t *testing.T) {
	w := newWorld(t)
	s := w.open()
	must(t, s.Publish(w.facts, t0))
	evs := s.PullEvents()
	if len(evs) != 1 || evs[0].(schedule.SchedulePublished).AssignmentCount != 0 || s.Version() != 2 {
		t.Fatalf("events %v version %d", evs, s.Version())
	}
}

func TestAPublishedScheduleCannotBePublishedAgain(t *testing.T) {
	w := newWorld(t)
	s := w.published()
	before := s.Snapshot()
	assertErr(t, s.Publish(w.facts, t0.Add(time.Hour)), schedule.ErrAlreadyPublished)
	if !reflect.DeepEqual(before, s.Snapshot()) || len(s.PullEvents()) != 0 {
		t.Fatal("a refused publication changed the schedule")
	}
	assertErr(t, s.Publish(w.facts, time.Time{}), schedule.ErrInvalidInstant)
}

func TestPublishNeedsATime(t *testing.T) {
	w := newWorld(t)
	assertErr(t, w.open().Publish(w.facts, time.Time{}), schedule.ErrInvalidInstant)
}

// A roster is judged again when it is published, against the facts of that moment: what changed after an
// assignment was accepted refuses the publication, whole, and lists every violation.
func TestPublishRefusesARosterWhoseFactsChangedAndListsEveryViolation(t *testing.T) {
	w := newWorld(t)
	a, b, c, d := w.person("A1"), w.person("A2"), w.person("A3"), w.person("A4")
	s1, s2, s3 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-22", "08:00", "16:00"), w.shift("2026-12-23", "08:00", "16:00")
	s := w.open()
	for _, as := range []schedule.Assignment{put(a, s1), put(b, s1), {Associate: c, Shift: s2, IntendedPath: "P"}, put(d, s3)} {
		if as.IntendedPath != "" {
			w.qualify(as.Associate, "P", "2026-01-01", "")
		}
		must(t, s.Assign(as, w.facts, t0))
	}
	w.edit(a, func(f *schedule.AssociateFact) { f.HomeSite = "WH2" })
	w.edit(c, func(f *schedule.AssociateFact) { f.Qualifications = nil })
	w.cancel(s3)
	delete(w.facts.Associates, b)
	before := s.Snapshot()
	err := s.Publish(w.facts, t0.Add(time.Hour))
	assertErr(t, err, schedule.ErrNotPublishable)
	np, ok := schedule.AsNotPublishable(err)
	if !ok || np.Total != 4 || len(np.Violations) != 4 {
		t.Fatalf("violations: %+v", np)
	}
	want := []struct {
		who   shared.AssociateId
		shift shared.ScheduledShiftId
		err   error
	}{{a, s1, schedule.ErrHomeSiteMismatch}, {b, s1, schedule.ErrNoProfile}, {c, s2, schedule.ErrQualificationMissing}, {d, s3, schedule.ErrShiftNotSchedulable}}
	for i, v := range np.Violations {
		if v.Associate != want[i].who || v.Shift != want[i].shift || !errors.Is(v.Err, want[i].err) || v.Detail == "" {
			t.Fatalf("violation %d = %+v, want %+v", i, v, want[i])
		}
	}
	if !reflect.DeepEqual(before, s.Snapshot()) || len(s.PullEvents()) != 0 {
		t.Fatal("a refused publication changed the schedule or raised events")
	}
	// All or nothing: with the facts mended it publishes.
	delete(w.facts.Shifts, s3)
	w.facts.Associates = map[shared.AssociateId]schedule.AssociateFact{}
	must(t, s.Unassign(a, s1, w.facts, t0))
	must(t, s.Unassign(b, s1, w.facts, t0))
	must(t, s.Unassign(c, s2, w.facts, t0))
	must(t, s.Unassign(d, s3, w.facts, t0))
	must(t, s.Publish(w.facts, t0))
}

func TestPublishJudgesTheWholeRosterAgainstItselfAndAgainstOtherSchedules(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	s1, s2 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-21", "20:00", "23:00")
	s := w.open()
	must(t, s.Assign(put(a, s1), w.facts, t0))
	must(t, s.Assign(put(a, s2), w.facts, t0.Add(0)))
	// Between the assignments and the publication the associate was booked elsewhere over both shifts.
	w.elsewhere(a, "2026-12-21", "07:00", "23:30")
	err := s.Publish(w.facts, t0)
	np, ok := schedule.AsNotPublishable(err)
	if !ok || np.Total < 2 || !errors.Is(np.Violations[0].Err, schedule.ErrDoubleBooked) {
		t.Fatalf("err = %v, %+v", err, np)
	}
}

func TestPublishListsAtMostAHundredViolationsAndCountsAll(t *testing.T) {
	w := newWorld(t)
	sh := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	for i := range 130 {
		a := w.person("A" + time.Duration(1000+i).String())
		must(t, s.Assign(put(a, sh), w.facts, t0))
	}
	w.facts.Associates = map[shared.AssociateId]schedule.AssociateFact{} // every profile gone
	np, ok := schedule.AsNotPublishable(s.Publish(w.facts, t0))
	if !ok || np.Total != 130 || len(np.Violations) != schedule.MaxListedViolations {
		t.Fatalf("violations %+v", np)
	}
	if np.Error() == "" {
		t.Fatal("no text")
	}
	for i := 1; i < len(np.Violations); i++ {
		if np.Violations[i-1].Associate >= np.Violations[i].Associate {
			t.Fatalf("not in order of associate at %d", i)
		}
	}
}

func TestPublishTakesTheWindowOfEachShiftFromTheCalendarAsItIsNow(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	other := w.shift("2026-12-22", "03:00", "09:00")
	s := w.open()
	must(t, s.Assign(put(a, sh), w.facts, t0))
	must(t, s.Assign(put(a, other), w.facts, t0)) // 11 hours of rest: fine
	// The calendar moved the first shift two hours later: the rest is only 9 hours now.
	f := w.facts.Shifts[sh]
	f.Window = schedule.Window{Start: f.Window.Start.Add(2 * time.Hour), End: f.Window.End.Add(2 * time.Hour)}
	w.facts.Shifts[sh] = f
	np, ok := schedule.AsNotPublishable(s.Publish(w.facts, t0))
	if !ok || np.Total != 2 || !errors.Is(np.Violations[0].Err, schedule.ErrRestRule) {
		t.Fatalf("violations %+v", np)
	}
	// Moved the other way, the roster is fine and the snapshot of the window is the calendar's.
	f.Window = schedule.Window{Start: f.Window.Start.Add(-4 * time.Hour), End: f.Window.End.Add(-4 * time.Hour)}
	w.facts.Shifts[sh] = f
	must(t, s.Publish(w.facts, t0))
	for _, e := range s.Entries() {
		if e.Shift == sh && !e.Window.Start.Equal(f.Window.Start) {
			t.Fatalf("window %v, want %v", e.Window.Start, f.Window.Start)
		}
	}
}
