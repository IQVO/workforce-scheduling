package flex_test

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	id1   flex.Id                  = "0194f5a0-7c3e-7a11-8b22-3c4d5e6f7a81"
	shift shared.ScheduledShiftId  = "0194f5a0-7c3e-7a11-8b22-3c4d5e6f7a82"
	path  shared.QualificationName = "PICK"
)

// tb is what the helpers need of a test: both *testing.T and *rapid.T have it.
type tb interface {
	Helper()
	Fatalf(format string, args ...any)
}

var (
	// now is two days before the shift: 2026-12-26 09:00 UTC.
	now        = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	shiftStart = time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	shiftEnd   = time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC)
)

func theShift() flex.Shift { return flex.Shift{Site: "WH1", Start: shiftStart, End: shiftEnd} }

// gap3 is a coverage with a gap of 3: 5 required, 2 published.
func gap3() flex.Coverage { return flex.Coverage{Known: true, Required: 5, Published: 2} }

// surplus2 is a coverage with a surplus of 2: 3 required, 5 published.
func surplus2() flex.Coverage { return flex.Coverage{Known: true, Required: 3, Published: 5} }

// window is the open window from the hour offsets to now.
func window(fromHours, toHours int) flex.Window {
	return flex.Window{Opens: now.Add(time.Duration(fromHours) * time.Hour), Closes: now.Add(time.Duration(toHours) * time.Hour)}
}

func openVET(t tb, heads int) *flex.Offer {
	t.Helper()
	o, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, heads, window(0, 24), flex.ReasonUnderstaffed, theShift(), gap3(), now)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	o.PullEvents()
	return o
}

func openVTO(t tb, heads int) *flex.Offer {
	t.Helper()
	o, err := flex.Open(id1, "WH1", shift, path, flex.KindVTO, heads, window(0, 24), flex.ReasonOverstaffed, theShift(), surplus2(), now)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	o.PullEvents()
	return o
}

// same fails the test when got is not want: one comparison for each field keeps the tests free of long conditions.
func same[T comparable](t tb, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// sameTime fails the test when the two instants are not the same.
func sameTime(t tb, what string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}
