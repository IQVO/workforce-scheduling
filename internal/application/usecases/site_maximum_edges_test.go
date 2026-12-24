package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// A range is refused whole when only its first day, or only its last, is over the limit: the night of
// 2027-10-30 in Lisbon lasts 540 minutes (the clock goes back), its neighbours 480.
func TestScheduleRangeRefusesWhenOnlyTheLastOrFirstDayIsOver(t *testing.T) {
	night := usecases.PatternSpec{
		Name: "Night", Zone: "Europe/Lisbon", Weekdays: []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		Start: "22:00", End: "06:00", CrossesMidnight: true,
	}
	e := newEnv(t)
	e.define("NIGHT", night)
	e.setMaximum("WH1", 480)
	for name, r := range map[string][2]string{
		"the last day only":  {"2027-10-27", "2027-10-30"},
		"the first day only": {"2027-10-30", "2027-10-31"},
	} {
		before := e.fingerprint()
		_, err := e.svc.ScheduleRange(context.Background(), "WH1", "NIGHT", r[0], r[1])
		if !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) {
			t.Fatalf("%s over the limit: err = %v", name, err)
		}
		if e.fingerprint() != before {
			t.Fatalf("%s over the limit: a partial range was stored", name)
		}
	}
}

// The calendar's own refusals come before the policy's: a window equal to the stored one is no change, and a
// cancelled shift stays cancelled, whatever the window and the limit.
func TestRescheduleKeepsTheDomainRefusalsFirst(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	must(t, e.declareMinutes("X", 600))
	e.setMaximum("WH1", 480)
	stored := usecases.WindowInput{Start: "2026-12-21T08:00:00Z", End: "2026-12-21T18:00:00Z"} // 600 minutes > 480
	if _, err := e.svc.RescheduleShift(ctx, seqId(1), stored, nil); !errors.Is(err, calendar.ErrNoChange) {
		t.Fatalf("an unchanged window over the limit: %v, want calendar.ErrNoChange", err)
	}
	must(t, func() error { _, err := e.svc.CancelShift(ctx, seqId(1), "ABC"); return err }())
	longer := usecases.WindowInput{Start: "2026-12-21T08:00:00Z", End: "2026-12-21T19:00:00Z"}
	if _, err := e.svc.RescheduleShift(ctx, seqId(1), longer, nil); !errors.Is(err, calendar.ErrShiftCancelled) {
		t.Fatalf("a cancelled shift to a window over the limit: %v, want calendar.ErrShiftCancelled", err)
	}
}

// Deps without the policy repository fail at boot, not on the first shift command.
func TestNewServiceRefusesAMissingPolicyRepository(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewService accepted Deps without Rules")
		}
	}()
	usecases.NewService(usecases.Deps{})
}
