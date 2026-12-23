package shared_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// token abstracts the two opaque identifiers that share the site code's rule.
type token struct {
	name  string
	build func(string) (string, error)
	valid func(string) bool
	err   error
	msg   string
}

func tokens() []token {
	return []token{
		{"AssociateId", func(v string) (string, error) { id, err := shared.NewAssociateId(v); return id.String(), err },
			func(v string) bool { return shared.AssociateId(v).Valid() }, shared.ErrInvalidAssociateId,
			"associate id must be 1..64 bytes of valid UTF-8 without control characters"},
		{"QualificationName", func(v string) (string, error) { q, err := shared.NewQualificationName(v); return q.String(), err },
			func(v string) bool { return shared.QualificationName(v).Valid() }, shared.ErrInvalidQualificationName,
			"qualification name must be 1..64 bytes of valid UTF-8 without control characters"},
	}
}

func TestOpaqueTokensAcceptAndTrim(t *testing.T) {
	for _, tk := range tokens() {
		accept := map[string]string{
			"A1": "A1", "  a1\t": "a1", "Forklift-L2": "Forklift-L2", "x": "x", "é": "é", "a b": "a b",
			strings.Repeat("a", 64): strings.Repeat("a", 64), strings.Repeat("é", 32): strings.Repeat("é", 32),
		}
		for in, want := range accept {
			got, err := tk.build(in)
			if err != nil || got != want || !tk.valid(got) {
				t.Errorf("%s(%q) = %q, %v; want %q", tk.name, in, got, err, want)
			}
		}
	}
}

func TestOpaqueTokensRefuse(t *testing.T) {
	refuse := []string{"", "   ", "\t\n", strings.Repeat("a", 65), strings.Repeat("é", 33), "a\x00b", "a\nb", "a\x7fb", "\xff\xfe", "a\u0085b"}
	for _, tk := range tokens() {
		for _, in := range refuse {
			if _, err := tk.build(in); !errors.Is(err, tk.err) {
				t.Errorf("%s(%q) error = %v, want %v", tk.name, in, err, tk.err)
			}
		}
		for _, in := range []string{"", " a", "a ", "\ta", strings.Repeat("a", 65), "a\x00", "\xff"} {
			if tk.valid(in) {
				t.Errorf("%s(%q).Valid() = true", tk.name, in)
			}
		}
		if tk.err.Error() != tk.msg {
			t.Errorf("%s message = %q", tk.name, tk.err)
		}
	}
}

// The case is part of the value: the types never fold it.
func TestOpaqueTokensKeepTheirCase(t *testing.T) {
	for _, tk := range tokens() {
		lower, _ := tk.build("forklift")
		mixed, _ := tk.build("Forklift")
		if lower == mixed || mixed != "Forklift" {
			t.Errorf("%s folded the case: %q %q", tk.name, lower, mixed)
		}
	}
}

func TestLocalDateIsZero(t *testing.T) {
	if !(shared.LocalDate{}).IsZero() {
		t.Error("the zero date must be zero")
	}
	d, err := shared.ParseLocalDate("2000-01-01")
	if err != nil || d.IsZero() {
		t.Errorf("a real date is not zero: %v %v", d, err)
	}
	for _, d := range []shared.LocalDate{{Year: 1}, {Month: 1}, {Day: 1}} {
		if d.IsZero() {
			t.Errorf("%+v is not the zero date", d)
		}
	}
}

// No Unicode normalisation happens anywhere: the precomposed and the decomposed spelling of one
// word are two names (and two associate ids), both valid, so a consumer that compares exactly sees
// what was written.
func TestOpaqueTokensAreNotNormalised(t *testing.T) {
	const nfc, nfd = "caf\u00e9", "cafe\u0301"
	for _, tk := range tokens() {
		a, errA := tk.build(nfc)
		b, errB := tk.build(nfd)
		if errA != nil || errB != nil || a == b || a != nfc || b != nfd || !tk.valid(a) || !tk.valid(b) {
			t.Errorf("%s: NFC %q (%v) and NFD %q (%v) must stay two distinct valid values", tk.name, a, errA, b, errB)
		}
	}
}
