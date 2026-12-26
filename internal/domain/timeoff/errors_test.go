package timeoff_test

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// The two errors that carry data say what they carry: the states of a refused transition, and how many assignments stand in
// the way of an approval.
func TestTheRefusalsSayWhatTheyCarry(t *testing.T) {
	err := inState(t, timeoff.StateDeclined).Approve(timeoff.Facts{}, t0.Add(time.Hour))
	if msg := err.Error(); !strings.Contains(msg, "DECLINED to APPROVED") || !strings.Contains(msg, timeoff.ErrIllegalTransition.Error()) {
		t.Fatalf("message = %q", msg)
	}
	err = inState(t, timeoff.StateRequested).Approve(timeoff.Facts{Total: 7}, t0.Add(time.Hour))
	if msg := err.Error(); !strings.Contains(msg, "7 assignments") || !strings.Contains(msg, timeoff.ErrOverlapsSchedule.Error()) {
		t.Fatalf("message = %q", msg)
	}
	if o, ok := timeoff.AsOverlapsSchedule(err); !ok || o.Total != 7 {
		t.Fatalf("as = %v %v", o, ok)
	}
	if _, ok := timeoff.AsOverlapsSchedule(timeoff.ErrIllegalTransition); ok {
		t.Fatal("another error was read as an overlap")
	}
}
