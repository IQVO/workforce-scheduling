package schedule_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// weekly sets the limits of a test: the weekly cap in minutes, every other rule out of the way.
func weekly(w *world, minutes int) {
	w.facts.Rules.MaxWeeklyMinutes = minutes
	w.facts.Rules.MaxConsecutiveDays = 31
	w.facts.Rules.MinRestMinutes = 0
}

func TestWeeklyMinutesAtExactlyTheMaximumAreAllowedAndOneMoreIsNot(t *testing.T) {
	for name, tc := range map[string]struct {
		last string
		err  error
	}{
		"exactly the maximum": {"16:00", nil}, // four 8 hour shifts and a fifth of 8: 2400
		"one minute over":     {"16:01", schedule.ErrWeeklyMinutes},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			weekly(w, 2400)
			a := w.person("A1")
			s := w.open()
			for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24"} {
				must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
			}
			assertErr(t, s.Assign(put(a, w.shift("2026-12-25", "08:00", tc.last)), w.facts, t0), tc.err)
		})
	}
}

func TestTheWeekRunsFromMondayToSunday(t *testing.T) {
	w := newWorld(t)
	weekly(w, 2400)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25"} {
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	assertErr(t, s.Assign(put(a, w.shift("2026-12-27", "08:00", "16:00")), w.facts, t0), schedule.ErrWeeklyMinutes) // Sunday: the same week
	assertErr(t, s.Assign(put(a, w.shift("2026-12-26", "08:00", "09:00")), w.facts, t0), schedule.ErrWeeklyMinutes) // Saturday too
	must(t, s.Assign(put(a, w.shift("2026-12-28", "08:00", "16:00")), w.facts, t0))                                 // Monday: the next week
}

func TestAShiftThatCrossesMidnightBelongsToTheWeekItStartsIn(t *testing.T) {
	w := newWorld(t)
	weekly(w, 2400)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24"} {
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	// Sunday 22:00 to Monday 06:00 is 480 minutes of the week it starts in: 2400, exactly the cap.
	must(t, s.Assign(put(a, w.shift("2026-12-27", "22:00", "06:00")), w.facts, t0))
	// The next Monday has its own week and takes a full shift.
	must(t, s.Assign(put(a, w.shift("2026-12-28", "08:00", "16:00")), w.facts, t0))
	assertErr(t, s.Assign(put(a, w.shift("2026-12-25", "08:00", "08:01")), w.facts, t0), schedule.ErrWeeklyMinutes)
}

func TestWeeklyMinutesCountShiftsOfOtherSchedulesAndNotOfOtherWeeks(t *testing.T) {
	w := newWorld(t)
	weekly(w, 2400)
	a := w.person("A1")
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24"} {
		w.elsewhere(a, d, "08:00", "16:00")
	}
	w.elsewhere(a, "2026-12-14", "08:00", "20:00") // the week before
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-25", "08:00", "16:00")), w.facts, t0))
	assertErr(t, s.Assign(put(a, w.shift("2026-12-26", "08:00", "08:01")), w.facts, t0), schedule.ErrWeeklyMinutes)
}

func TestWeeklyMinutesAreElapsedMinutesAcrossAClockChange(t *testing.T) {
	// The night of Saturday 2027-03-27 in Berlin lasts 7 hours, not 8: the clock jumps from 02:00 to 03:00.
	for name, tc := range map[string]struct {
		cap int
		err error
	}{
		"exactly the elapsed minutes": {1920 + 420, nil},
		"one minute under":            {1920 + 419, schedule.ErrWeeklyMinutes},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).inZone("Europe/Berlin")
			w.key = schedule.ScheduleKey{Site: site, From: day(t, "2027-03-22"), To: day(t, "2027-04-18")}
			weekly(w, tc.cap)
			a := w.person("A1")
			s := w.open()
			for _, d := range []string{"2027-03-22", "2027-03-23", "2027-03-24", "2027-03-25"} {
				must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
			}
			assertErr(t, s.Assign(put(a, w.shift("2027-03-27", "22:00", "06:00")), w.facts, t0), tc.err)
		})
	}
}

// A week is seven days: the Monday after a full week is not in it, whichever of the two is assigned first.
func TestTheMondayAfterAFullWeekIsNotCountedInIt(t *testing.T) {
	w := newWorld(t)
	weekly(w, 2400)
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-28", "08:00", "16:00")), w.facts, t0)) // the Monday after
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24"} {
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	must(t, s.Assign(put(a, w.shift("2026-12-27", "08:00", "16:00")), w.facts, t0)) // Sunday: 5 x 480 = 2400, the cap exactly
	assertErr(t, s.Assign(put(a, w.shift("2026-12-25", "08:00", "08:01")), w.facts, t0), schedule.ErrWeeklyMinutes)
}
