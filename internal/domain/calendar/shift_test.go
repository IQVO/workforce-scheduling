package calendar_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var (
	t0      = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	monday  = time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	mondayE = time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
)

func win(start, end time.Time) calendar.Window { return calendar.Window{Start: start, End: end} }

func lunch() []calendar.PlannedBreak {
	return []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30}}
}

// declared is a one-off shift on Monday 2026-12-21, 08:00-16:00 UTC, with one break.
func declared(t tb) *calendar.ScheduledShift {
	t.Helper()
	s, err := calendar.DeclareShift(t0, sid(t, shiftId1), mustSite(t), day(t, "2026-12-21"), mustCode(t, "S1"), win(monday, mondayE), lunch())
	if err != nil {
		t.Fatalf("DeclareShift: %v", err)
	}
	return s
}

func TestDeclareShift(t *testing.T) {
	s := declared(t)
	if s.Id() != shiftId1 || s.Site() != "WH1" || s.Code() != "S1" || s.Date().String() != "2026-12-21" {
		t.Errorf("identity: %v %v %v %v", s.Id(), s.Site(), s.Code(), s.Date())
	}
	if w := s.Window(); !w.Start.Equal(monday) || !w.End.Equal(mondayE) {
		t.Errorf("window = %v", w)
	}
	if s.Status() != calendar.ShiftStatusScheduled || s.Version() != 1 || s.PatternVersion() != 0 || s.CancelReason() != "" {
		t.Errorf("state: %v v%d pv%d reason %q", s.Status(), s.Version(), s.PatternVersion(), s.CancelReason())
	}
	if !reflect.DeepEqual(s.Breaks(), lunch()) {
		t.Errorf("breaks = %v", s.Breaks())
	}
	assertDeclaredEvent(t, s)
}

func assertDeclaredEvent(t *testing.T, s *calendar.ScheduledShift) {
	t.Helper()
	want := calendar.ShiftScheduled{
		ScheduledShiftId: shiftId1, Site: "WH1", Date: day(t, "2026-12-21"), Code: "S1", Start: monday, End: mondayE,
		Breaks: lunch(), PatternVersion: 0, Version: 1, OccurredAt: t0,
	}
	events := s.PullEvents()
	if len(events) != 1 || !reflect.DeepEqual(events[0], want) || events[0].EventName() != "ShiftScheduled" {
		t.Errorf("events = %+v, want %+v", events, want)
	}
	if again := s.PullEvents(); again != nil {
		t.Errorf("a second PullEvents = %v, want nil", again)
	}
}

func TestShiftKeepsItsOwnBreaks(t *testing.T) {
	br := lunch()
	s, err := calendar.DeclareShift(t0, sid(t, shiftId1), mustSite(t), day(t, "2026-12-21"), mustCode(t, "S1"), win(monday, mondayE), br)
	if err != nil {
		t.Fatal(err)
	}
	br[0].Minutes = 99
	s.Breaks()[0].Minutes = 77
	ev := s.PullEvents()[0].(calendar.ShiftScheduled)
	ev.Breaks[0].Minutes = 55
	if s.Breaks()[0].Minutes != 30 || s.Snapshot().Breaks[0].Minutes != 30 {
		t.Errorf("the shift shares its breaks: %v", s.Breaks())
	}
}

func TestDeclareShiftRefusals(t *testing.T) {
	site, code, id, date := mustSite(t), mustCode(t, "S1"), sid(t, shiftId1), day(t, "2026-12-21")
	at := func(h, m int) time.Time { return time.Date(2026, 12, 21, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name    string
		id      shared.ScheduledShiftId
		site    shared.SiteCode
		code    shared.ShiftCode
		date    shared.LocalDate
		w       calendar.Window
		breaks  []calendar.PlannedBreak
		wantErr error
	}{
		{"bad id", "x", site, code, date, win(monday, mondayE), nil, shared.ErrInvalidScheduledShiftId},
		{"bad site", id, "", code, date, win(monday, mondayE), nil, shared.ErrInvalidSiteCode},
		{"bad code", id, site, "", date, win(monday, mondayE), nil, shared.ErrInvalidShiftCode},
		{"bad date", id, site, code, shared.LocalDate{}, win(monday, mondayE), nil, shared.ErrInvalidLocalDate},
		{"zero window", id, site, code, date, calendar.Window{}, nil, calendar.ErrInvalidWindow},
		{"end equals start", id, site, code, date, win(at(8, 0), at(8, 0)), nil, calendar.ErrInvalidWindow},
		{"end before start", id, site, code, date, win(at(8, 0), at(7, 0)), nil, calendar.ErrInvalidWindow},
		{"29 minutes", id, site, code, date, win(at(8, 0), at(8, 29)), nil, calendar.ErrInvalidWindow},
		{"961 minutes", id, site, code, date, win(at(0, 0), at(16, 1)), nil, calendar.ErrInvalidWindow},
		{"start with seconds", id, site, code, date, win(monday.Add(time.Second), mondayE), nil, calendar.ErrInvalidWindow},
		{"end with seconds", id, site, code, date, win(monday, mondayE.Add(time.Second)), nil, calendar.ErrInvalidWindow},
		{"start with nanoseconds", id, site, code, date, win(monday.Add(time.Nanosecond), mondayE), nil, calendar.ErrInvalidWindow},
		{"end with nanoseconds", id, site, code, date, win(monday, mondayE.Add(time.Nanosecond)), nil, calendar.ErrInvalidWindow},
		{"starts on another date", id, site, code, day(t, "2026-12-22"), win(monday, mondayE), nil, calendar.ErrInvalidWindow},
		{"starts the day before", id, site, code, day(t, "2026-12-20"), win(monday, mondayE), nil, calendar.ErrInvalidWindow},
		{"break past the end", id, site, code, date, win(monday, mondayE), []calendar.PlannedBreak{{OffsetMinutes: 451, Minutes: 30}}, calendar.ErrInvalidBreaks},
		{"five breaks", id, site, code, date, win(monday, mondayE), []calendar.PlannedBreak{{0, 10, false}, {20, 10, false}, {40, 10, false}, {60, 10, false}, {80, 10, false}}, calendar.ErrInvalidBreaks},
	}
	for _, c := range cases {
		s, err := calendar.DeclareShift(t0, c.id, c.site, c.date, c.code, c.w, c.breaks)
		if s != nil || !errors.Is(err, c.wantErr) {
			t.Errorf("%s: got %v, %v; want %v", c.name, s, err, c.wantErr)
		}
	}
}

func TestDeclareShiftLengthBoundaries(t *testing.T) {
	site, code, id, date := mustSite(t), mustCode(t, "S1"), sid(t, shiftId1), day(t, "2026-12-21")
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for minutes, ok := range map[int]bool{29: false, 30: true, 31: true, 959: true, 960: true, 961: false} {
		_, err := calendar.DeclareShift(t0, id, site, date, code, win(start, start.Add(time.Duration(minutes)*time.Minute)), nil)
		if ok != (err == nil) || (!ok && !errors.Is(err, calendar.ErrInvalidWindow)) {
			t.Errorf("%d minutes: error = %v, want ok=%v", minutes, err, ok)
		}
	}
}

func TestDeclareShiftDateIsTheLocalDateInTheOffsetOfStart(t *testing.T) {
	zone := time.FixedZone("X", -3*3600)
	start := time.Date(2026, 12, 21, 22, 0, 0, 0, zone) // 2026-12-22 01:00 UTC
	end := time.Date(2026, 12, 22, 6, 0, 0, 0, zone)
	site, code, id := mustSite(t), mustCode(t, "N1"), sid(t, shiftId1)
	if _, err := calendar.DeclareShift(t0, id, site, day(t, "2026-12-21"), code, win(start, end), nil); err != nil {
		t.Errorf("the local date: %v", err)
	}
	if _, err := calendar.DeclareShift(t0, id, site, day(t, "2026-12-22"), code, win(start, end), nil); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("the UTC date: %v", err)
	}
}

func TestScheduleFromPattern(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	s, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-12-21"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Site() != "WH1" || s.Code() != "S1" || s.Date().String() != "2026-12-21" || s.PatternVersion() != 1 {
		t.Errorf("fields: %v %v %v pv%d", s.Site(), s.Code(), s.Date(), s.PatternVersion())
	}
	if w := s.Window(); w.Start.Format(time.RFC3339) != "2026-12-21T06:00:00Z" || w.End.Format(time.RFC3339) != "2026-12-21T14:00:00Z" {
		t.Errorf("window = %v", w)
	}
	if !reflect.DeepEqual(s.Breaks(), p.Breaks()) {
		t.Errorf("breaks = %v", s.Breaks())
	}
	ev := s.PullEvents()
	if len(ev) != 1 || ev[0].(calendar.ShiftScheduled).PatternVersion != 1 || ev[0].(calendar.ShiftScheduled).OccurredAt != t0 {
		t.Errorf("events = %+v", ev)
	}
}

func TestScheduleFromPatternRecordsTheCurrentPatternVersion(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if err := p.Redefine(nightDef(t)); err != nil {
		t.Fatal(err)
	}
	s, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId2), p, day(t, "2026-12-21"))
	if err != nil || s.PatternVersion() != 2 || !s.Window().End.After(s.Window().Start.Add(7*time.Hour)) {
		t.Errorf("after Redefine: %v %v", s, err)
	}
}

func TestScheduleFromPatternRefusesNoPattern(t *testing.T) {
	s, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), nil, day(t, "2026-12-21"))
	if s != nil || !errors.Is(err, calendar.ErrInvalidPattern) {
		t.Errorf("a nil pattern: %v, %v", s, err)
	}
	if calendar.ErrInvalidPattern.Error() != "a shift pattern is required" {
		t.Errorf("message = %q", calendar.ErrInvalidPattern)
	}
}

func TestScheduleFromPatternRefusals(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if _, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-12-20")); !errors.Is(err, calendar.ErrPatternDoesNotRun) {
		t.Errorf("a Sunday: %v", err)
	}
	if _, err := calendar.ScheduleFromPattern(t0, "bad", p, day(t, "2026-12-21")); !errors.Is(err, shared.ErrInvalidScheduledShiftId) {
		t.Errorf("a bad id: %v", err)
	}
	if err := p.Retire(); err != nil {
		t.Fatal(err)
	}
	if _, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-12-21")); !errors.Is(err, calendar.ErrPatternRetired) {
		t.Errorf("a retired pattern: %v", err)
	}
}

func TestScheduleFromPatternChecksBreaksAgainstTheRealLength(t *testing.T) {
	def := calendar.PatternDefinition{
		Name: "Edge", Zone: "Europe/Lisbon", Weekdays: []time.Weekday{time.Sunday, time.Saturday},
		Start: tod(t, "00:30"), End: tod(t, "02:30"),
		Breaks: []calendar.PlannedBreak{{OffsetMinutes: 90, Minutes: 30}},
	}
	p := newPattern(t, "E1", def)
	if _, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-03-28")); err != nil {
		t.Errorf("a plain day: %v", err)
	}
	// On the spring forward day the real length is 60 minutes: the break ends past it.
	if _, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-03-29")); !errors.Is(err, calendar.ErrInvalidBreaks) {
		t.Errorf("the spring forward day: %v", err)
	}
}

func TestScheduleFromNightPatternKeepsTheStartDate(t *testing.T) {
	p := newPattern(t, "N1", nightDef(t))
	s, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId1), p, day(t, "2026-12-21"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Date().String() != "2026-12-21" || s.Window().End.Format(time.RFC3339) != "2026-12-22T06:00:00Z" {
		t.Errorf("date %v window %v", s.Date(), s.Window())
	}
}
