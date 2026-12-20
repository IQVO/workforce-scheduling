package shared_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func FuzzParseLocalDate(f *testing.F) {
	for _, s := range []string{"2026-12-21", "2000-01-01", "2100-12-31", "2024-02-29", "2026-02-29", "", "2026-1-1", "+026-12-21", "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := shared.ParseLocalDate(s)
		if err != nil {
			return
		}
		if d.String() != s || !d.Valid() {
			t.Fatalf("ParseLocalDate(%q) = %+v, String %q", s, d, d.String())
		}
	})
}

func FuzzParseTimeOfDay(f *testing.F) {
	for _, s := range []string{"07:30", "00:00", "23:59", "24:00", "7:30", "", "+7:30", "ab:cd", "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := shared.ParseTimeOfDay(s)
		if err != nil {
			return
		}
		if v.String() != s || !v.Valid() {
			t.Fatalf("ParseTimeOfDay(%q) = %+v, String %q", s, v, v.String())
		}
	})
}

func FuzzNewScheduledShiftId(f *testing.F) {
	for _, s := range []string{validId, "", "0194F3C2-7B1A-7C3E-8A5D-1234567890AB", "0194f3c2-7b1a-4c3e-8a5d-1234567890ab", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		id, err := shared.NewScheduledShiftId(s)
		if err != nil {
			return
		}
		if id.String() != s || !id.Valid() {
			t.Fatalf("NewScheduledShiftId(%q) = %q", s, id)
		}
	})
}

func FuzzNewShiftCode(f *testing.F) {
	for _, s := range []string{"S1", "NIGHT", "", ".a", "a b", "a.b-c_d", "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c, err := shared.NewShiftCode(s)
		if err != nil {
			return
		}
		if c.String() != s || !c.Valid() {
			t.Fatalf("NewShiftCode(%q) = %q", s, c)
		}
	})
}
