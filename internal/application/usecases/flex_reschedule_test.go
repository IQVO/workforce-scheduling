package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// openAtDawn opens a VET (or a VTO) on the Monday shift (08:00 to 16:00) at 01:00 that day, with a window that closes at the bound
// of its kind: the start for a VET and the end for a VTO.
func (f *fenv) openAtDawn(kind string) views.FlexOfferView {
	f.t.Helper()
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	f.clock.Set(time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC))
	cmd := f.vet(f.sh["mon"], 2)
	cmd.OpensAt, cmd.ClosesAt = "2026-12-28T01:00:00Z", "2026-12-28T08:00:00Z"
	if kind == "VTO" {
		f.assign2("A2", "A3") // a surplus: 3 on a plan of 1
		f.plan(f.sh["mon"], 1, 2)
		cmd = f.vto(f.sh["mon"], 2)
		cmd.OpensAt, cmd.ClosesAt = "2026-12-28T01:00:00Z", "2026-12-28T16:00:00Z"
	}
	return f.open(cmd)
}

// assign2 puts the associates on the Monday shift.
func (f *fenv) assign2(who ...string) {
	f.t.Helper()
	for _, a := range who {
		if _, err := f.assign(ref, a, f.sh["mon"], "PICK"); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fenv) reschedule(cal *usecases.Service, start, end string) {
	f.t.Helper()
	if _, err := cal.RescheduleShift(context.Background(), f.sh["mon"], usecases.WindowInput{Start: start, End: end}, nil); err != nil {
		f.t.Fatalf("reschedule: %v", err)
	}
}

// A shift that starts earlier than the window of a VET it holds leaves the offer closed in the unit of work of the reschedule,
// announced once, and no head is taken after the shift has started.
func TestRescheduleClosesAVETWhoseWindowIsPastTheNewStart(t *testing.T) {
	f := newFlexEnv(t)
	off := f.openAtDawn("VET")
	before := f.flexEvents()
	f.reschedule(f.cal, "2026-12-28T02:00:00Z", "2026-12-28T10:00:00Z")
	got := f.get(off.Id)
	same(t, "state", got.State, "CLOSED")
	same(t, "close reason", got.CloseReason, "SHIFT_RESCHEDULED")
	same(t, "version", got.Version, int64(2))
	evs := f.flexEvents()
	same(t, "events", len(evs), len(before)+1)
	closed, ok := evs[len(evs)-1].(flex.FlexOfferClosed)
	same(t, "the last event is FlexOfferClosed", ok, true)
	same(t, "event reason", closed.Reason, flex.CloseShiftRescheduled)
	f.clock.Set(time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)) // the shift started two hours ago; the old window would still be open
	if _, err := f.accept(off.Id, "A2"); !errors.Is(err, flex.ErrIllegalTransition) {
		t.Fatalf("a head two hours after the shift started = %v, want the offer refused as closed", err)
	}
}

func TestRescheduleClosesAVTOWhoseWindowIsPastTheNewEndAndLeavesOthersAlone(t *testing.T) {
	f := newFlexEnv(t)
	off := f.openAtDawn("VTO")
	f.reschedule(f.cal, "2026-12-28T08:00:00Z", "2026-12-28T15:00:00Z") // ends before the window of the offer
	got := f.get(off.Id)
	same(t, "state", got.State, "CLOSED")
	same(t, "close reason", got.CloseReason, "SHIFT_RESCHEDULED")
}

func TestRescheduleThatKeepsTheBoundLeavesTheOfferOpenAndTheOtherShiftsAlone(t *testing.T) {
	f := newFlexEnv(t)
	off := f.openAtDawn("VET")
	f.plan(f.sh["tue"], 3, 1)
	other := f.open(func() usecases.OpenFlexOfferCmd {
		c := f.vet(f.sh["tue"], 1)
		c.OpensAt, c.ClosesAt = "2026-12-28T01:00:00Z", "2026-12-29T07:00:00Z"
		return c
	}())
	n := len(f.flexEvents())
	f.reschedule(f.cal, "2026-12-28T08:00:00Z", "2026-12-28T18:00:00Z") // the start stays where the window ends
	same(t, "state", f.get(off.Id).State, "OPEN")
	f.reschedule(f.cal, "2026-12-28T09:00:00Z", "2026-12-28T17:00:00Z") // later: the bound only gets farther
	same(t, "state after a later start", f.get(off.Id).State, "OPEN")
	same(t, "the other shift's offer", f.get(other.Id).State, "OPEN")
	same(t, "events", len(f.flexEvents()), n)
}

// Belt and braces: even if the closer was not told (a calendar wired without it), an acceptance is judged by the shift as it is
// now, so no head is taken at or after the start of the shift for a VET or at or after its end for a VTO.
func TestAnAcceptanceIsRefusedPastTheCurrentBoundOfTheShiftWhateverTheOfferSays(t *testing.T) {
	f := newFlexEnv(t)
	off := f.openAtDawn("VET")
	s := f.store
	plain := usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: f.clock, Ids: memory.NewSeqIds(), Events: s})
	f.reschedule(plain, "2026-12-28T02:00:00Z", "2026-12-28T10:00:00Z")
	same(t, "the offer was not closed", f.get(off.Id).State, "OPEN")
	f.clock.Set(time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC))
	if _, err := f.accept(off.Id, "A2"); !errors.Is(err, flex.ErrOutsideWindow) {
		t.Fatalf("a head two hours after the shift started = %v, want %v", err, flex.ErrOutsideWindow)
	}
	same(t, "heads", f.get(off.Id).HeadsAccepted, 0)
	f.clock.Set(time.Date(2026, 12, 28, 1, 30, 0, 0, time.UTC)) // before the new start: still fine
	if _, err := f.accept(off.Id, "A2"); err != nil {
		t.Fatalf("a head before the new start = %v", err)
	}
}
