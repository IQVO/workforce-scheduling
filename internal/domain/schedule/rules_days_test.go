package schedule_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// days sets the limits of a test: the longest run of days, every other rule out of the way.
func days(w *world, n int) {
	w.facts.Rules.MaxConsecutiveDays = n
	w.facts.Rules.MaxWeeklyMinutes = 10080
	w.facts.Rules.MinRestMinutes = 0
}

func TestConsecutiveDaysAtTheMaximumAreAllowedAndTheNextIsNot(t *testing.T) {
	w := newWorld(t)
	days(w, 5)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25"} {
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	assertErr(t, s.Assign(put(a, w.shift("2026-12-26", "08:00", "16:00")), w.facts, t0), schedule.ErrConsecutiveDays)
	assertErr(t, s.Assign(put(a, w.shift("2026-12-20", "08:00", "16:00")), w.facts, t0), schedule.ErrShiftOutsidePeriod)
	must(t, s.Assign(put(a, w.shift("2026-12-27", "08:00", "16:00")), w.facts, t0)) // a day off in between
}

func TestFillingTheGapJoinsTwoRunsAndIsJudgedAsOne(t *testing.T) {
	w := newWorld(t)
	days(w, 5)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-24", "2026-12-25"} {
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	must(t, s.Assign(put(a, w.shift("2026-12-23", "08:00", "16:00")), w.facts, t0)) // 5 in a row
	assertErr(t, s.Assign(put(a, w.shift("2026-12-26", "08:00", "16:00")), w.facts, t0), schedule.ErrConsecutiveDays)
}

func TestARunOfDaysCrossesTheWeekBoundary(t *testing.T) {
	w := newWorld(t)
	days(w, 5)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-25", "2026-12-26", "2026-12-27", "2026-12-28", "2026-12-29"} { // Friday to Tuesday
		must(t, s.Assign(put(a, w.shift(d, "08:00", "16:00")), w.facts, t0))
	}
	assertErr(t, s.Assign(put(a, w.shift("2026-12-30", "08:00", "16:00")), w.facts, t0), schedule.ErrConsecutiveDays)
	assertErr(t, s.Assign(put(a, w.shift("2026-12-24", "08:00", "16:00")), w.facts, t0), schedule.ErrConsecutiveDays)
}

func TestARunOfDaysCountsOtherSchedulesAndOtherAssociatesDoNotCount(t *testing.T) {
	w := newWorld(t)
	days(w, 3)
	a, b := w.person("A1"), w.person("A2")
	w.elsewhere(a, "2026-12-21", "08:00", "16:00")
	w.elsewhere(a, "2026-12-22", "08:00", "16:00")
	w.elsewhere(b, "2026-12-24", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-23", "08:00", "16:00")), w.facts, t0))
	assertErr(t, s.Assign(put(a, w.shift("2026-12-24", "08:00", "16:00")), w.facts, t0), schedule.ErrConsecutiveDays)
	must(t, s.Assign(put(b, w.shift("2026-12-23", "08:00", "16:00")), w.facts, t0))
}

func TestTwoShiftsOnTheSameDayAreOneDayWorked(t *testing.T) {
	w := newWorld(t)
	days(w, 2)
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "06:00", "10:00")), w.facts, t0))
	must(t, s.Assign(put(a, w.shift("2026-12-21", "14:00", "18:00")), w.facts, t0))
	must(t, s.Assign(put(a, w.shift("2026-12-22", "06:00", "10:00")), w.facts, t0))
	assertErr(t, s.Assign(put(a, w.shift("2026-12-23", "06:00", "10:00")), w.facts, t0), schedule.ErrConsecutiveDays)
}

func TestADayOfAClockChangeIsOneDayInTheZoneOfTheSite(t *testing.T) {
	// Night shifts of Berlin starting on 2027-03-24 to 03-28: Sunday the 28th is 23 hours long. Five days in a
	// row, then a sixth.
	w := newWorld(t).inZone("Europe/Berlin")
	w.key = schedule.ScheduleKey{Site: site, From: day(t, "2027-03-22"), To: day(t, "2027-04-18")}
	days(w, 5)
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2027-03-24", "2027-03-25", "2027-03-26", "2027-03-27", "2027-03-28"} {
		must(t, s.Assign(put(a, w.shift(d, "22:00", "06:00")), w.facts, t0))
	}
	assertErr(t, s.Assign(put(a, w.shift("2027-03-29", "22:00", "06:00")), w.facts, t0), schedule.ErrConsecutiveDays)
	assertErr(t, s.Assign(put(a, w.shift("2027-03-23", "22:00", "06:00")), w.facts, t0), schedule.ErrConsecutiveDays)
}

func TestWithoutAPolicyTheRestWeeklyAndConsecutiveRulesAreSkipped(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules = nil
	a := w.person("A1")
	s := w.open()
	for _, d := range []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25", "2026-12-26", "2026-12-27"} {
		must(t, s.Assign(put(a, w.shift(d, "00:00", "16:00")), w.facts, t0)) // 7 days of 16 hours, no rest to speak of
	}
	assertErr(t, s.Assign(put(a, w.shift("2026-12-27", "10:00", "12:00")), w.facts, t0), schedule.ErrDoubleBooked) // overlap still holds
}
