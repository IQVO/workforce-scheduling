package schedule_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// rest is 660 minutes: the shift of Monday ends at 16:00, so the next one may start at 03:00 on Tuesday and
// not a minute earlier; the same distance holds before a shift.
func TestRestAtExactlyTheMinimumIsAllowedAndOneMinuteShortIsNot(t *testing.T) {
	for name, tc := range map[string]struct {
		start string
		err   error
	}{
		"exactly the minimum": {"03:00", nil},
		"one minute short":    {"02:59", schedule.ErrRestRule},
		"far enough":          {"09:00", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			a := w.person("A1")
			first := w.shift("2026-12-21", "08:00", "16:00")
			second := w.shift("2026-12-22", tc.start, "09:30")
			s := w.open()
			must(t, s.Assign(put(a, first), w.facts, t0))
			err := s.Assign(put(a, second), w.facts, t0)
			assertErr(t, err, tc.err)
			if tc.err == nil {
				must(t, err)
			}
		})
	}
}

func TestRestIsJudgedFromTheShiftBeforeToo(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	later := w.shift("2026-12-22", "08:00", "16:00")
	atLimit := w.shift("2026-12-21", "09:00", "21:00") // ends 21:00, 11 hours before 08:00
	short := w.shift("2026-12-21", "09:00", "21:01")
	s := w.open()
	must(t, s.Assign(put(a, later), w.facts, t0))
	assertErr(t, s.Assign(put(a, short), w.facts, t0), schedule.ErrRestRule)
	must(t, s.Assign(put(a, atLimit), w.facts, t0))
}

func TestRestCountsShiftsOfOtherSchedules(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	w.elsewhere(a, "2026-12-21", "08:00", "16:00")
	assertErr(t, w.open().Assign(put(a, w.shift("2026-12-22", "02:59", "09:30")), w.facts, t0), schedule.ErrRestRule)
	must(t, w.open().Assign(put(a, w.shift("2026-12-22", "03:00", "09:30")), w.facts, t0))
}

func TestBackToBackShiftsAreAllowedWhicheverIsAssignedFirst(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "16:00", "20:00")), w.facts, t0))
	must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0)) // ends when the other starts
}

func TestRestOfAnotherAssociateIsNotMine(t *testing.T) {
	w := newWorld(t)
	a, b := w.person("A1"), w.person("A2")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0))
	must(t, s.Assign(put(b, w.shift("2026-12-22", "02:00", "09:30")), w.facts, t0))
}

func TestBackToBackShiftsAreAllowedWithNoMinimumRest(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0))
	must(t, s.Assign(put(a, w.shift("2026-12-21", "16:00", "20:00")), w.facts, t0)) // touching: no overlap, no rest needed
}

func TestRestAcrossAClockChangeIsMeasuredInElapsedTime(t *testing.T) {
	// Berlin sets the clock forward at 02:00 on Sunday 2027-03-28. A shift that ends at 01:00 and the next
	// one at 12:00 are 11 hours apart on the wall clock and 10 apart in elapsed time.
	for name, tc := range map[string]struct {
		start string
		err   error
	}{
		"ten elapsed hours":      {"12:00", schedule.ErrRestRule},
		"eleven elapsed hours":   {"13:00", nil},
		"one minute short of it": {"12:59", schedule.ErrRestRule},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).inZone("Europe/Berlin")
			w.key = schedule.ScheduleKey{Site: site, From: day(t, "2027-03-22"), To: day(t, "2027-04-18")}
			a := w.person("A1")
			s := w.open()
			must(t, s.Assign(put(a, w.shift("2027-03-27", "17:00", "01:00")), w.facts, t0))
			assertErr(t, s.Assign(put(a, w.shift("2027-03-28", tc.start, "18:00")), w.facts, t0), tc.err)
		})
	}
}
