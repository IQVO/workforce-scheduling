package shared_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestPropLocalDateRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := shared.LocalDate{
			Year:  rapid.IntRange(shared.MinYear, shared.MaxYear).Draw(t, "year"),
			Month: time.Month(rapid.IntRange(1, 12).Draw(t, "month")),
			Day:   rapid.IntRange(1, 31).Draw(t, "day"),
		}
		if !d.Valid() {
			if _, err := shared.ParseLocalDate(d.String()); err == nil {
				t.Fatalf("ParseLocalDate(%q) accepted an impossible day", d.String())
			}
			return
		}
		back, err := shared.ParseLocalDate(d.String())
		if err != nil || back != d {
			t.Fatalf("round trip of %v = %v, %v", d, back, err)
		}
		n := rapid.IntRange(-800, 800).Draw(t, "days")
		moved := d.AddDays(n)
		if d.DaysUntil(moved) != n || moved.AddDays(-n) != d {
			t.Fatalf("AddDays(%d) of %v = %v: DaysUntil %d", n, d, moved, d.DaysUntil(moved))
		}
		if (n > 0) != d.Before(moved) || (n < 0) != d.After(moved) || (n == 0) != d.Equal(moved) {
			t.Fatalf("ordering of %v and %v disagrees with %d days", d, moved, n)
		}
	})
}

func TestPropTimeOfDayRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		v := shared.TimeOfDay{Hour: rapid.IntRange(0, 23).Draw(t, "hour"), Minute: rapid.IntRange(0, 59).Draw(t, "minute")}
		back, err := shared.ParseTimeOfDay(v.String())
		if err != nil || back != v || back.Minutes() != v.Hour*60+v.Minute {
			t.Fatalf("round trip of %v = %v, %v", v, back, err)
		}
	})
}

func TestPropCodesAcceptedAreCanonical(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		code := rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9._-]{0,31}`).Draw(t, "shiftCode")
		got, err := shared.NewShiftCode(code)
		if err != nil || got.String() != code {
			t.Fatalf("NewShiftCode(%q) = %q, %v", code, got, err)
		}
		reason := rapid.StringMatching(`[A-Z][A-Z0-9_]{1,39}`).Draw(t, "reason")
		r, err := shared.NewReasonCode(reason)
		if err != nil || r.String() != reason {
			t.Fatalf("NewReasonCode(%q) = %q, %v", reason, r, err)
		}
		id := rapid.StringMatching(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`).Draw(t, "id")
		got2, err := shared.NewScheduledShiftId(id)
		if err != nil || got2.String() != id {
			t.Fatalf("NewScheduledShiftId(%q) = %q, %v", id, got2, err)
		}
	})
}
