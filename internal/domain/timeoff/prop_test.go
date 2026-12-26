package timeoff_test

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// model is the state machine written here without the production code: the legal transitions are the four of the table, the
// version is one plus the decisions taken and no more than one approval can happen.
type model struct {
	state     timeoff.State
	version   int64
	approvals int
}

// apply runs a decision on the request and on the model and compares what each says.
func (m *model) apply(t *rapid.T, r *timeoff.Request, d decision, at time.Time) {
	before := r.Snapshot()
	err := d.run(r, at)
	events := r.PullEvents()
	if legalTransitions[[2]timeoff.State{m.state, d.to}] {
		if err != nil {
			t.Fatalf("%s to %s refused: %v", m.state, d.to, err)
		}
		m.state, m.version = d.to, m.version+1
		if d.to == timeoff.StateApproved {
			m.approvals++
		}
	} else if !errors.Is(err, timeoff.ErrIllegalTransition) || r.Snapshot() != before {
		t.Fatalf("%s to %s: err = %v, changed = %v", m.state, d.to, err, r.Snapshot() != before)
	}
	wantEvents := 0
	if err == nil && d.to == timeoff.StateApproved {
		wantEvents = 1
	}
	if len(events) != wantEvents {
		t.Fatalf("%d events after %s to %s, want %d", len(events), m.state, d.to, wantEvents)
	}
}

func (m *model) agrees(t *rapid.T, r *timeoff.Request) {
	if r.State() != m.state || int64(r.Version()) != m.version || r.Blocks() != (m.state == timeoff.StateApproved) || m.approvals > 1 {
		t.Fatalf("state %s version %d, model %s version %d, approvals %d", r.State(), r.Version(), m.state, m.version, m.approvals)
	}
	back, err := timeoff.Restore(r.Snapshot())
	if err != nil || back.Snapshot() != r.Snapshot() {
		t.Fatalf("snapshot does not restore: %v", err)
	}
}

// TestPropTheStateMachineHoldsWhateverTheCommands drives a request with any sequence of the three decisions, the clock
// going back now and then, and holds it to the model: a refusal changes nothing, only an approval raises an event, a
// terminal state stays, and the snapshot of every state restores to the same request.
func TestPropTheStateMachineHoldsWhateverTheCommands(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r, err := timeoff.Submit(id1, "WH1", "assoc-1", week(t), timeoff.ReasonOther, t0)
		if err != nil {
			t.Fatal(err)
		}
		m := &model{state: timeoff.StateRequested, version: 1}
		at := t0
		for i := 0; i < rapid.IntRange(0, 8).Draw(t, "commands"); i++ {
			at = at.Add(time.Duration(rapid.IntRange(-1, 5).Draw(t, "step")) * time.Minute)
			m.apply(t, r, rapid.SampledFrom(decisions).Draw(t, "decision"), at)
			m.agrees(t, r)
		}
	})
}

var propZones = []string{"UTC", "Europe/Lisbon", "America/New_York", "America/Sao_Paulo", "Asia/Kolkata", "Australia/Lord_Howe", "Pacific/Auckland", "America/Santiago"}

// assertMidnight checks that the instant is 00:00 of the day on the wall clock of the zone.
func assertMidnight(t *rapid.T, loc *time.Location, at, day time.Time) {
	local := at.In(loc)
	if y, m, d := local.Date(); y != day.Year() || m != day.Month() || d != day.Day() || local.Hour() != 0 || local.Minute() != 0 {
		t.Fatalf("%v is not midnight of %v", local, day)
	}
}

// hasMidnight reports whether the wall clock of the zone shows 00:00 on the day.
func hasMidnight(loc *time.Location, day time.Time) bool {
	at := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	return at.Hour() == 0 && at.Minute() == 0 && at.Day() == day.Day()
}

// skipOnlyTheRefusalOfAMissingMidnight ends the run of a refusal that is the one for a midnight that does not exist, and only
// when the zone really has none on the first day or on the day after the last; any other refusal fails the property.
func skipOnlyTheRefusalOfAMissingMidnight(t *rapid.T, err error, zone string, loc *time.Location, first time.Time, days int) {
	if err == nil {
		return
	}
	if !errors.Is(err, timeoff.ErrNoMidnight) || (hasMidnight(loc, first) && hasMidnight(loc, first.AddDate(0, 0, days))) {
		t.Fatalf("%s from %v for %d days: err = %v", zone, first, days, err)
	}
	t.Skip("midnight does not exist in the zone on one of the days")
}

// TestPropAWindowOfDatesIsMidnightToMidnightInTheZone: for any zone and any run of days the window starts when the wall
// clock of the zone shows 00:00 on the first day, ends when it shows 00:00 on the day after the last, lasts the days give or
// an hour more or less, is refused past 366 days, and is the union of the windows of its two halves.
func TestPropAWindowOfDatesIsMidnightToMidnightInTheZone(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		zone := rapid.SampledFrom(propZones).Draw(t, "zone")
		loc, _ := time.LoadLocation(zone)
		from := date(2026, time.Month(rapid.IntRange(1, 12).Draw(t, "month")), rapid.IntRange(1, 28).Draw(t, "day"))
		days := rapid.IntRange(1, timeoff.MaxWindowDays+2).Draw(t, "days")
		w, err := timeoff.DateWindow(zone, from, from.AddDays(days-1))
		if days > timeoff.MaxWindowDays {
			if !errors.Is(err, timeoff.ErrInvalidWindow) {
				t.Fatalf("%d days: err = %v", days, err)
			}
			return
		}
		first := time.Date(from.Year, from.Month, from.Day, 0, 0, 0, 0, time.UTC)
		skipOnlyTheRefusalOfAMissingMidnight(t, err, zone, loc, first, days)
		assertMidnight(t, loc, w.Start, first)
		assertMidnight(t, loc, w.End, first.AddDate(0, 0, days))
		if m := w.Minutes(); m > timeoff.MaxElapsedMinutes || m < days*24*60-60 || m > days*24*60+60 {
			t.Fatalf("%d days last %d minutes", days, m)
		}
		if days > 1 {
			cut := rapid.IntRange(0, days-2).Draw(t, "cut")
			a, errA := timeoff.DateWindow(zone, from, from.AddDays(cut))
			b, errB := timeoff.DateWindow(zone, from.AddDays(cut+1), from.AddDays(days-1))
			if errA == nil && errB == nil && (!a.Start.Equal(w.Start) || !a.End.Equal(b.Start) || !b.End.Equal(w.End) || a.Overlaps(b)) {
				t.Fatalf("the halves %v and %v are not the window %v", a, b, w)
			}
		}
	})
}
