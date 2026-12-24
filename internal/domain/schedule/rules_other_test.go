package schedule_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestShiftsOverlappingByOneMinuteDoubleBookAndTouchingOnesDoNot(t *testing.T) {
	for name, tc := range map[string]struct {
		start string
		err   error
	}{
		"one minute of overlap": {"15:59", schedule.ErrDoubleBooked},
		"touching":              {"16:00", nil},
		"contained":             {"10:00", schedule.ErrDoubleBooked},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.facts.Rules.MinRestMinutes = 0
			a := w.person("A1")
			s := w.open()
			must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0))
			assertErr(t, s.Assign(put(a, w.shift("2026-12-21", tc.start, "20:00")), w.facts, t0), tc.err)
		})
	}
}

func TestDoubleBookingCrossesMidnightAndSchedules(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	w.elsewhere(a, "2026-12-21", "22:00", "06:00") // a night shift of another schedule that ends Tuesday 06:00
	assertErr(t, w.open().Assign(put(a, w.shift("2026-12-22", "05:59", "10:00")), w.facts, t0), schedule.ErrDoubleBooked)
	must(t, w.open().Assign(put(a, w.shift("2026-12-22", "06:00", "10:00")), w.facts, t0))
	// The booking of another schedule is another associate's business.
	b := w.person("A2")
	must(t, w.open().Assign(put(b, w.shift("2026-12-22", "05:00", "10:00")), w.facts, t0))
}

func TestTheIntendedPathNeedsTheQualificationValidOnTheDayOfTheShift(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	w.qualify(a, "FORKLIFT", "2026-12-22", "2026-12-24")
	open := w.person("A2")
	w.qualify(open, "PICK", "2026-12-01", "")
	for name, tc := range map[string]struct {
		who  shared.AssociateId
		path shared.QualificationName
		date string
		err  error
	}{
		"first day":             {a, "FORKLIFT", "2026-12-22", nil},
		"last day":              {a, "FORKLIFT", "2026-12-24", nil},
		"a day before":          {a, "FORKLIFT", "2026-12-21", schedule.ErrQualificationMissing},
		"expired a day before":  {a, "FORKLIFT", "2026-12-25", schedule.ErrQualificationMissing},
		"the case of the name":  {a, "forklift", "2026-12-23", schedule.ErrQualificationMissing},
		"another qualification": {a, "PICK", "2026-12-23", schedule.ErrQualificationMissing},
		"never expires":         {open, "PICK", "2027-01-17", nil},
		"no path needs none":    {a, "", "2026-12-30", nil},
		"holds none":            {w.person("A3"), "PICK", "2026-12-23", schedule.ErrQualificationMissing},
	} {
		t.Run(name, func(t *testing.T) {
			s := w.open()
			sh := w.shift(tc.date, "08:00", "16:00")
			err := s.Assign(schedule.Assignment{Associate: tc.who, Shift: sh, IntendedPath: tc.path}, w.facts, t0)
			assertErr(t, err, tc.err)
			if err == nil && s.Entries()[0].IntendedPath != tc.path {
				t.Fatalf("the intended path was not kept: %+v", s.Entries())
			}
		})
	}
}

func TestAnAssociateIsNotAssignedInsideABlockedWindow(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	for name, tc := range map[string]struct {
		blocked schedule.Window
		err     error
	}{
		"one minute inside at the start": {schedule.Window{Start: t0.Add(-time.Hour), End: w.facts.Shifts[sh].Window.Start.Add(time.Minute)}, schedule.ErrAssociateUnavailable},
		"one minute inside at the end":   {schedule.Window{Start: w.facts.Shifts[sh].Window.End.Add(-time.Minute), End: t0.Add(24 * time.Hour)}, schedule.ErrAssociateUnavailable},
		"touching the start":             {schedule.Window{Start: t0.Add(-time.Hour), End: w.facts.Shifts[sh].Window.Start}, nil},
		"touching the end":               {schedule.Window{Start: w.facts.Shifts[sh].Window.End, End: t0.Add(48 * time.Hour)}, nil},
		"the whole day":                  {schedule.Window{Start: t0.Add(-time.Hour), End: t0.Add(24 * time.Hour)}, schedule.ErrAssociateUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			w.edit(a, func(f *schedule.AssociateFact) { f.Blocked = []schedule.Window{tc.blocked} })
			assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), tc.err)
		})
	}
	w.edit(a, func(f *schedule.AssociateFact) {
		f.Blocked = []schedule.Window{{Start: t0.Add(-time.Hour), End: t0}, {Start: w.facts.Shifts[sh].Window.Start, End: w.facts.Shifts[sh].Window.End}}
	})
	assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), schedule.ErrAssociateUnavailable) // the second window, not the first
}

// When an assignment breaks several rules the first of the list is the error: the shift, the profile, the home
// site, the qualification, the window, the double booking, the rest, the weekly minutes, the consecutive days.
func TestTheFirstRuleBrokenIsTheError(t *testing.T) {
	w := newWorld(t)
	tight := rulesTight // a copy: the test lowers its own limits
	w.facts.Rules = &tight
	a := w.person("A1")
	w.elsewhere(a, "2026-12-21", "08:00", "16:00")
	w.edit(a, func(f *schedule.AssociateFact) {
		f.HomeSite = "WH2"
		f.Blocked = []schedule.Window{{Start: t0, End: t0.Add(100 * 24 * time.Hour)}}
	})
	sh := w.shift("2026-12-21", "10:00", "18:00") // overlaps, blocked, wrong home, no qualification, too long a week
	as := schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "P"}
	steps := []struct {
		undo func()
		want error
	}{
		{func() {}, schedule.ErrHomeSiteMismatch},
		{func() { w.edit(a, func(f *schedule.AssociateFact) { f.HomeSite = site }) }, schedule.ErrQualificationMissing},
		{func() { w.qualify(a, "P", "2026-01-01", "") }, schedule.ErrAssociateUnavailable},
		{func() { w.edit(a, func(f *schedule.AssociateFact) { f.Blocked = nil }) }, schedule.ErrDoubleBooked},
	}
	for _, st := range steps {
		st.undo()
		assertErr(t, w.open().Assign(as, w.facts, t0), st.want)
	}
	w.edit(a, func(f *schedule.AssociateFact) { f.Others = nil })
	w.elsewhere(a, "2026-12-21", "00:00", "08:00") // rest 120 minutes before, 480 a week with the new shift: the rest first
	assertErr(t, w.open().Assign(as, w.facts, t0), schedule.ErrRestRule)
	w.facts.Rules.MinRestMinutes = 0
	assertErr(t, w.open().Assign(as, w.facts, t0), schedule.ErrWeeklyMinutes)
	w.facts.Rules.MaxWeeklyMinutes = 10080
	w.elsewhere(a, "2026-12-20", "08:00", "09:00")
	w.elsewhere(a, "2026-12-19", "08:00", "09:00")
	assertErr(t, w.open().Assign(as, w.facts, t0), schedule.ErrConsecutiveDays)
}

func TestACancelledShiftIsToldBeforeTheMissingProfile(t *testing.T) {
	w := newWorld(t)
	sh := w.shift("2026-12-21", "08:00", "16:00")
	w.cancel(sh)
	assertErr(t, w.open().Assign(put("GHOST", sh), w.facts, t0), schedule.ErrShiftNotSchedulable)
}
