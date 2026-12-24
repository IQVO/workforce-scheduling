package rules_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestSnapshotFieldsAndRoundTrip(t *testing.T) {
	p := defined(t)
	later := t0.Add(48 * time.Hour)
	next := rules.Rules{MaxShiftMinutes: 960, MinRestMinutes: 2880, MaxWeeklyMinutes: 10080, MaxConsecutiveDays: 31, PublishNoticeDays: 60}
	if err := p.Change(next, later); err != nil {
		t.Fatal(err)
	}
	want := rules.Snapshot{
		Site: "WH1", MaxShiftMinutes: 960, MinRestMinutes: 2880, MaxWeeklyMinutes: 10080, MaxConsecutiveDays: 31, PublishNoticeDays: 60,
		Version: 2, DefinedAt: t0, UpdatedAt: later,
	}
	snap := p.Snapshot()
	if !reflect.DeepEqual(snap, want) {
		t.Fatalf("snapshot = %+v, want %+v", snap, want)
	}
	back, err := rules.Restore(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Snapshot(), snap) || back.PullEvents() != nil {
		t.Fatalf("round trip changed the policy or restored pending events: %+v", back.Snapshot())
	}
}

func TestRestoreAcceptsBothBounds(t *testing.T) {
	for _, r := range []rules.Rules{
		{MaxShiftMinutes: 60, MinRestMinutes: 0, MaxWeeklyMinutes: 60, MaxConsecutiveDays: 1, PublishNoticeDays: 0},
		{MaxShiftMinutes: 960, MinRestMinutes: 2880, MaxWeeklyMinutes: 10080, MaxConsecutiveDays: 31, PublishNoticeDays: 60},
	} {
		snap := rules.Snapshot{
			Site: "WH1", MaxShiftMinutes: r.MaxShiftMinutes, MinRestMinutes: r.MinRestMinutes, MaxWeeklyMinutes: r.MaxWeeklyMinutes,
			MaxConsecutiveDays: r.MaxConsecutiveDays, PublishNoticeDays: r.PublishNoticeDays, Version: 1, DefinedAt: t0, UpdatedAt: t0,
		}
		if _, err := rules.Restore(snap); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

func TestRestoreRefusals(t *testing.T) {
	good := defined(t).Snapshot()
	for _, c := range []struct {
		name  string
		edit  func(*rules.Snapshot)
		cause error // nil: the bare sentinel
	}{
		{"blank site", func(s *rules.Snapshot) { s.Site = "" }, shared.ErrInvalidSiteCode},
		{"site with a control character", func(s *rules.Snapshot) { s.Site = "A\x00" }, shared.ErrInvalidSiteCode},
		{"shift below range", func(s *rules.Snapshot) { s.MaxShiftMinutes = 59 }, rules.ErrInvalidMaxShiftMinutes},
		{"shift above range", func(s *rules.Snapshot) { s.MaxShiftMinutes = 961 }, rules.ErrInvalidMaxShiftMinutes},
		{"rest below range", func(s *rules.Snapshot) { s.MinRestMinutes = -1 }, rules.ErrInvalidMinRestMinutes},
		{"rest above range", func(s *rules.Snapshot) { s.MinRestMinutes = 2881 }, rules.ErrInvalidMinRestMinutes},
		{"weekly above range", func(s *rules.Snapshot) { s.MaxWeeklyMinutes = 10081 }, rules.ErrInvalidMaxWeeklyMinutes},
		{"weekly below shift", func(s *rules.Snapshot) { s.MaxWeeklyMinutes = 599 }, rules.ErrWeeklyBelowShift},
		{"days below range", func(s *rules.Snapshot) { s.MaxConsecutiveDays = 0 }, rules.ErrInvalidMaxConsecutiveDays},
		{"days above range", func(s *rules.Snapshot) { s.MaxConsecutiveDays = 32 }, rules.ErrInvalidMaxConsecutiveDays},
		{"notice below range", func(s *rules.Snapshot) { s.PublishNoticeDays = -1 }, rules.ErrInvalidPublishNoticeDays},
		{"notice above range", func(s *rules.Snapshot) { s.PublishNoticeDays = 61 }, rules.ErrInvalidPublishNoticeDays},
		{"version zero", func(s *rules.Snapshot) { s.Version = 0 }, nil},
		{"version negative", func(s *rules.Snapshot) { s.Version = -3 }, nil},
		{"no defined-at", func(s *rules.Snapshot) { s.DefinedAt = time.Time{} }, nil},
		{"updated before defined", func(s *rules.Snapshot) { s.UpdatedAt = s.DefinedAt.Add(-time.Nanosecond) }, nil},
	} {
		snap := good
		c.edit(&snap)
		p, err := rules.Restore(snap)
		if p != nil || !errors.Is(err, rules.ErrInvalidSnapshot) {
			t.Errorf("%s: %v, %v", c.name, p, err)
			continue
		}
		if c.cause != nil && !errors.Is(err, c.cause) {
			t.Errorf("%s: %v does not wrap %v", c.name, err, c.cause)
		}
	}
	// Updated at exactly the defined-at is fine.
	snap := good
	snap.UpdatedAt = snap.DefinedAt
	if _, err := rules.Restore(snap); err != nil {
		t.Errorf("updated at defined-at: %v", err)
	}
}
