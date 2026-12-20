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

var propZones = []string{
	"Europe/Lisbon", "America/New_York", "UTC", "America/Sao_Paulo", "Asia/Kolkata", "Australia/Lord_Howe",
	"Pacific/Auckland", "Pacific/Apia",
}

// propDefinition draws a definition and the length its clock times give, computed here without
// the production helper. Start times lean toward the early hours, where clocks change, and lengths
// toward short shifts so that a shift starts or ends inside a changing hour often; a few lengths
// fall just outside 30 minutes..16 hours.
func propDefinition(t *rapid.T) (calendar.PatternDefinition, int) {
	startMin := rapid.OneOf(rapid.IntRange(0, 1439), rapid.IntRange(0, 300)).Draw(t, "startMinute")
	length := rapid.OneOf(rapid.IntRange(30, 300), rapid.IntRange(15, 975)).Draw(t, "length")
	endMin := (startMin + length) % 1440
	allDays := []time.Weekday{0, 1, 2, 3, 4, 5, 6}
	def := calendar.PatternDefinition{
		Name:            rapid.StringMatching(`[A-Za-z][A-Za-z0-9 ]{0,20}`).Draw(t, "name"),
		Zone:            rapid.SampledFrom(propZones).Draw(t, "zone"),
		Weekdays:        rapid.OneOf(rapid.Just(allDays), rapid.SliceOfN(rapid.SampledFrom(allDays), 1, 10)).Draw(t, "weekdays"),
		Start:           shared.TimeOfDay{Hour: startMin / 60, Minute: startMin % 60},
		End:             shared.TimeOfDay{Hour: endMin / 60, Minute: endMin % 60},
		CrossesMidnight: startMin+length >= 1440,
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
