package coverage_test

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

func validReq() coverage.Requirement {
	return coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-AM", Path: "PICK"},
		PlannedHeads: 15, Hours: 7.5, HeadsSource: coverage.SourceForecast, ScheduledShift: shiftA, Version: 3,
	}
}

func TestRequirement_ValidAndInvalid(t *testing.T) {
	long := strings.Repeat("a", 65)
	cases := []struct {
		name   string
		mutate func(*coverage.Requirement)
		valid  bool
	}{
		{"as published", func(*coverage.Requirement) {}, true},
		{"legacy plan, no scheduled shift", func(r *coverage.Requirement) { r.ScheduledShift = "" }, true},
		{"zero heads", func(r *coverage.Requirement) { r.PlannedHeads = 0 }, true},
		{"the largest heads", func(r *coverage.Requirement) { r.PlannedHeads = coverage.MaxHeads }, true},
		{"request source", func(r *coverage.Requirement) { r.HeadsSource = coverage.SourceRequest }, true},
		{"negative heads", func(r *coverage.Requirement) { r.PlannedHeads = -1 }, false},
		{"heads beyond a column", func(r *coverage.Requirement) { r.PlannedHeads = coverage.MaxHeads + 1 }, false},
		{"zero hours", func(r *coverage.Requirement) { r.Hours = 0 }, false},
		{"negative hours", func(r *coverage.Requirement) { r.Hours = -1 }, false},
		{"NaN hours", func(r *coverage.Requirement) { r.Hours = math.NaN() }, false},
		{"infinite hours", func(r *coverage.Requirement) { r.Hours = math.Inf(1) }, false},
		{"unknown source", func(r *coverage.Requirement) { r.HeadsSource = "guess" }, false},
		{"empty source", func(r *coverage.Requirement) { r.HeadsSource = "" }, false},
		{"version zero", func(r *coverage.Requirement) { r.Version = 0 }, false},
		{"version one", func(r *coverage.Requirement) { r.Version = 1 }, true},
		{"empty site", func(r *coverage.Requirement) { r.Key.Site = "" }, false},
		{"untrimmed site", func(r *coverage.Requirement) { r.Key.Site = " WH1" }, false},
		{"empty shift id", func(r *coverage.Requirement) { r.Key.ShiftId = "" }, false},
		{"untrimmed shift id", func(r *coverage.Requirement) { r.Key.ShiftId = "S " }, false},
		{"control character in the shift id", func(r *coverage.Requirement) { r.Key.ShiftId = "S\n1" }, false},
		{"invalid UTF-8 in the shift id", func(r *coverage.Requirement) { r.Key.ShiftId = "S\xff" }, false},
		{"a 64 byte shift id", func(r *coverage.Requirement) { r.Key.ShiftId = strings.Repeat("a", 64) }, true},
		{"a 65 byte shift id", func(r *coverage.Requirement) { r.Key.ShiftId = long }, false},
		{"empty path", func(r *coverage.Requirement) { r.Key.Path = "" }, false},
		{"untrimmed path", func(r *coverage.Requirement) { r.Key.Path = "PICK " }, false},
		{"scheduled shift that is not a v7 uuid", func(r *coverage.Requirement) { r.ScheduledShift = "not-a-uuid" }, false},
	}
	for _, c := range cases {
		r := validReq()
		c.mutate(&r)
		err := r.Validate()
		if (err == nil) != c.valid {
			t.Errorf("%s: Validate = %v, valid want %v", c.name, err, c.valid)
		}
		if err != nil && !errors.Is(err, coverage.ErrInvalidRequirement) {
			t.Errorf("%s: %v is not ErrInvalidRequirement", c.name, err)
		}
	}
}

func TestRequirement_TheVersionGuard(t *testing.T) {
	r := validReq() // version 3
	cases := []struct {
		name   string
		stored int64
		found  bool
		want   bool
	}{
		{"nothing stored", 0, false, true},
		{"lower stored", 2, true, true},
		{"equal stored", 3, true, false},
		{"higher stored", 4, true, false},
		{"stored zero but found", 0, true, true},
	}
	for _, c := range cases {
		if got := r.Supersedes(c.stored, c.found); got != c.want {
			t.Errorf("%s: Supersedes(%d,%v) = %v, want %v", c.name, c.stored, c.found, got, c.want)
		}
	}
}

func TestRequirement_ManyInARowOutOfOrderKeepTheHighest(t *testing.T) {
	var stored int64
	found := false
	for _, v := range []int64{3, 1, 5, 5, 2, 4, 7, 6, 7} {
		r := validReq()
		r.Version = v
		if r.Supersedes(stored, found) {
			stored, found = v, true
		}
	}
	if stored != 7 {
		t.Fatalf("kept version %d, want 7", stored)
	}
}

func TestRequirement_MatchedAndCoverageKey(t *testing.T) {
	r := validReq()
	k, ok := r.CoverageKey()
	if !r.Matched() || !ok || k != (coverage.Key{Shift: shiftA, Path: "PICK"}) {
		t.Fatalf("matched plan: %v %v %v", r.Matched(), ok, k)
	}
	r.ScheduledShift = ""
	if _, ok := r.CoverageKey(); r.Matched() || ok {
		t.Fatal("a legacy plan must feed no coverage row")
	}
}

func TestRequirement_NormalisedKeepsMicrosecondsInUTC(t *testing.T) {
	zone := time.FixedZone("x", -3*3600)
	r := validReq()
	r.ShiftStart = time.Date(2026, 12, 25, 5, 0, 0, 123456789, zone)
	got := r.Normalised().ShiftStart
	want := time.Date(2026, 12, 25, 8, 0, 0, 123456000, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("Normalised start = %v, want %v", got, want)
	}
	if !validReq().Normalised().ShiftStart.IsZero() {
		t.Fatal("an absent start must stay absent")
	}
}

func TestPlanKey_String(t *testing.T) {
	if got := validReq().Key.String(); got != "WH1/SHIFT-AM/PICK" {
		t.Fatalf("PlanKey = %q", got)
	}
}

func TestNormalise_SortedByBytesWithoutRepeats(t *testing.T) {
	a1, a2 := coverage.Key{Shift: shiftA, Path: "PICK"}, coverage.Key{Shift: shiftA, Path: "PACK"}
	b1 := coverage.Key{Shift: shiftB, Path: "AAA"}
	in := []coverage.Target{{Key: b1, Site: "WH1"}, {Key: a1, Site: "WH1"}, {Key: a2, Site: "WH1"}, {Key: a1, Site: "OTHER"}, {Key: b1, Site: "WH1"}}
	got := coverage.Normalise(in)
	want := []coverage.Target{{Key: a2, Site: "WH1"}, {Key: a1, Site: "WH1"}, {Key: b1, Site: "WH1"}}
	if len(got) != len(want) {
		t.Fatalf("Normalise = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Normalise[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if len(coverage.Normalise(nil)) != 0 {
		t.Fatal("nothing in, nothing out")
	}
}

func TestKey_CompareIsByteOrderOfShiftThenPath(t *testing.T) {
	a, b := coverage.Key{Shift: shiftA, Path: "Z"}, coverage.Key{Shift: shiftB, Path: "A"}
	same := a
	if a.Compare(b) >= 0 || b.Compare(a) <= 0 || a.Compare(same) != 0 {
		t.Fatal("shift first")
	}
	p, q := coverage.Key{Shift: shiftA, Path: "É"}, coverage.Key{Shift: shiftA, Path: "Z"}
	if p.Compare(q) <= 0 {
		t.Fatal("multibyte path sorts after ASCII in byte order")
	}
	if !a.Valid() || (coverage.Key{Shift: shiftA}).Valid() || (coverage.Key{Path: "P"}).Valid() {
		t.Fatal("Valid needs both parts")
	}
}
