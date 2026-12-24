package adherence_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

func one(t *testing.T, sc adherence.Scope, now time.Time) adherence.Outcome {
	t.Helper()
	out := adherence.Recompute(sc, now, cfg)
	if len(out) != 1 {
		t.Fatalf("%d outcomes", len(out))
	}
	return out[0]
}

func TestRecomputeNewRowIsPendingAtVersionOne(t *testing.T) {
	o := one(t, adherence.Scope{Assignments: []adherence.Assignment{asg(shiftA, ann, t0, t0End)}}, at(-time.Hour))
	if !o.Changed || o.Row.Version != 1 || o.Row.Status != adherence.Pending || o.Missed != nil || !o.Row.EvaluatedAt.Equal(at(-time.Hour)) {
		t.Fatalf("%+v", o)
	}
	if o.Row.Site != "WH1" || o.Row.From != day("2026-03-02") || !o.Row.Start.Equal(t0) || !o.Row.End.Equal(t0End) {
		t.Fatalf("window snapshot: %+v", o.Row)
	}
}

func TestRecomputeUnchangedRowIsNotWritten(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	first := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}}, at(-time.Hour))
	again := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{first.Row}}, at(-30*time.Minute))
	if again.Changed || again.Row.Version != 1 || !again.Row.EvaluatedAt.Equal(at(-time.Hour)) {
		t.Fatalf("a recompute that found nothing new must not write: %+v", again)
	}
}

func TestRecomputeRaisesOncePerTransition(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	row := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}}, at(-time.Hour)).Row
	// the no show limit passes: no show, raised at version 2
	o := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{row}}, at(60*m))
	checkNoShowEvent(t, o)
	row = o.Row
	// nothing new: nothing raised
	if o := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{row}}, at(90*m)); o.Missed != nil || o.Changed || o.Row.Version != 2 {
		t.Fatalf("a no show is never announced twice: %+v", o)
	}
	checkNoShowThenLate(t, a, row)
}

// checkNoShowThenLate: a late start turns the no show into late, raised once more at a higher version, and then
// never again, even when an earlier start makes the row on time and a later one would make it late once more.
func checkNoShowThenLate(t *testing.T, a adherence.Assignment, row adherence.Row) {
	t.Helper()
	late := adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{row}, Events: []adherence.Attendance{start(at(75 * m))}}
	o := one(t, late, at(76*m))
	if o.Row.Status != adherence.Late || o.Missed == nil || o.Missed.Outcome != adherence.Late || o.Missed.Version != 3 || o.Missed.MinutesLate != 75 {
		t.Fatalf("%+v", o)
	}
	// and again nothing
	late.Stored = []adherence.Row{o.Row}
	if o := one(t, late, at(80*m)); o.Missed != nil || o.Changed {
		t.Fatalf("%+v", o)
	}
	// an earlier start arrives out of order: the row is on time, nothing is raised, and a late that returned is not announced twice
	late.Events = append(late.Events, start(at(2*m)))
	o = one(t, late, at(81*m))
	if o.Row.Status != adherence.OnTime || o.Missed != nil || !o.Changed || o.Row.Version != 4 || o.Row.LastMissed != adherence.Late {
		t.Fatalf("%+v", o)
	}
}

func checkNoShowEvent(t *testing.T, o adherence.Outcome) {
	t.Helper()
	ev := o.Missed
	if o.Row.Status != adherence.NoShow || ev == nil || ev.Outcome != adherence.NoShow || ev.Version != 2 || ev.MinutesLate != 0 {
		t.Fatalf("%+v", o)
	}
	if !ev.ScheduledStart.Equal(t0) || ev.Site != "WH1" || ev.Associate != ann || ev.ScheduledShiftId != shiftA || !ev.OccurredAt.Equal(at(60*m)) {
		t.Fatalf("%+v", ev)
	}
	if o.Row.LastMissed != adherence.NoShow {
		t.Fatalf("announced %q", o.Row.LastMissed)
	}
}

func TestRecomputeAnnouncementBumpsTheVersionWhenNothingElseMoved(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	late := adherence.Scope{Assignments: []adherence.Assignment{a}, Events: []adherence.Attendance{start(at(30 * m))}}
	row := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Events: late.Events}, at(31*m)).Row
	row.LastMissed = "" // a row stored late but never announced
	late.Stored = []adherence.Row{row}
	o := one(t, late, at(32*m))
	if o.Missed == nil || int64(o.Missed.Version) != row.Version+1 || o.Row.Version != row.Version+1 || !o.Changed {
		t.Fatalf("%+v", o)
	}
}

func TestRecomputeCancelsWhatIsGone(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	late := adherence.Scope{Assignments: []adherence.Assignment{a}, Events: []adherence.Attendance{start(at(30 * m))}}
	row := one(t, late, at(31*m)).Row
	o := one(t, adherence.Scope{Stored: []adherence.Row{row}, Events: late.Events}, at(40*m))
	if o.Row.Status != adherence.Cancelled || !o.Changed || o.Row.Version != row.Version+1 || o.Row.StartedAt != nil || o.Row.MinutesLate != 0 || o.Missed != nil || !o.Row.Start.Equal(t0) {
		t.Fatalf("an unassigned row is cancelled and keeps its window: %+v", o)
	}
	// already cancelled: nothing to write
	if o2 := one(t, adherence.Scope{Stored: []adherence.Row{o.Row}}, at(50*m)); o2.Changed || o2.Row.Version != o.Row.Version {
		t.Fatalf("%+v", o2)
	}
	// assigned again: judged again, and the version goes on from where it was
	o3 := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{o.Row}, Events: late.Events}, at(60*m))
	if o3.Row.Status != adherence.Late || o3.Row.Version != o.Row.Version+1 || o3.Missed != nil {
		t.Fatalf("a late that was announced before is not announced twice: %+v", o3)
	}
}

func TestRecomputeShiftCancelledByTheCalendar(t *testing.T) {
	a := asg(shiftA, ann, t0, t0End)
	a.ShiftCancel = true
	o := one(t, adherence.Scope{Assignments: []adherence.Assignment{a}, Events: []adherence.Attendance{start(t0)}}, at(5*time.Hour))
	if o.Row.Status != adherence.Cancelled || o.Missed != nil {
		t.Fatalf("nobody is expected on a cancelled shift: %+v", o)
	}
}

func TestRecomputeSeveralAssociatesInTheOrderOfTheKeys(t *testing.T) {
	bob := asg(shiftA, "B-2", t0, t0End)
	ann1 := asg(shiftA, ann, t0, t0End)
	other := asg(shiftB, ann, t0End.Add(12*time.Hour), t0End.Add(20*time.Hour))
	out := adherence.Recompute(adherence.Scope{
		Assignments: []adherence.Assignment{other, bob, ann1},
		Events:      []adherence.Attendance{ev("1", adherence.Started, "B-2", t0), start(t0.Add(time.Minute))},
	}, at(2*time.Hour), cfg)
	if len(out) != 3 || out[0].Row.Key != ann1.Key || out[1].Row.Key != bob.Key || out[2].Row.Key != other.Key {
		t.Fatalf("%+v", out)
	}
	if out[0].Row.Status != adherence.OnTime || out[1].Row.Status != adherence.OnTime || out[2].Row.Status != adherence.Pending {
		t.Fatalf("the facts of one associate never reach another: %v %v %v", out[0].Row.Status, out[1].Row.Status, out[2].Row.Status)
	}
}

func TestShouldRaise(t *testing.T) {
	for _, c := range []struct {
		s, last adherence.Status
		want    bool
	}{
		{adherence.Late, "", true}, {adherence.NoShow, "", true}, {adherence.Late, adherence.Late, false}, {adherence.NoShow, adherence.NoShow, false},
		{adherence.Late, adherence.NoShow, true}, {adherence.NoShow, adherence.Late, true}, {adherence.OnTime, "", false},
		{adherence.EarlyLeave, "", false}, {adherence.Pending, adherence.Late, false}, {adherence.Cancelled, "", false},
	} {
		if got := adherence.ShouldRaise(c.s, c.last); got != c.want {
			t.Errorf("%s after %q: %v", c.s, c.last, got)
		}
	}
	if (adherence.ScheduleAdherenceMissed{}).EventName() != "ScheduleAdherenceMissed" {
		t.Fatal("name")
	}
}
