package adherence_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestRecordValidate(t *testing.T) {
	ok := adherence.Record{ID: "id-1", Associate: ann, Site: "WH1", Kind: adherence.Started, At: t0}
	mut := func(f func(r *adherence.Record)) adherence.Record { r := ok; f(&r); return r }
	cases := []struct {
		name string
		r    adherence.Record
		ok   bool
	}{
		{"valid", ok, true},
		{"no site is valid: the fact is kept, never matched", mut(func(r *adherence.Record) { r.Site = "" }), true},
		{"ended", mut(func(r *adherence.Record) { r.Kind = adherence.Ended }), true},
		{"empty id", mut(func(r *adherence.Record) { r.ID = "" }), false},
		{"id of 256 bytes", mut(func(r *adherence.Record) { r.ID = strings.Repeat("a", 256) }), true},
		{"id of 257 bytes", mut(func(r *adherence.Record) { r.ID = strings.Repeat("a", 257) }), false},
		{"empty associate", mut(func(r *adherence.Record) { r.Associate = "" }), false},
		{"padded associate", mut(func(r *adherence.Record) { r.Associate = " A-1 " }), false},
		{"unknown kind", mut(func(r *adherence.Record) { r.Kind = "paused" }), false},
		{"padded site", mut(func(r *adherence.Record) { r.Site = " WH1" }), false},
		{"huge site", mut(func(r *adherence.Record) { r.Site = shared.SiteCode("S" + strings.Repeat("x", 80)) }), false},
		{"zero instant", mut(func(r *adherence.Record) { r.At = time.Time{} }), false},
		{"exactly the skew ahead", mut(func(r *adherence.Record) { r.At = t0.Add(adherence.MaxFutureSkew()) }), true},
		{"a nanosecond past the skew", mut(func(r *adherence.Record) { r.At = t0.Add(adherence.MaxFutureSkew() + 1) }), false},
		{"in the past", mut(func(r *adherence.Record) { r.At = t0.Add(-100 * 24 * time.Hour) }), true},
	}
	for _, c := range cases {
		err := c.r.Validate(t0)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, adherence.ErrInvalidAttendance)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestRecordNormalisedAndAttendance(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	r := adherence.Record{ID: "x", Associate: ann, Kind: adherence.Ended, At: time.Date(2026, 3, 2, 3, 0, 0, 1999, ny)}.Normalised()
	if r.At.Location() != time.UTC || r.At.Nanosecond() != 1000 || !r.At.Equal(time.Date(2026, 3, 2, 8, 0, 0, 1000, time.UTC)) {
		t.Fatalf("%v", r.At)
	}
	a := r.Attendance()
	if a.ID != "x" || a.Associate != ann || a.Kind != adherence.Ended || !a.At.Equal(r.At) {
		t.Fatalf("%+v", a)
	}
	if r.Matched() || !(adherence.Record{Site: "WH1"}).Matched() {
		t.Fatal("matched")
	}
}
