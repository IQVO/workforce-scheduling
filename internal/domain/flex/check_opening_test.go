package flex_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// CheckOpening judges the request by itself, with no coverage: each defect has its own answer, and a request that is fine comes
// back with its window in UTC.
func TestCheckOpeningJudgesTheRequestWithNoCoverage(t *testing.T) {
	zone := time.FixedZone("X", 3*3600)
	for name, tc := range map[string]struct {
		heads  int
		kind   flex.Kind
		reason flex.Reason
		w      flex.Window
		sh     flex.Shift
		want   error
	}{
		"fine":                       {3, flex.KindVET, flex.ReasonUnderstaffed, window(0, 24), theShift(), nil},
		"no heads":                   {0, flex.KindVET, flex.ReasonUnderstaffed, window(0, 24), theShift(), flex.ErrInvalidHeads},
		"too many heads":             {flex.MaxHeads + 1, flex.KindVET, flex.ReasonUnderstaffed, window(0, 24), theShift(), flex.ErrInvalidHeads},
		"a reason of the other kind": {1, flex.KindVTO, flex.ReasonUnderstaffed, window(0, 24), theShift(), flex.ErrInvalidReason},
		"a window over before now":   {1, flex.KindVET, flex.ReasonUnderstaffed, window(-5, -1), theShift(), flex.ErrInvalidWindow},
		"another site":               {1, flex.KindVET, flex.ReasonUnderstaffed, window(0, 24), flex.Shift{Site: "WH2", Start: shiftStart, End: shiftEnd}, flex.ErrSiteMismatch},
		"a cancelled shift":          {1, flex.KindVET, flex.ReasonUnderstaffed, window(0, 24), flex.Shift{Site: "WH1", Start: shiftStart, End: shiftEnd, Cancelled: true}, flex.ErrShiftCancelled},
		"a VET past the start":       {1, flex.KindVET, flex.ReasonUnderstaffed, flex.Window{Opens: now, Closes: shiftStart.Add(time.Hour)}, theShift(), flex.ErrWindowAfterShift},
		"a VTO to the end":           {1, flex.KindVTO, flex.ReasonOverstaffed, flex.Window{Opens: now, Closes: shiftEnd}, theShift(), nil},
		"a VTO past the end":         {1, flex.KindVTO, flex.ReasonOverstaffed, flex.Window{Opens: now, Closes: shiftEnd.Add(time.Minute)}, theShift(), flex.ErrWindowAfterShift},
		"a window in a zone":         {1, flex.KindVET, flex.ReasonUnderstaffed, flex.Window{Opens: now.In(zone), Closes: now.Add(24 * time.Hour).In(zone)}, theShift(), nil},
	} {
		got, err := flex.CheckOpening("WH1", shift, path, tc.kind, tc.heads, tc.w, tc.reason, tc.sh, now)
		if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		if tc.want == nil && (got.Opens.Location() != time.UTC || got.Closes.Location() != time.UTC) {
			t.Errorf("%s: the window is not in UTC: %v", name, got)
		}
	}
}
