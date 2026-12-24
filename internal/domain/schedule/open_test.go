package schedule_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func isErr(got, want error) bool { return errors.Is(got, want) }

func TestOpenStartsADraftAtVersionOneWithNoEvent(t *testing.T) {
	s, err := schedule.Open(key(t), t0)
	must(t, err)
	if s.Status() != schedule.StatusDraft || s.Version() != 1 || s.LateChanges() != 0 || len(s.Entries()) != 0 {
		t.Fatalf("opened schedule: %+v", s.Snapshot())
	}
	if !s.OpenedAt().Equal(t0) || !s.UpdatedAt().Equal(t0) || !s.PublishedAt().IsZero() {
		t.Fatalf("instants %v %v %v", s.OpenedAt(), s.UpdatedAt(), s.PublishedAt())
	}
	if s.Key() != key(t) || len(s.PullEvents()) != 0 {
		t.Fatalf("key %v, events %v", s.Key(), s.PullEvents())
	}
}

func TestOpenRefusesWhatIsNotAPeriodOfASite(t *testing.T) {
	from := day(t, "2026-12-21")
	for name, tc := range map[string]struct {
		key schedule.ScheduleKey
		now time.Time
		err error
	}{
		"forty-two days":        {schedule.ScheduleKey{Site: site, From: from, To: from.AddDays(41)}, t0, nil},
		"forty-three days":      {schedule.ScheduleKey{Site: site, From: from, To: from.AddDays(42)}, t0, schedule.ErrInvalidPeriod},
		"one day":               {schedule.ScheduleKey{Site: site, From: from, To: from}, t0, nil},
		"ends before it starts": {schedule.ScheduleKey{Site: site, From: from, To: from.AddDays(-1)}, t0, schedule.ErrInvalidPeriod},
		"no site":               {schedule.ScheduleKey{From: from, To: from}, t0, shared.ErrInvalidSiteCode},
		"untrimmed site":        {schedule.ScheduleKey{Site: " WH1", From: from, To: from}, t0, shared.ErrInvalidSiteCode},
		"zero start":            {schedule.ScheduleKey{Site: site, To: from}, t0, shared.ErrInvalidLocalDate},
		"zero end":              {schedule.ScheduleKey{Site: site, From: from}, t0, shared.ErrInvalidLocalDate},
		"no time":               {schedule.ScheduleKey{Site: site, From: from, To: from}, time.Time{}, schedule.ErrInvalidInstant},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := schedule.Open(tc.key, tc.now)
			if tc.err == nil {
				must(t, err)
				if s == nil {
					t.Fatal("no schedule")
				}
				return
			}
			assertErr(t, err, tc.err)
			if s != nil {
				t.Fatal("a refused open returned a schedule")
			}
		})
	}
}

func TestKeyContainsBothEndsAndTellsItsText(t *testing.T) {
	k := key(t)
	for date, want := range map[string]bool{"2026-12-20": false, "2026-12-21": true, "2027-01-17": true, "2027-01-18": false} {
		if got := k.Contains(day(t, date)); got != want {
			t.Fatalf("Contains(%s) = %v", date, got)
		}
	}
	if k.String() != "WH1/2026-12-21/2027-01-17" {
		t.Fatalf("String = %q", k.String())
	}
}

func TestARefusalNamesTheRuleAndTheNumbers(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	s := w.open()
	must(t, s.Assign(put(a, w.shift("2026-12-21", "08:00", "16:00")), w.facts, t0))
	err := s.Assign(put(a, w.shift("2026-12-22", "02:59", "09:30")), w.facts, t0)
	want := "less than the minimum rest lies between two shifts of the associate: 659 minutes of rest to the nearest shift, the site requires 660"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
