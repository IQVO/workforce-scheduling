package calendar_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestPatternSnapshotRoundTrip(t *testing.T) {
	for _, def := range []calendar.PatternDefinition{dayDef(t), nightDef(t)} {
		p := newPattern(t, "S1", def)
		if err := p.Retire(); err != nil {
			t.Fatal(err)
		}
		snap := p.Snapshot()
		back, err := calendar.RestorePattern(snap)
		if err != nil {
			t.Fatalf("RestorePattern: %v", err)
		}
		if !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Errorf("round trip changed the snapshot:\n%+v\n%+v", snap, back.Snapshot())
		}
		if back.Status() != calendar.PatternRetired || back.Version() != 2 {
			t.Errorf("status %v version %d", back.Status(), back.Version())
		}
	}
}

func TestPatternSnapshotFields(t *testing.T) {
	snap := newPattern(t, "S1", dayDef(t)).Snapshot()
	want := calendar.PatternSnapshot{
		Site: "WH1", Code: "S1", Name: "Day", Zone: "Europe/Lisbon", Weekdays: weekdays(), Start: "06:00", End: "14:00",
		Breaks: []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30}}, Status: "ACTIVE", Version: 1,
	}
	if !reflect.DeepEqual(snap, want) {
		t.Errorf("snapshot = %+v, want %+v", snap, want)
	}
	snap.Breaks[0].Minutes = 99
	snap.Weekdays[0] = time.Saturday
	if again := newPattern(t, "S1", dayDef(t)).Snapshot(); again.Breaks[0].Minutes != 30 {
		t.Error("a snapshot shares memory with its pattern")
	}
}

func TestRestorePatternRefusesBrokenSnapshots(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*calendar.PatternSnapshot)
		cause  error
	}{
		{"blank site", func(s *calendar.PatternSnapshot) { s.Site = "" }, shared.ErrInvalidSiteCode},
		{"untrimmed site", func(s *calendar.PatternSnapshot) { s.Site = " WH1" }, nil},
		{"bad code", func(s *calendar.PatternSnapshot) { s.Code = "-x" }, shared.ErrInvalidShiftCode},
		{"bad name", func(s *calendar.PatternSnapshot) { s.Name = "" }, calendar.ErrInvalidName},
		{"untrimmed name", func(s *calendar.PatternSnapshot) { s.Name = " Day" }, nil},
		{"bad zone", func(s *calendar.PatternSnapshot) { s.Zone = "Local" }, calendar.ErrInvalidZone},
		{"no weekdays", func(s *calendar.PatternSnapshot) { s.Weekdays = nil }, calendar.ErrInvalidWeekdays},
		{"unsorted weekdays", func(s *calendar.PatternSnapshot) { s.Weekdays = []time.Weekday{time.Friday, time.Monday} }, nil},
		{"duplicate weekdays", func(s *calendar.PatternSnapshot) { s.Weekdays = []time.Weekday{time.Monday, time.Monday} }, nil},
		{"bad start", func(s *calendar.PatternSnapshot) { s.Start = "6:00" }, shared.ErrInvalidTimeOfDay},
		{"bad end", func(s *calendar.PatternSnapshot) { s.End = "25:00" }, shared.ErrInvalidTimeOfDay},
		{"overnight flag disagrees", func(s *calendar.PatternSnapshot) { s.CrossesMidnight = true }, calendar.ErrInvalidWindow},
		{"too short", func(s *calendar.PatternSnapshot) { s.End = "06:10"; s.Breaks = nil }, calendar.ErrInvalidWindow},
		{"bad breaks", func(s *calendar.PatternSnapshot) { s.Breaks = []calendar.PlannedBreak{{OffsetMinutes: 0, Minutes: 1}} }, calendar.ErrInvalidBreaks},
		{"unknown status", func(s *calendar.PatternSnapshot) { s.Status = "PAUSED" }, nil},
		{"empty status", func(s *calendar.PatternSnapshot) { s.Status = "" }, nil},
		{"version zero", func(s *calendar.PatternSnapshot) { s.Version = 0 }, nil},
		{"negative version", func(s *calendar.PatternSnapshot) { s.Version = -4 }, nil},
	}
	for _, c := range cases {
		snap := newPattern(t, "S1", dayDef(t)).Snapshot()
		c.mutate(&snap)
		_, err := calendar.RestorePattern(snap)
		if !errors.Is(err, calendar.ErrInvalidSnapshot) {
			t.Errorf("%s: error = %v, want ErrInvalidSnapshot", c.name, err)
		}
		if c.cause != nil && !errors.Is(err, c.cause) {
			t.Errorf("%s: error = %v, want the cause %v too", c.name, err, c.cause)
		}
	}
}

func TestRestorePatternAcceptsTheLowestVersionAndBothStatuses(t *testing.T) {
	for _, status := range []string{"ACTIVE", "RETIRED"} {
		snap := newPattern(t, "S1", dayDef(t)).Snapshot()
		snap.Status = status
		if _, err := calendar.RestorePattern(snap); err != nil {
			t.Errorf("status %s: %v", status, err)
		}
	}
}

func TestRestoredErrorMessage(t *testing.T) {
	snap := newPattern(t, "S1", dayDef(t)).Snapshot()
	snap.Zone = "Local"
	_, err := calendar.RestorePattern(snap)
	want := "invalid snapshot: zone must be an IANA time zone name"
	if err == nil || err.Error() != want || strings.Contains(calendar.ErrInvalidSnapshot.Error(), ":") {
		t.Errorf("error = %v, want %q", err, want)
	}
	snap = newPattern(t, "S1", dayDef(t)).Snapshot()
	snap.Version = 0
	if _, err := calendar.RestorePattern(snap); err == nil || err.Error() != "invalid snapshot" {
		t.Errorf("error = %v", err)
	}
}

// A pattern snapshot owns its weekdays and breaks: editing it leaves the pattern alone.
func TestPatternSnapshotNeverSharesItsSlices(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	snap := p.Snapshot()
	snap.Weekdays[0] = time.Sunday
	snap.Breaks[0].Minutes = 99
	if p.Weekdays()[0] != time.Monday || p.Breaks()[0].Minutes != 30 {
		t.Errorf("the pattern shares its slices with the snapshot: %v %v", p.Weekdays(), p.Breaks())
	}
}
