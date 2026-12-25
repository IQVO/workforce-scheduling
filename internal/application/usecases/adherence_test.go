package usecases_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

func TestPublishingCreatesOnePendingRowPerAssignment(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	if rows := e.store.AdherenceRows(); len(rows) != 0 {
		t.Fatalf("a draft has no adherence rows: %+v", rows)
	}
	e.mustAssign(ref, "A2", sh["tue"])
	_, err := e.publish(ref)
	must(t, err)
	rows := e.store.AdherenceRows()
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	r := e.row(sh["mon"], "A1")
	if r.Status != adherence.Pending || r.Version != 1 || r.Site != "WH1" || !r.Start.Equal(monStart) || !r.End.Equal(monStart.Add(8*time.Hour)) ||
		r.From.String() != "2026-12-21" || r.To.String() != "2027-01-17" || r.Day.String() != "2026-12-28" || !r.EvaluatedAt.Equal(t0) {
		t.Fatalf("%+v", r)
	}
}

func TestAStartOnTimeSettlesTheRow(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(time.Hour))
	if out := e.attend(fact("s1", adherence.Started, "A1", "WH1", monStart.Add(10*time.Minute))); out != usecases.OutcomeApplied {
		t.Fatal(out)
	}
	r := e.row(sh["mon"], "A1")
	if r.Status != adherence.OnTime || r.Version != 2 || r.StartedAt == nil || !r.StartedAt.Equal(monStart.Add(10*time.Minute)) || r.MinutesLate != 10 {
		t.Fatalf("%+v", r)
	}
	if len(e.missed()) != 0 {
		t.Fatal("on time raises nothing")
	}
	if other := e.row(sh["tue"], "A2"); other.Status != adherence.Pending || other.Version != 1 {
		t.Fatalf("another associate's row moved: %+v", other)
	}
}

func TestALateStartRaisesOneEventAndARedeliveryChangesNothing(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(time.Hour))
	late := fact("s1", adherence.Started, "A1", "WH1", monStart.Add(25*time.Minute))
	e.attend(late)
	if out := e.attend(late); out != usecases.OutcomeDuplicate {
		t.Fatalf("redelivery: %s", out)
	}
	// the same fact under another id (a start twice) is a second fact of the same assignment, never a second event
	e.attend(fact("s2", adherence.Started, "A1", "WH1", monStart.Add(26*time.Minute)))
	r := e.row(sh["mon"], "A1")
	if r.Status != adherence.Late || r.MinutesLate != 25 || r.Version != 2 {
		t.Fatalf("%+v", r)
	}
	ms := e.missed()
	if len(ms) != 1 || ms[0].Outcome != adherence.Late || ms[0].MinutesLate != 25 || ms[0].Version != 2 || ms[0].Associate != "A1" || ms[0].ScheduledShiftId.String() != sh["mon"] {
		t.Fatalf("%+v", ms)
	}
}

func TestAnEndBeforeItsStartConvergesToTheSameRow(t *testing.T) {
	inOrder, sh := readyPublished(t)
	inOrder.clock.Set(monStart.Add(9 * time.Hour))
	s, en := fact("s", adherence.Started, "A1", "WH1", monStart), fact("e", adherence.Ended, "A1", "WH1", monStart.Add(8*time.Hour-30*time.Minute))
	inOrder.attend(s)
	inOrder.attend(en)
	swapped, _ := readyPublished(t)
	swapped.clock.Set(monStart.Add(9 * time.Hour))
	swapped.attend(en)
	if r := swapped.row(sh["mon"], "A1"); r.Status != adherence.NoShow || r.EndedAt != nil {
		t.Fatalf("an end with no start belongs to no assignment (and the hour of the no show has passed): %+v", r)
	}
	swapped.attend(s)
	a, b := inOrder.row(sh["mon"], "A1"), swapped.row(sh["mon"], "A1")
	if a.Status != adherence.EarlyLeave || a.MinutesEarly != 30 || b.Status != a.Status || b.MinutesEarly != a.MinutesEarly || !b.EndedAt.Equal(*a.EndedAt) {
		t.Fatalf("in order %+v, swapped %+v", a, b)
	}
}

func TestAFactWithoutASiteIsKeptAndFeedsNoRow(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(10 * time.Minute))
	if out := e.attend(fact("legacy", adherence.Started, "A1", "", monStart)); out != usecases.OutcomeUnmatched {
		t.Fatal(out)
	}
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Pending || r.Version != 1 {
		t.Fatalf("%+v", r)
	}
	if n, _ := e.store.AdherenceReader().CountUnmatched(context.Background()); n != 1 {
		t.Fatalf("unmatched = %d", n)
	}
}

func TestAFactAtAnotherSiteOrOfAnUnassignedAssociateMovesNothing(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(10 * time.Minute))
	e.attend(fact("other-site", adherence.Started, "A1", "WH2", monStart))
	if out := e.attend(fact("nobody", adherence.Started, "STRANGER", "WH1", monStart)); out != usecases.OutcomeApplied {
		t.Fatal(out)
	}
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Pending || r.Version != 1 {
		t.Fatalf("%+v", r)
	}
	if len(e.store.AdherenceRows()) != 2 {
		t.Fatal("no row appears from an event")
	}
}

// A fact stamped ahead of the clock is a skew between two clocks up to an hour: it is applied as of now (counted as clamped).
func TestAFactAheadOfTheClockIsClampedUpToAnHour(t *testing.T) {
	for _, c := range []struct {
		name  string
		ahead time.Duration
	}{{"4 minutes", 4 * time.Minute}, {"6 minutes", 6 * time.Minute}, {"59 minutes", 59 * time.Minute}, {"exactly an hour", time.Hour}} {
		t.Run(c.name, func(t *testing.T) {
			e, sh := readyPublished(t)
			e.clock.Set(monStart.Add(5 * time.Minute))
			now := e.clock.Now()
			out, err := e.attender().Execute(context.Background(), fact("future", adherence.Started, "A1", "WH1", now.Add(c.ahead)))
			if err != nil || out != usecases.OutcomeClamped {
				t.Fatalf("%q, %v", out, err)
			}
			got := e.store.AttendanceFacts()
			if len(got) != 1 || !got[0].At.Equal(now) {
				t.Fatalf("the stored instant is the clock, not the producer's: %+v (now %v)", got, now)
			}
			if r := e.row(sh["mon"], "A1"); r.StartedAt == nil || !r.StartedAt.Equal(now) || r.Status != adherence.OnTime {
				t.Fatalf("the row is judged on the clamped instant: %+v", r)
			}
		})
	}
}

// Beyond an hour it is malformed, refused before anything is claimed, so a later replay of it is not a duplicate.
func TestAFactMoreThanAnHourAheadIsRefusedBeforeAnythingIsClaimed(t *testing.T) {
	for _, c := range []struct {
		name  string
		ahead time.Duration
	}{{"61 minutes", 61 * time.Minute}, {"an hour and a microsecond", time.Hour + time.Microsecond}} {
		t.Run(c.name, func(t *testing.T) {
			e, _ := readyPublished(t)
			e.clock.Set(monStart.Add(5 * time.Minute))
			f := fact("future", adherence.Started, "A1", "WH1", e.clock.Now().Add(c.ahead))
			if _, err := e.attender().Execute(context.Background(), f); !errors.Is(err, adherence.ErrInvalidAttendance) || !usecases.IsPermanentAttendance(err) {
				t.Fatalf("%v", err)
			}
			if got := e.store.AttendanceFacts(); len(got) != 0 {
				t.Fatalf("a refused fact was stored: %+v", got)
			}
			e.clock.Set(f.At) // nothing was claimed: the same id, once the clock has caught up, is applied and not a duplicate
			if out := e.attend(f); out != usecases.OutcomeApplied {
				t.Fatalf("the replay of a refused fact = %s", out)
			}
		})
	}
}

// A fact that is not ahead is applied as it is, and a fact ahead that names no site is kept as unmatched, not clamped.
func TestAFactThatIsNotAheadIsNotClamped(t *testing.T) {
	e, _ := readyPublished(t)
	e.clock.Set(monStart.Add(time.Hour))
	if out := e.attend(fact("a", adherence.Started, "A1", "WH1", e.clock.Now())); out != usecases.OutcomeApplied {
		t.Fatalf("a fact stamped at the clock: %s", out)
	}
	if out := e.attend(fact("b", adherence.Started, "A1", "", e.clock.Now().Add(10*time.Minute))); out != usecases.OutcomeUnmatched {
		t.Fatalf("a fact ahead with no site: %s", out)
	}
}

func TestUnassigningCancelsTheRowAndAssigningAgainJudgesItAgain(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(time.Hour))
	e.attend(fact("s1", adherence.Started, "A1", "WH1", monStart.Add(30*time.Minute)))
	_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
	must(t, err)
	r := e.row(sh["mon"], "A1")
	if r.Status != adherence.Cancelled || r.Version != 3 || r.StartedAt != nil || r.MinutesLate != 0 {
		t.Fatalf("%+v", r)
	}
	if err := e.sweepAll(monStart.Add(5 * time.Hour)); err != nil || len(e.missed()) != 1 {
		t.Fatalf("a cancelled row is never swept (%v), events %d", err, len(e.missed()))
	}
	// a late assignment adds a row again: it is judged against the facts already there, and a late already announced is not announced twice
	e.mustAssign(ref, "A1", sh["mon"])
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Late || r.Version != 4 || len(e.missed()) != 1 {
		t.Fatalf("%+v, events %d", r, len(e.missed()))
	}
}

func (e *senv) sweepAll(now time.Time) error {
	e.clock.Set(now)
	_, err := e.sweeper().Pass(context.Background())
	return err
}

func TestTheSweeperJudgesANoShowOnceAndALateStartReJudgesIt(t *testing.T) {
	e, sh := readyPublished(t)
	must(t, e.sweepAll(monStart.Add(59*time.Minute)))
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Pending || len(e.missed()) != 0 {
		t.Fatalf("a minute short of the limit: %+v", r)
	}
	e.clock.Set(monStart.Add(60 * time.Minute))
	n, err := e.sweeper().Pass(context.Background())
	must(t, err)
	if n != 1 {
		t.Fatalf("the pass judged %d rows, want 1 (the other shift is a day later)", n)
	}
	ms := e.missed()
	if len(ms) != 1 || ms[0].Outcome != adherence.NoShow || ms[0].Version != 2 || ms[0].MinutesLate != 0 {
		t.Fatalf("%+v", ms)
	}
	n, err = e.sweeper().Pass(context.Background())
	must(t, err)
	if n != 0 || len(e.missed()) != 1 {
		t.Fatalf("a second pass: %d rows, %d events", n, len(e.missed()))
	}
	e.clock.Set(monStart.Add(2 * time.Hour))
	e.attend(fact("s1", adherence.Started, "A1", "WH1", monStart.Add(90*time.Minute)))
	ms = e.missed()
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Late || len(ms) != 2 || ms[1].Outcome != adherence.Late || ms[1].Version != 3 || ms[1].MinutesLate != 90 {
		t.Fatalf("%+v %+v", r, ms)
	}
}

func TestTheSweeperCancelsTheRowsOfACancelledShiftInsteadOfJudgingThem(t *testing.T) {
	e, sh := readyPublished(t)
	_, err := e.cal.CancelShift(context.Background(), sh["mon"], "WEATHER")
	must(t, err)
	must(t, e.sweepAll(monStart.Add(5*time.Hour)))
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.Cancelled || r.Version != 2 || len(e.missed()) != 0 {
		t.Fatalf("a shift the calendar cancelled is not a no show: %+v", r)
	}
	if n, err := e.sweeper().Pass(context.Background()); err != nil || n != 0 {
		t.Fatalf("the cancelled row is not claimed again: %d %v", n, err)
	}
}

func TestTwentyConcurrentDeliveriesOfOneIdApplyOnce(t *testing.T) {
	e, sh := readyPublished(t)
	e.clock.Set(monStart.Add(time.Hour))
	f := fact("same", adherence.Started, "A1", "WH1", monStart.Add(30*time.Minute))
	var wg sync.WaitGroup
	outs := make(chan string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := e.attender().Execute(context.Background(), f)
			if err != nil {
				out = err.Error()
			}
			outs <- out
		}()
	}
	wg.Wait()
	close(outs)
	applied := 0
	for o := range outs {
		if o == usecases.OutcomeApplied {
			applied++
		} else if o != usecases.OutcomeDuplicate {
			t.Fatalf("outcome %q", o)
		}
	}
	if r := e.row(sh["mon"], "A1"); applied != 1 || r.Version != 2 || len(e.missed()) != 1 {
		t.Fatalf("applied %d times: %+v", applied, r)
	}
}
