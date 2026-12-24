package schedule_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestAssignInADraftRecordsTheAssignmentAndBumpsTheVersionWithoutAnEvent(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	later := t0.Add(time.Hour)
	must(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: ""}, w.facts, later))
	if s.Version() != 2 || !s.UpdatedAt().Equal(later) || !s.Has(a, sh) || s.Has("A2", sh) || s.Has(a, id(99)) {
		t.Fatalf("after assign: %+v", s.Snapshot())
	}
	got := s.Entries()
	want := w.facts.Shifts[sh]
	if len(got) != 1 || got[0].Date != want.Date || !got[0].Window.Start.Equal(want.Window.Start) || !got[0].Window.End.Equal(want.Window.End) {
		t.Fatalf("entries = %+v", got)
	}
	if got[0].Window.Start.Location() != time.UTC {
		t.Fatalf("the window is kept in %v, want UTC", got[0].Window.Start.Location())
	}
	if evs := s.PullEvents(); len(evs) != 0 {
		t.Fatalf("a draft raised %v", evs)
	}
}

func TestAssignRefusesWhatIsNotAnAssignment(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	for name, tc := range map[string]struct {
		in  schedule.Assignment
		now time.Time
		err error
	}{
		"no time":          {put(a, sh), time.Time{}, schedule.ErrInvalidInstant},
		"blank associate":  {put("", sh), t0, shared.ErrInvalidAssociateId},
		"padded associate": {put(" A1", sh), t0, shared.ErrInvalidAssociateId},
		"bad shift id":     {put(a, "x"), t0, shared.ErrInvalidScheduledShiftId},
		"bad path":         {schedule.Assignment{Associate: a, Shift: sh, IntendedPath: " P"}, t0, shared.ErrInvalidQualificationName},
	} {
		t.Run(name, func(t *testing.T) {
			s := w.open()
			assertErr(t, s.Assign(tc.in, w.facts, tc.now), tc.err)
			if s.Version() != 1 || len(s.Entries()) != 0 {
				t.Fatalf("a refused assign changed the schedule: %+v", s.Snapshot())
			}
		})
	}
}

func TestAssignTwiceIsRefusedAndChangesNothing(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(put(a, sh), w.facts, t0))
	assertErr(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "P"}, w.facts, t0), schedule.ErrAlreadyAssigned)
	if s.Version() != 2 || len(s.Entries()) != 1 || s.Entries()[0].IntendedPath != "" {
		t.Fatalf("after a repeat: %+v", s.Snapshot())
	}
}

func TestAssignRefusesAShiftThatCannotBeInTheSchedule(t *testing.T) {
	w := newWorld(t).inZone("Europe/Berlin")
	a := w.person("A1")
	cases := map[string]struct {
		shift shared.ScheduledShiftId
		err   error
	}{
		"first day of the period": {w.shift("2026-12-21", "08:00", "16:00"), nil},
		"last day of the period":  {w.shift(periodTo, "08:00", "16:00"), nil},
		"a day before":            {w.shift("2026-12-20", "08:00", "16:00"), schedule.ErrShiftOutsidePeriod},
		"a day after":             {w.shift("2027-01-18", "08:00", "16:00"), schedule.ErrShiftOutsidePeriod},
		"another site":            {w.shiftAt("WH2", "2026-12-22", "08:00", "16:00"), schedule.ErrShiftOutsideSite},
		"unknown":                 {id(900), schedule.ErrShiftNotSchedulable},
	}
	badWindow := w.shift("2026-12-23", "08:00", "16:00")
	f := w.facts.Shifts[badWindow]
	f.Window.End = f.Window.Start
	w.facts.Shifts[badWindow] = f
	cases["a window with no length"] = struct {
		shift shared.ScheduledShiftId
		err   error
	}{badWindow, schedule.ErrShiftNotSchedulable}
	cancelled := w.shift("2026-12-24", "08:00", "16:00")
	w.cancel(cancelled)
	cases["cancelled"] = struct {
		shift shared.ScheduledShiftId
		err   error
	}{cancelled, schedule.ErrShiftNotSchedulable}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := w.open()
			err := s.Assign(put(a, tc.shift), w.facts, t0)
			if tc.err == nil {
				must(t, err)
				return
			}
			assertErr(t, err, tc.err)
			if s.Version() != 1 || len(s.Entries()) != 0 {
				t.Fatalf("a refused assign changed the schedule: %+v", s.Snapshot())
			}
		})
	}
}

func TestAnAssociateWithNoProfileIsRefused(t *testing.T) {
	w := newWorld(t)
	sh := w.shift("2026-12-21", "08:00", "16:00")
	assertErr(t, w.open().Assign(put("GHOST", sh), w.facts, t0), schedule.ErrNoProfile)
}

func TestTheHomeSiteMustBeTheSiteOfTheSchedule(t *testing.T) {
	w := newWorld(t)
	a, b := w.person("A1"), w.person("A2")
	w.edit(b, func(f *schedule.AssociateFact) { f.HomeSite = "WH2" })
	sh := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(put(a, sh), w.facts, t0))
	assertErr(t, s.Assign(put(b, sh), w.facts, t0), schedule.ErrHomeSiteMismatch)
}

func TestAScheduleHoldsAtMostFiveThousandAssignments(t *testing.T) {
	w := newWorld(t)
	sh := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	for i := range schedule.MaxAssignments {
		a := w.person(string(rune('A'+i%26)) + "-" + time.Duration(i).String())
		must(t, s.Assign(put(a, sh), w.facts, t0))
	}
	over := w.person("OVER")
	assertErr(t, s.Assign(put(over, sh), w.facts, t0), schedule.ErrTooManyAssignments)
	if len(s.Entries()) != schedule.MaxAssignments {
		t.Fatalf("%d assignments", len(s.Entries()))
	}
}

func TestTheClockBehindTheLastChangeIsTakenAsTheLastChange(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0.Add(time.Hour)))
	must(t, s.Assign(put(a, w.shift("2026-12-23", "08:00", "16:00")), w.facts, t0.Add(-time.Hour)))
	if !s.UpdatedAt().Equal(t0.Add(time.Hour)) || s.Version() != 3 {
		t.Fatalf("updated %v version %d", s.UpdatedAt(), s.Version())
	}
}

func TestEntriesAreSortedByAssociateThenShiftInByteOrder(t *testing.T) {
	w := newWorld(t)
	z, a, upper := w.person("a1"), w.person("a2"), w.person("B1")
	s1, s2 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-22", "08:00", "16:00")
	s := w.open()
	for _, as := range []schedule.Assignment{put(a, s2), put(z, s2), put(upper, s2), put(a, s1)} {
		must(t, s.Assign(as, w.facts, t0))
	}
	var got []string
	for _, e := range s.Entries() {
		got = append(got, e.Associate.String()+"/"+e.Shift.String()[35:])
	}
	want := []string{"B1/2", "a1/2", "a2/1", "a2/2"}
	if len(got) != 4 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
