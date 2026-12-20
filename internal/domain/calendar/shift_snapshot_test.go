package calendar_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestShiftSnapshotRoundTrip(t *testing.T) {
	scheduled := declared(t)
	cancelled := declared(t)
	if err := cancelled.Cancel(t0, "NO_SHOW"); err != nil {
		t.Fatal(err)
	}
	piece, err := calendar.ScheduleFromPattern(t0, sid(t, shiftId2), newPattern(t, "N1", nightDef(t)), day(t, "2026-12-21"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*calendar.ScheduledShift{scheduled, cancelled, piece} {
		snap := s.Snapshot()
		back, err := calendar.RestoreShift(snap)
		if err != nil {
			t.Fatalf("RestoreShift: %v", err)
		}
		if !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Errorf("round trip changed the snapshot:\n%+v\n%+v", snap, back.Snapshot())
		}
		if back.PullEvents() != nil {
			t.Error("a restored shift has no pending events")
		}
	}
}

func TestShiftSnapshotFields(t *testing.T) {
	want := calendar.ShiftSnapshot{
		Id: shiftId1, Site: "WH1", Date: "2026-12-21", Code: "S1", Start: monday, End: mondayE, Breaks: lunch(),
		Status: "SCHEDULED", PatternVersion: 0, Version: 1,
	}
	if got := declared(t).Snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot = %+v, want %+v", got, want)
	}
	s := declared(t)
	if err := s.Cancel(t0, "NO_SHOW"); err != nil {
		t.Fatal(err)
	}
	if snap := s.Snapshot(); snap.Status != "CANCELLED" || snap.CancelReason != "NO_SHOW" || snap.Version != 2 {
		t.Errorf("cancelled snapshot = %+v", snap)
	}
}

func TestRestoreShiftRefusals(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*calendar.ShiftSnapshot)
		cause  error
	}{
		{"bad id", func(s *calendar.ShiftSnapshot) { s.Id = "x" }, shared.ErrInvalidScheduledShiftId},
		{"bad site", func(s *calendar.ShiftSnapshot) { s.Site = "" }, shared.ErrInvalidSiteCode},
		{"untrimmed site", func(s *calendar.ShiftSnapshot) { s.Site = " WH1" }, shared.ErrInvalidSiteCode},
		{"bad code", func(s *calendar.ShiftSnapshot) { s.Code = "" }, shared.ErrInvalidShiftCode},
		{"bad date text", func(s *calendar.ShiftSnapshot) { s.Date = "2026-13-01" }, shared.ErrInvalidLocalDate},
		{"date not the start date", func(s *calendar.ShiftSnapshot) { s.Date = "2026-12-22" }, calendar.ErrInvalidWindow},
		{"end before start", func(s *calendar.ShiftSnapshot) { s.End = s.Start.Add(-time.Hour) }, calendar.ErrInvalidWindow},
		{"too long", func(s *calendar.ShiftSnapshot) { s.End = s.Start.Add(961 * time.Minute) }, calendar.ErrInvalidWindow},
		{"bad breaks", func(s *calendar.ShiftSnapshot) { s.Breaks = []calendar.PlannedBreak{{OffsetMinutes: 0, Minutes: 1}} }, calendar.ErrInvalidBreaks},
		{"unknown status", func(s *calendar.ShiftSnapshot) { s.Status = "DONE" }, nil},
		{"empty status", func(s *calendar.ShiftSnapshot) { s.Status = "" }, nil},
		{"scheduled with a reason", func(s *calendar.ShiftSnapshot) { s.CancelReason = "NO_SHOW" }, nil},
		{"version zero", func(s *calendar.ShiftSnapshot) { s.Version = 0 }, nil},
		{"negative pattern version", func(s *calendar.ShiftSnapshot) { s.PatternVersion = -1 }, nil},
		{"cancelled without a reason", func(s *calendar.ShiftSnapshot) { s.Status, s.Version = "CANCELLED", 2 }, nil},
		{"cancelled with a bad reason", func(s *calendar.ShiftSnapshot) { s.Status, s.CancelReason, s.Version = "CANCELLED", "no", 2 }, nil},
		{"cancelled at version one", func(s *calendar.ShiftSnapshot) { s.Status, s.CancelReason = "CANCELLED", "NO_SHOW" }, nil},
	}
	for _, c := range cases {
		snap := declared(t).Snapshot()
		c.mutate(&snap)
		_, err := calendar.RestoreShift(snap)
		if !errors.Is(err, calendar.ErrInvalidSnapshot) {
			t.Errorf("%s: error = %v, want ErrInvalidSnapshot", c.name, err)
		}
		if c.cause != nil && !errors.Is(err, c.cause) {
			t.Errorf("%s: error = %v, want the cause %v too", c.name, err, c.cause)
		}
	}
}

func TestRestoreShiftAcceptsBoundaryVersions(t *testing.T) {
	snap := declared(t).Snapshot()
	snap.Status, snap.CancelReason, snap.Version = "CANCELLED", "NO_SHOW", 2
	if _, err := calendar.RestoreShift(snap); err != nil {
		t.Errorf("a cancelled shift at version 2: %v", err)
	}
	snap = declared(t).Snapshot()
	snap.PatternVersion = 1
	if _, err := calendar.RestoreShift(snap); err != nil {
		t.Errorf("pattern version 1: %v", err)
	}
}

func TestRestoreShiftErrorMessages(t *testing.T) {
	snap := declared(t).Snapshot()
	snap.Id = "x"
	_, err := calendar.RestoreShift(snap)
	if err == nil || err.Error() != "invalid snapshot: scheduled shift id must be a canonical lower-case version 7 uuid" {
		t.Errorf("error = %v", err)
	}
	snap = declared(t).Snapshot()
	snap.Version = 0
	if _, err := calendar.RestoreShift(snap); err == nil || err.Error() != "invalid snapshot" {
		t.Errorf("error = %v", err)
	}
}

// Reschedule, Snapshot and RestoreShift each keep their own copy of the breaks.
func TestShiftNeverSharesBreaksWithTheCallerOrItsSnapshot(t *testing.T) {
	s := declared(t)
	br := []calendar.PlannedBreak{{OffsetMinutes: 60, Minutes: 15}}
	if err := s.Reschedule(t0, win(monday, mondayE), br); err != nil {
		t.Fatal(err)
	}
	br[0].Minutes = 99
	if s.Breaks()[0].Minutes != 15 {
		t.Errorf("Reschedule kept the caller's slice: %v", s.Breaks())
	}
	snap := s.Snapshot()
	snap.Breaks[0].Minutes = 98
	if s.Breaks()[0].Minutes != 15 {
		t.Errorf("Snapshot shares the breaks: %v", s.Breaks())
	}
	snap = s.Snapshot()
	back, err := calendar.RestoreShift(snap)
	if err != nil {
		t.Fatal(err)
	}
	snap.Breaks[0].Minutes = 97
	if back.Breaks()[0].Minutes != 15 {
		t.Errorf("RestoreShift keeps the snapshot's slice: %v", back.Breaks())
	}
}
