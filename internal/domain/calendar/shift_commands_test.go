package calendar_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestRescheduleChangesTheWindowAndRaisesTheFullState(t *testing.T) {
	s := declared(t)
	s.PullEvents()
	now := monday.Add(-time.Hour)
	newStart, newEnd := monday.Add(time.Hour), mondayE.Add(time.Hour)
	br := []calendar.PlannedBreak{{OffsetMinutes: 60, Minutes: 15, Paid: true}}
	if err := s.Reschedule(now, win(newStart, newEnd), br); err != nil {
		t.Fatal(err)
	}
	if s.Version() != 2 || !s.Window().Start.Equal(newStart) || !reflect.DeepEqual(s.Breaks(), br) || s.Status() != calendar.ShiftStatusScheduled {
		t.Errorf("state: v%d %v %v", s.Version(), s.Window(), s.Breaks())
	}
	want := calendar.ShiftScheduled{
		ScheduledShiftId: shiftId1, Site: "WH1", Date: day(t, "2026-12-21"), Code: "S1", Start: newStart, End: newEnd,
		Breaks: br, PatternVersion: 0, Version: 2, OccurredAt: now,
	}
	if ev := s.PullEvents(); len(ev) != 1 || !reflect.DeepEqual(ev[0], want) {
		t.Errorf("events = %+v, want %+v", ev, want)
	}
}

func TestRescheduleChangesOnlyTheBreaksOrOnlyTheWindow(t *testing.T) {
	s := declared(t)
	if err := s.Reschedule(t0, win(monday, mondayE), nil); err != nil || s.Version() != 2 || len(s.Breaks()) != 0 {
		t.Errorf("breaks only: %v v%d %v", err, s.Version(), s.Breaks())
	}
	if err := s.Reschedule(t0, win(monday, mondayE.Add(time.Minute)), nil); err != nil || s.Version() != 3 {
		t.Errorf("end only: %v v%d", err, s.Version())
	}
	if err := s.Reschedule(t0, win(monday.Add(time.Minute), mondayE.Add(time.Minute)), nil); err != nil || s.Version() != 4 {
		t.Errorf("start only: %v v%d", err, s.Version())
	}
	if n := len(s.PullEvents()); n != 4 {
		t.Errorf("events = %d, want 4 (one per creation and change)", n)
	}
}

func TestRescheduleNoChange(t *testing.T) {
	s := declared(t)
	s.PullEvents()
	if err := s.Reschedule(t0, win(monday, mondayE), lunch()); !errors.Is(err, calendar.ErrNoChange) {
		t.Errorf("same window and breaks: %v", err)
	}
	other := win(monday.In(time.FixedZone("X", 3600)), mondayE.In(time.FixedZone("X", 3600)))
	if err := s.Reschedule(t0, other, lunch()); !errors.Is(err, calendar.ErrNoChange) {
		t.Errorf("the same instants in another offset: %v", err)
	}
	if s.Version() != 1 || s.PullEvents() != nil {
		t.Errorf("a no-op changed the shift: v%d", s.Version())
	}
	if calendar.ErrNoChange.Error() != "shift already has that window and those breaks" {
		t.Errorf("message = %q", calendar.ErrNoChange)
	}
}

func TestRescheduleAroundTheStart(t *testing.T) {
	newEnd := mondayE.Add(time.Hour)
	for _, c := range []struct {
		now time.Time
		ok  bool
	}{
		{monday.Add(-time.Hour), true},
		{monday.Add(-time.Second), true},
		{monday, false},
		{monday.Add(time.Second), false},
		{mondayE.Add(time.Hour), false},
	} {
		s := declared(t)
		err := s.Reschedule(c.now, win(monday, newEnd), lunch())
		if c.ok && err != nil || !c.ok && !errors.Is(err, calendar.ErrShiftStarted) {
			t.Errorf("now %v: error = %v, want ok=%v", c.now, err, c.ok)
		}
	}
	if calendar.ErrShiftStarted.Error() != "shift has already started" {
		t.Errorf("message = %q", calendar.ErrShiftStarted)
	}
}

func TestRescheduleRefusals(t *testing.T) {
	now := monday.Add(-time.Hour)
	nextDay := win(monday.Add(24*time.Hour), mondayE.Add(24*time.Hour))
	cases := []struct {
		name    string
		w       calendar.Window
		breaks  []calendar.PlannedBreak
		wantErr error
	}{
		{"another day", nextDay, lunch(), calendar.ErrShiftDateChanged},
		{"the day before", win(monday.Add(-24*time.Hour), mondayE.Add(-24*time.Hour)), lunch(), calendar.ErrShiftDateChanged},
		{"end before start", win(monday, monday.Add(-time.Hour)), nil, calendar.ErrInvalidWindow},
		{"29 minutes", win(monday, monday.Add(29*time.Minute)), nil, calendar.ErrInvalidWindow},
		{"seconds", win(monday, mondayE.Add(time.Second)), nil, calendar.ErrInvalidWindow},
		{"a break past the end", win(monday, mondayE), []calendar.PlannedBreak{{OffsetMinutes: 460, Minutes: 30}}, calendar.ErrInvalidBreaks},
		{"zero window", calendar.Window{}, nil, calendar.ErrInvalidWindow},
	}
	for _, c := range cases {
		s := declared(t)
		s.PullEvents()
		before := s.Snapshot()
		if err := s.Reschedule(now, c.w, c.breaks); !errors.Is(err, c.wantErr) {
			t.Errorf("%s: error = %v, want %v", c.name, err, c.wantErr)
		}
		if !reflect.DeepEqual(before, s.Snapshot()) || s.PullEvents() != nil {
			t.Errorf("%s: a refused Reschedule changed the shift", c.name)
		}
	}
	want := "a shift never moves to another day: cancel it and schedule another"
	if calendar.ErrShiftDateChanged.Error() != want {
		t.Errorf("message = %q", calendar.ErrShiftDateChanged)
	}
}

func TestRescheduleRefusedOnACancelledShiftBeforeAnyOtherCheck(t *testing.T) {
	s := declared(t)
	reason, _ := shared.NewReasonCode("SITE_CLOSED")
	if err := s.Cancel(t0, reason); err != nil {
		t.Fatal(err)
	}
	if err := s.Reschedule(monday.Add(time.Hour), win(monday, mondayE), lunch()); !errors.Is(err, calendar.ErrShiftCancelled) {
		t.Errorf("error = %v, want ErrShiftCancelled even after the start", err)
	}
	if calendar.ErrShiftCancelled.Error() != "shift is cancelled" {
		t.Errorf("message = %q", calendar.ErrShiftCancelled)
	}
}

func TestCancel(t *testing.T) {
	s := declared(t)
	s.PullEvents()
	reason, _ := shared.NewReasonCode("SITE_CLOSED")
	if err := s.Cancel(t0, reason); err != nil {
		t.Fatal(err)
	}
	if s.Status() != calendar.ShiftStatusCancelled || s.CancelReason() != reason || s.Version() != 2 {
		t.Errorf("state: %v %q v%d", s.Status(), s.CancelReason(), s.Version())
	}
	want := calendar.ShiftCancelled{
		ScheduledShiftId: shiftId1, Site: "WH1", Date: day(t, "2026-12-21"), Code: "S1", Reason: reason, Version: 2, OccurredAt: t0,
	}
	if ev := s.PullEvents(); len(ev) != 1 || !reflect.DeepEqual(ev[0], want) || ev[0].EventName() != "ShiftCancelled" {
		t.Errorf("events = %+v, want %+v", ev, want)
	}
	if err := s.Cancel(t0, reason); !errors.Is(err, calendar.ErrAlreadyCancelled) || s.Version() != 2 || s.PullEvents() != nil {
		t.Errorf("second Cancel: %v v%d", err, s.Version())
	}
	if calendar.ErrAlreadyCancelled.Error() != "shift is already cancelled" {
		t.Errorf("message = %q", calendar.ErrAlreadyCancelled)
	}
}

func TestCancelAroundTheEnd(t *testing.T) {
	reason, _ := shared.NewReasonCode("NO_SHOW")
	for _, c := range []struct {
		name string
		now  time.Time
		ok   bool
	}{
		{"before the start", monday.Add(-time.Hour), true},
		{"under way", monday.Add(time.Hour), true},
		{"at the start", monday, true},
		{"one second before the end", mondayE.Add(-time.Second), true},
		{"exactly at the end", mondayE, false},
		{"one second after the end", mondayE.Add(time.Second), false},
	} {
		s := declared(t)
		err := s.Cancel(c.now, reason)
		if c.ok && err != nil || !c.ok && !errors.Is(err, calendar.ErrShiftEnded) {
			t.Errorf("%s: error = %v, want ok=%v", c.name, err, c.ok)
		}
		if !c.ok && (s.Status() != calendar.ShiftStatusScheduled || s.Version() != 1) {
			t.Errorf("%s: a refused Cancel changed the shift", c.name)
		}
	}
	if calendar.ErrShiftEnded.Error() != "shift has already ended" {
		t.Errorf("message = %q", calendar.ErrShiftEnded)
	}
}

func TestCancelRefusesAnInvalidReason(t *testing.T) {
	for _, reason := range []shared.ReasonCode{"", "x", "lower", "A B"} {
		s := declared(t)
		if err := s.Cancel(t0, reason); !errors.Is(err, shared.ErrInvalidReasonCode) || s.Version() != 1 {
			t.Errorf("reason %q: %v", reason, err)
		}
	}
}

// A change of the breaks alone, with the same count, is an effective change: the version goes up and one
// event is raised. Offset, length and the paid flag each count.
func TestRescheduleWithOnlyDifferentBreaksOfTheSameCountIsAChange(t *testing.T) {
	for _, c := range []struct {
		name   string
		breaks []calendar.PlannedBreak
	}{
		{"paid flag only", []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30, Paid: true}}},
		{"offset only", []calendar.PlannedBreak{{OffsetMinutes: 180, Minutes: 30}}},
		{"minutes only", []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 45}}},
	} {
		s := declared(t)
		s.PullEvents()
		if err := s.Reschedule(t0, win(monday, mondayE), c.breaks); err != nil {
			t.Errorf("%s: error = %v, want a change", c.name, err)
			continue
		}
		ev := s.PullEvents()
		if s.Version() != 2 || len(ev) != 1 || ev[0].(calendar.ShiftScheduled).Breaks[0] != c.breaks[0] || ev[0].(calendar.ShiftScheduled).Version != 2 {
			t.Errorf("%s: v%d events %+v", c.name, s.Version(), ev)
		}
	}
}

// The local date compares year, month and day: the same day number in another month or year is another day.
func TestAShiftNeverMovesToTheSameDayNumberOfAnotherMonthOrYear(t *testing.T) {
	site, code, id := mustSite(t), mustCode(t, "S1"), sid(t, shiftId1)
	for _, c := range []struct{ name, start string }{
		{"previous month", "2026-11-21T08:00:00Z"},
		{"next year", "2027-12-21T08:00:00Z"},
		{"previous year", "2025-12-21T08:00:00Z"},
	} {
		start, err := time.Parse(time.RFC3339, c.start)
		if err != nil {
			t.Fatal(err)
		}
		w := win(start, start.Add(8*time.Hour))
		if _, err := calendar.DeclareShift(t0, id, site, day(t, "2026-12-21"), code, w, nil); !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("DeclareShift %s: error = %v, want ErrInvalidWindow", c.name, err)
		}
		s := declared(t)
		if err := s.Reschedule(t0, w, lunch()); !errors.Is(err, calendar.ErrShiftDateChanged) {
			t.Errorf("Reschedule %s: error = %v, want ErrShiftDateChanged", c.name, err)
		}
	}
}
