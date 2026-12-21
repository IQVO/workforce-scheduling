package shared_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const validId = "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"

func TestNewSiteCode(t *testing.T) {
	got, err := shared.NewSiteCode("  WH1 \t")
	if err != nil || got != "WH1" || got.String() != "WH1" || !got.Valid() {
		t.Fatalf("NewSiteCode(padded) = %q, %v", got, err)
	}
	for _, blank := range []string{"", "   ", "\t\n"} {
		if _, err := shared.NewSiteCode(blank); !errors.Is(err, shared.ErrInvalidSiteCode) {
			t.Errorf("NewSiteCode(%q) error = %v, want ErrInvalidSiteCode", blank, err)
		}
	}
	if shared.SiteCode("").Valid() || shared.SiteCode(" WH1").Valid() || shared.SiteCode("WH1 ").Valid() {
		t.Error("an empty or untrimmed SiteCode must not be valid")
	}
	// changed because: the site code rule now also bounds the length and refuses control characters and invalid UTF-8.
	if shared.ErrInvalidSiteCode.Error() != "site code must be 1..64 bytes of valid UTF-8 without control characters" {
		t.Errorf("message = %q", shared.ErrInvalidSiteCode)
	}
}

func TestNewShiftCode(t *testing.T) {
	accept := []string{"S1", "NIGHT", "a", "0", "Z9", "a.b", "a_b", "a-b", "A.-_9", strings.Repeat("a", 32), "S1.2-x_y"}
	for _, c := range accept {
		got, err := shared.NewShiftCode(c)
		if err != nil || got.String() != c || !got.Valid() {
			t.Errorf("NewShiftCode(%q) = %q, %v", c, got, err)
		}
	}
	refuse := []string{"", ".a", "-a", "_a", strings.Repeat("a", 33), "a b", "a/b", "é", "a\u00e9", "a\n", " a", "a ", "a+b", "a@b", "a:b", "a[", "a`", "a{", "A@", "a/", "a:"}
	for _, c := range refuse {
		if _, err := shared.NewShiftCode(c); !errors.Is(err, shared.ErrInvalidShiftCode) {
			t.Errorf("NewShiftCode(%q) error = %v, want ErrInvalidShiftCode", c, err)
		}
		if shared.ShiftCode(c).Valid() {
			t.Errorf("ShiftCode(%q).Valid() = true", c)
		}
	}
	want := "shift code must be 1..32 characters of A-Z a-z 0-9 . _ -, starting with a letter or digit"
	if shared.ErrInvalidShiftCode.Error() != want {
		t.Errorf("message = %q", shared.ErrInvalidShiftCode)
	}
}

func TestNewScheduledShiftId(t *testing.T) {
	good := []string{validId, "00000000-0000-7000-8000-000000000000", "ffffffff-ffff-7fff-bfff-ffffffffffff", "0194f3c2-7b1a-7c3e-9a5d-1234567890ab", "0194f3c2-7b1a-7c3e-aa5d-1234567890ab"}
	for _, id := range good {
		got, err := shared.NewScheduledShiftId(id)
		if err != nil || got.String() != id || !got.Valid() {
			t.Errorf("NewScheduledShiftId(%q) = %q, %v", id, got, err)
		}
	}
	bad := []string{
		"", "not-a-uuid", validId + "0", validId[:35],
		"0194F3C2-7B1A-7C3E-8A5D-1234567890AB",  // upper case
		"0194f3c2-7b1a-4c3e-8a5d-1234567890ab",  // version 4
		"0194f3c2-7b1a-6c3e-8a5d-1234567890ab",  // version 6
		"0194f3c2-7b1a-8c3e-8a5d-1234567890ab",  // version 8
		"0194f3c2-7b1a-7c3e-7a5d-1234567890ab",  // variant 7
		"0194f3c2-7b1a-7c3e-ca5d-1234567890ab",  // variant c
		"0194f3c2-7b1a-7c3e-0a5d-1234567890ab",  // variant 0
		"0194f3c27b1a-7c3e-8a5d-1234567890ab-",  // misplaced hyphen
		"0194f3c2_7b1a-7c3e-8a5d-1234567890ab",  // separator 8
		"0194f3c2-7b1a_7c3e-8a5d-1234567890ab",  // separator 13
		"0194f3c2-7b1a-7c3e_8a5d-1234567890ab",  // separator 18
		"0194f3c2-7b1a-7c3e-8a5d_1234567890ab",  // separator 23
		"0194f3c2-7b1a-7c3e-8a5d-1234567890ag",  // not hex
		"g194f3c2-7b1a-7c3e-8a5d-1234567890ab",  // not hex first
		"{0194f3c2-7b1a-7c3e-8a5d-1234567890ab", // braces
	}
	for _, id := range bad {
		if _, err := shared.NewScheduledShiftId(id); !errors.Is(err, shared.ErrInvalidScheduledShiftId) {
			t.Errorf("NewScheduledShiftId(%q) error = %v, want ErrInvalidScheduledShiftId", id, err)
		}
		if shared.ScheduledShiftId(id).Valid() {
			t.Errorf("Valid(%q) = true", id)
		}
	}
	want := "scheduled shift id must be a canonical lower-case version 7 uuid"
	if shared.ErrInvalidScheduledShiftId.Error() != want {
		t.Errorf("message = %q", shared.ErrInvalidScheduledShiftId)
	}
}

func TestNewReasonCode(t *testing.T) {
	accept := []string{"AB", "A1", "NO_SHOW", "A_", "Z9_9", strings.Repeat("A", 40), "SITE_CLOSED"}
	for _, c := range accept {
		got, err := shared.NewReasonCode(c)
		if err != nil || got.String() != c || !got.Valid() {
			t.Errorf("NewReasonCode(%q) = %q, %v", c, got, err)
		}
	}
	refuse := []string{"", "A", strings.Repeat("A", 41), "ab", "aB", "Ab", "1A", "_A", "A-B", "A B", "A.B", "A@", "A[", "A`", "A/", "A:", "AÉ", "A\n", "a_"}
	for _, c := range refuse {
		if _, err := shared.NewReasonCode(c); !errors.Is(err, shared.ErrInvalidReasonCode) {
			t.Errorf("NewReasonCode(%q) error = %v, want ErrInvalidReasonCode", c, err)
		}
		if shared.ReasonCode(c).Valid() {
			t.Errorf("Valid(%q) = true", c)
		}
	}
	want := "reason code must be 2..40 characters of A-Z 0-9 _, starting with a letter"
	if shared.ErrInvalidReasonCode.Error() != want {
		t.Errorf("message = %q", shared.ErrInvalidReasonCode)
	}
}

func TestVersionNext(t *testing.T) {
	if got := shared.Version(0).Next(); got != 1 {
		t.Errorf("Next of 0 = %d", got)
	}
	if got := shared.Version(41).Next(); got != 42 {
		t.Errorf("Next of 41 = %d", got)
	}
}

func TestSiteCodeRefusesWhatPostgresTextCannotHold(t *testing.T) {
	long := strings.Repeat("a", shared.MaxSiteCodeLength)
	for name, tc := range map[string]struct {
		in string
		ok bool
	}{
		"plain": {"WH1", true}, "unicode letters": {"Lisboa-Sé", true}, "exactly 64 bytes": {long, true},
		"65 bytes": {long + "a", false}, "multi-byte over 64 bytes": {strings.Repeat("é", 33), false}, "multi-byte at 64 bytes": {strings.Repeat("é", 32), true},
		"NUL": {"WH\x001", false}, "newline inside": {"WH\n1", false}, "tab inside": {"WH\t1", false}, "DEL": {"WH\x7f1", false},
		"C1 control": {"WH\u00851", false}, "invalid UTF-8": {"WH\xff1", false}, "truncated UTF-8": {"WH\xc3", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := shared.NewSiteCode(tc.in)
			if tc.ok && (err != nil || got.String() != tc.in) {
				t.Fatalf("NewSiteCode(%q) = %q, %v; want it accepted", tc.in, got, err)
			}
			if !tc.ok && !errors.Is(err, shared.ErrInvalidSiteCode) {
				t.Fatalf("NewSiteCode(%q) error = %v, want ErrInvalidSiteCode", tc.in, err)
			}
			if got := shared.SiteCode(tc.in).Valid(); got != tc.ok {
				t.Fatalf("SiteCode(%q).Valid() = %v, want %v", tc.in, got, tc.ok)
			}
		})
	}
}
