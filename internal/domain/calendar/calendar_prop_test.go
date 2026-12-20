package calendar_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var propZones = []string{"Europe/Lisbon", "America/New_York", "UTC", "America/Sao_Paulo", "Asia/Kolkata", "Australia/Lord_Howe"}

// propDefinition draws a definition and the length its clock times give, computed
// here without the production helper.
func propDefinition(t *rapid.T) (calendar.PatternDefinition, int) {
	startMin := rapid.IntRange(0, 1439).Draw(t, "startMinute")
	endMin := rapid.IntRange(0, 1439).Draw(t, "endMinute")
	if startMin == endMin {
		endMin = (endMin + 1) % 1440
	}
	length := endMin - startMin
	if length < 0 {
		length += 1440
	}
	def := calendar.PatternDefinition{
		Name:            rapid.StringMatching(`[A-Za-z][A-Za-z0-9 ]{0,20}`).Draw(t, "name"),
		Zone:            rapid.SampledFrom(propZones).Draw(t, "zone"),
		Weekdays:        rapid.SliceOfN(rapid.SampledFrom([]time.Weekday{0, 1, 2, 3, 4, 5, 6}), 1, 10).Draw(t, "weekdays"),
		Start:           shared.TimeOfDay{Hour: startMin / 60, Minute: startMin % 60},
		End:             shared.TimeOfDay{Hour: endMin / 60, Minute: endMin % 60},
		CrossesMidnight: endMin < startMin,
	}
	if length >= 30 && rapid.Bool().Draw(t, "withBreak") {
		minutes := rapid.IntRange(5, min(240, length-1)).Draw(t, "breakMinutes")
		def.Breaks = []calendar.PlannedBreak{{OffsetMinutes: rapid.IntRange(0, length-minutes).Draw(t, "breakOffset"), Minutes: minutes, Paid: rapid.Bool().Draw(t, "paid")}}
	}
	return def, length
}

func propPattern(t *rapid.T) *calendar.ShiftPattern {
	def, length := propDefinition(t)
	p, err := calendar.NewShiftPattern("WH1", "S1", def)
	if inRange := length >= calendar.MinShiftMinutes && length <= calendar.MaxShiftMinutes; inRange != (err == nil) {
		t.Fatalf("definition of %d minutes: error = %v", length, err)
	}
	if err != nil {
		t.Skip("definition refused")
	}
	return p
}

// wallTimeExists is the oracle for a wall-clock time: time.Date shows it back unchanged.
func wallTimeExists(loc *time.Location, date shared.LocalDate, at shared.TimeOfDay) bool {
	got := time.Date(date.Year, date.Month, date.Day, at.Hour, at.Minute, 0, 0, loc)
	return got.Day() == date.Day && got.Hour() == at.Hour && got.Minute() == at.Minute
}

func TestPropOccurrenceKeepsTheLocalClockTimes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPattern(t)
		loc, _ := time.LoadLocation(p.Zone())
		from := shared.LocalDate{Year: 2026, Month: time.Month(rapid.IntRange(1, 12).Draw(t, "month")), Day: rapid.IntRange(1, 28).Draw(t, "day")}
		for i := 0; i < 40; i++ {
			checkOccurrenceOn(t, p, loc, from.AddDays(i))
		}
	})
}

// checkOccurrenceOn asserts what Occurrence must answer for one date: refuse a weekday the
// pattern does not run, refuse only for a skipped wall-clock time or a real length out of
// bounds, and otherwise keep the pattern's clock times.
func checkOccurrenceOn(t *rapid.T, p *calendar.ShiftPattern, loc *time.Location, date shared.LocalDate) {
	w, err := p.Occurrence(date)
	if !p.RunsOn(date) {
		if !errors.Is(err, calendar.ErrPatternDoesNotRun) {
			t.Fatalf("%v: error = %v, want ErrPatternDoesNotRun", date, err)
		}
		return
	}
	endDate := date
	if p.CrossesMidnight() {
		endDate = date.AddDays(1)
	}
	if err == nil {
		assertWindow(t, p, loc, date, endDate, w)
		return
	}
	ordinary := wallTimeExists(loc, date, p.Start()) && wallTimeExists(loc, endDate, p.End()) && lengthOK(loc, date, endDate, p)
	if !errors.Is(err, calendar.ErrInvalidWindow) || ordinary {
		t.Fatalf("%v: error = %v on a day with ordinary clock times", date, err)
	}
}

// lengthOK says whether the real length by the oracle is inside the bounds.
func lengthOK(loc *time.Location, date, endDate shared.LocalDate, p *calendar.ShiftPattern) bool {
	start := time.Date(date.Year, date.Month, date.Day, p.Start().Hour, p.Start().Minute, 0, 0, loc)
	end := time.Date(endDate.Year, endDate.Month, endDate.Day, p.End().Hour, p.End().Minute, 0, 0, loc)
	d := end.Sub(start)
	return d >= calendar.MinShiftMinutes*time.Minute && d <= calendar.MaxShiftMinutes*time.Minute
}

func assertWindow(t *rapid.T, p *calendar.ShiftPattern, loc *time.Location, date, endDate shared.LocalDate, w calendar.Window) {
	if !w.End.After(w.Start) {
		t.Fatalf("%v: window %v ends before it starts", date, w)
	}
	s, e := w.Start.In(loc), w.End.In(loc)
	if s.Hour() != p.Start().Hour || s.Minute() != p.Start().Minute || s.Day() != date.Day || s.Month() != date.Month {
		t.Fatalf("%v: start %v does not show the pattern's clock time %v", date, s, p.Start())
	}
	if e.Hour() != p.End().Hour || e.Minute() != p.End().Minute || e.Day() != endDate.Day || e.Month() != endDate.Month {
		t.Fatalf("%v: end %v does not show the pattern's clock time %v on %v", date, e, p.End(), endDate)
	}
	if w.Start.Location().String() != p.Zone() || w.End.Location().String() != p.Zone() {
		t.Fatalf("%v: window zones %v %v, want %v", date, w.Start.Location(), w.End.Location(), p.Zone())
	}
	back, err := time.Parse(time.RFC3339, w.Start.Format(time.RFC3339))
	if err != nil || !back.Equal(w.Start) {
		t.Fatalf("%v: RFC 3339 of the start does not round trip: %v %v", date, back, err)
	}
}

func TestPropDatesBetweenIsTheWeekdaysInRange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPattern(t)
		from := shared.LocalDate{Year: 2026, Month: time.Month(rapid.IntRange(1, 12).Draw(t, "month")), Day: rapid.IntRange(1, 28).Draw(t, "day")}
		span := rapid.IntRange(0, calendar.MaxScheduleRangeDays+3).Draw(t, "span")
		to := from.AddDays(span)
		got, err := p.DatesBetween(from, to)
		if span+1 > calendar.MaxScheduleRangeDays {
			if !errors.Is(err, calendar.ErrInvalidRange) {
				t.Fatalf("span %d: error = %v, want ErrInvalidRange", span, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("span %d: %v", span, err)
		}
		var want []shared.LocalDate
		for i := 0; i <= span; i++ {
			d := from.AddDays(i)
			for _, w := range p.Weekdays() {
				if d.Weekday() == w {
					want = append(want, d)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DatesBetween(%v, %v) = %v, want %v", from, to, got, want)
		}
	})
}

func TestPropPatternSnapshotRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPattern(t)
		if rapid.Bool().Draw(t, "redefine") {
			def, _ := propDefinition(t)
			_ = p.Redefine(def)
		}
		if rapid.Bool().Draw(t, "retire") {
			_ = p.Retire()
		}
		snap := p.Snapshot()
		back, err := calendar.RestorePattern(snap)
		if err != nil {
			t.Fatalf("RestorePattern(%+v): %v", snap, err)
		}
		if !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("round trip changed the snapshot:\n%+v\n%+v", snap, back.Snapshot())
		}
	})
}

func TestPropShiftSnapshotRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPattern(t)
		date := shared.LocalDate{Year: 2026, Month: time.Month(rapid.IntRange(1, 12).Draw(t, "month")), Day: rapid.IntRange(1, 28).Draw(t, "day")}
		var s *calendar.ScheduledShift
		for i := 0; i < 30 && s == nil; i++ {
			if shift, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, date.AddDays(i)); err == nil {
				s = shift
			}
		}
		if s == nil {
			t.Skip("no schedulable day")
		}
		if rapid.Bool().Draw(t, "cancel") {
			if err := s.Cancel(s.Window().Start.Add(-time.Hour), "NO_SHOW"); err != nil {
				t.Fatal(err)
			}
		}
		snap := s.Snapshot()
		back, err := calendar.RestoreShift(snap)
		if err != nil {
			t.Fatalf("RestoreShift(%+v): %v", snap, err)
		}
		if !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("round trip changed the snapshot:\n%+v\n%+v", snap, back.Snapshot())
		}
	})
}
