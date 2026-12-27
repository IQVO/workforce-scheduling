package flex_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Keys are ordered by the shift and then by the bytes of the path, the order every writer takes the offer rows in: an uppercase
// letter sorts before a lowercase one and a longer path after its prefix, which a locale collation would not do.
func TestKeysAreOrderedByShiftThenByTheBytesOfThePath(t *testing.T) {
	a, b := shared.ScheduledShiftId("0194f5a0-0000-7000-8000-000000000001"), shared.ScheduledShiftId("0194f5a0-0000-7000-8000-000000000002")
	ordered := []flex.Key{{Shift: a, Path: "PACK"}, {Shift: a, Path: "PICK"}, {Shift: a, Path: "PICK-2"}, {Shift: a, Path: "pick"}, {Shift: b, Path: "A"}, {Shift: b, Path: "PACK"}}
	for i, x := range ordered {
		for j, y := range ordered {
			want := 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got := x.Compare(y); got != want {
				t.Errorf("%v.Compare(%v) = %d, want %d", x, y, got, want)
			}
		}
	}
	shuffled := []flex.Key{ordered[5], ordered[2], ordered[0], ordered[4], ordered[3], ordered[1]}
	slices.SortFunc(shuffled, flex.Key.Compare)
	if !slices.Equal(shuffled, ordered) {
		t.Errorf("sorted = %v, want %v", shuffled, ordered)
	}
}

func TestAnOfferKnowsItsKeyAndTheCodesAndErrorsReadAsWritten(t *testing.T) {
	o := openVET(t, 1)
	if k := o.Key(); k.Shift != shift || k.Path != path {
		t.Errorf("key = %+v", k)
	}
	same(t, "close reason text", flex.CloseGapClosed.String(), "GAP_CLOSED")
	err := &flex.HeadsAboveCapError{Heads: 5, Cap: 3}
	if !errors.Is(err, flex.ErrHeadsAboveCap) || errors.Is(err, flex.ErrNoGap) {
		t.Errorf("errors.Is on %v", err)
	}
	same(t, "message", err.Error(), flex.ErrHeadsAboveCap.Error()+": 5 heads against a cap of 3")
}
