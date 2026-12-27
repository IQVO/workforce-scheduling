package flex_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// shiftOf is the shift of the helpers moved to the new instants.
func shiftOf(start, end time.Time) flex.Shift { return flex.Shift{Site: "WH1", Start: start, End: end} }

// A reschedule moves the bound the window was held to: a VET must close by the shift start and a VTO by the shift end. An offer
// whose window ends after the new bound is closed SHIFT_RESCHEDULED; one whose window ends at or before it is left as it is.
func TestAnOfferWhoseWindowIsPastTheMovedBoundIsClosedAsRescheduled(t *testing.T) {
	closes := now.Add(24 * time.Hour) // the window of the helpers closes here, which is before the start of 2026-12-28 08:00
	for _, tc := range []struct {
		name  string
		o     *flex.Offer
		shift flex.Shift
		want  bool
	}{
		{"VET with the start at the closing", openVET(t, 2), shiftOf(closes, closes.Add(8*time.Hour)), false},
		{"VET with the start a minute after the closing", openVET(t, 2), shiftOf(closes.Add(time.Minute), closes.Add(8*time.Hour)), false},
		{"VET with the start a minute before the closing", openVET(t, 2), shiftOf(closes.Add(-time.Minute), closes.Add(8*time.Hour)), true},
		{"VET with the end moved only", openVET(t, 2), shiftOf(shiftStart, closes.Add(-time.Hour)), false},
		{"VTO with the end at the closing", openVTO(t, 2), shiftOf(closes.Add(-8*time.Hour), closes), false},
		{"VTO with the end a minute before the closing", openVTO(t, 2), shiftOf(closes.Add(-8*time.Hour), closes.Add(-time.Minute)), true},
		{"VTO with the start after the closing", openVTO(t, 2), shiftOf(closes.Add(time.Hour), closes.Add(9*time.Hour)), false},
		{"VTO with only the start moved before the closing", openVTO(t, 2), shiftOf(closes.Add(-9*time.Hour), closes.Add(time.Hour)), false},
	} {
		did, err := tc.o.CloseIfOutsideShift(tc.shift, now.Add(time.Hour))
		if err != nil || did != tc.want {
			t.Errorf("%s: closed = %v, %v, want %v", tc.name, did, err, tc.want)
		}
		if did {
			assertClosedAsRescheduled(t, tc.name, tc.o)
		} else if tc.o.State() != flex.StateOpen || len(tc.o.PullEvents()) != 0 {
			t.Errorf("%s: an offer that stands was touched", tc.name)
		}
	}
}

func assertClosedAsRescheduled(t *testing.T, name string, o *flex.Offer) {
	t.Helper()
	same(t, name+": state", o.State(), flex.StateClosed)
	same(t, name+": close reason", o.CloseReason(), flex.CloseShiftRescheduled)
	same(t, name+": version", o.Version(), 2)
	evs := o.PullEvents()
	same(t, name+": events", len(evs), 1)
	closed, ok := evs[0].(flex.FlexOfferClosed)
	same(t, name+": the event is FlexOfferClosed", ok, true)
	same(t, name+": event reason", closed.Reason, flex.CloseShiftRescheduled)
	same(t, name+": event version", closed.Version, 2)
}

func TestARescheduleNeverTouchesAnOfferThatEndedAndNeedsAnInstant(t *testing.T) {
	filled := openVET(t, 1)
	if _, err := filled.Accept("A1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	filled.PullEvents()
	moved := shiftOf(shiftStart.Add(-48*time.Hour), shiftEnd)
	if did, err := filled.CloseIfOutsideShift(moved, now.Add(2*time.Hour)); did || err != nil || filled.State() != flex.StateFilled || len(filled.PullEvents()) != 0 {
		t.Errorf("a filled offer: %v, %v", did, err)
	}
	withdrawn := openVET(t, 2)
	if err := withdrawn.Withdraw(now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	withdrawn.PullEvents()
	if did, err := withdrawn.CloseIfOutsideShift(moved, now.Add(2*time.Hour)); did || err != nil || withdrawn.CloseReason() != flex.CloseWithdrawn {
		t.Errorf("a closed offer: %v, %v", did, err)
	}
	if _, err := openVET(t, 2).CloseIfOutsideShift(moved, time.Time{}); !errors.Is(err, flex.ErrInvalidInstant) {
		t.Errorf("no instant: %v", err)
	}
}

// The bound an acceptance is held to is the one of the shift as it is now: a VET takes heads until the shift starts and a VTO
// until it ends, and an instant on the bound is already outside it.
func TestTheBoundOfAnAcceptanceIsTheStartOfTheShiftForAVETAndItsEndForAVTO(t *testing.T) {
	sh := shiftOf(shiftStart, shiftEnd)
	for _, tc := range []struct {
		name string
		o    *flex.Offer
		at   time.Time
		want bool
	}{
		{"VET a minute before the start", openVET(t, 2), shiftStart.Add(-time.Minute), true},
		{"VET at the start", openVET(t, 2), shiftStart, false},
		{"VET after the start", openVET(t, 2), shiftStart.Add(time.Hour), false},
		{"VTO after the start", openVTO(t, 2), shiftStart.Add(time.Hour), true},
		{"VTO a minute before the end", openVTO(t, 2), shiftEnd.Add(-time.Minute), true},
		{"VTO at the end", openVTO(t, 2), shiftEnd, false},
	} {
		same(t, tc.name, tc.o.WithinShiftBound(sh, tc.at), tc.want)
	}
}

func TestSHIFTRESCHEDULEDIsAClosedCodeOfBothKindsAndRestoresForBoth(t *testing.T) {
	for name, o := range map[string]*flex.Offer{"VET": openVET(t, 2), "VTO": openVTO(t, 2)} {
		if did, err := o.CloseIfOutsideShift(shiftOf(now, now.Add(time.Hour)), now.Add(time.Minute)); !did || err != nil {
			t.Fatalf("%s: %v, %v", name, did, err)
		}
		back, err := flex.Restore(o.Snapshot())
		if err != nil || back.CloseReason() != flex.CloseShiftRescheduled {
			t.Errorf("%s: restored %v, %v", name, back, err)
		}
	}
}
