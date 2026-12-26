package timeoff_test

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

const (
	id1 timeoff.Id = "0194f5a0-7c3e-7a11-8b22-3c4d5e6f7a81"
)

// tb is what the helpers need of a test: both *testing.T and *rapid.T have it.
type tb interface {
	Helper()
	Fatalf(format string, args ...any)
}

var t0 = time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)

func date(y int, m time.Month, d int) shared.LocalDate {
	return shared.LocalDate{Year: y, Month: m, Day: d}
}

func mustWindow(t tb, start, end time.Time) timeoff.Window {
	t.Helper()
	w, err := timeoff.InstantWindow(start, end)
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	return w
}

// week is a window of seven days from the 7th of December 2026, UTC.
func week(t tb) timeoff.Window {
	return mustWindow(t, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
}

func submit(t tb) *timeoff.Request {
	t.Helper()
	r, err := timeoff.Submit(id1, "WH1", "assoc-1", week(t), timeoff.ReasonAnnualLeave, t0)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return r
}

// inState brings a fresh request to the state by the legal commands, each a minute after the one before.
func inState(t tb, s timeoff.State) *timeoff.Request {
	t.Helper()
	r := submit(t)
	at := t0
	step := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		at = at.Add(time.Minute)
	}
	switch s {
	case timeoff.StateApproved:
		step(r.Approve(timeoff.Facts{}, at.Add(time.Minute)))
	case timeoff.StateDeclined:
		step(r.Decline(at.Add(time.Minute)))
	case timeoff.StateCancelled:
		step(r.Cancel(at.Add(time.Minute)))
	}
	r.PullEvents()
	return r
}
