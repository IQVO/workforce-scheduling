package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func flexLockOpen(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(2), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 2, id(1), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 3, id(1), "PACK", 2))
	saveFlex(t, e, fxOffer(t, 4, id(3), "PICK", 2))
	updateFlex(t, e, fxID(4), func(o *flex.Offer) error { return o.Withdraw(fxAt.Add(time.Hour)) }) // closed: never returned
	updateFlex(t, e, fxID(2), accepting("A-1", fxAt.Add(time.Hour)))
	var got []*flex.Offer
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		var err error
		got, err = e.Flex.LockOpen(ctx, []flex.Key{{Shift: id(3), Path: "PICK"}, {Shift: id(2), Path: "PICK"}, {Shift: id(1), Path: "PACK"}, {Shift: id(1), Path: "PICK"}, {Shift: id(9), Path: "PICK"}})
		return err
	}))
	var order []flex.Id
	for _, o := range got {
		order = append(order, o.Id())
	}
	// in the byte order of the shift, then of the path: (1, PACK), (1, PICK), (2, PICK); the closed offer of shift 3 and the key
	// that holds none add nothing
	if len(order) != 3 || order[0] != fxID(3) || order[1] != fxID(2) || order[2] != fxID(1) {
		t.Fatalf("order = %v", order)
	}
	if got[1].HeadsAccepted() != 1 || !got[1].Has("A-1") || got[1].Version() != 2 {
		t.Fatalf("the heads of a locked offer come with it: %+v", got[1].Snapshot())
	}
	none, err := e.Flex.LockOpen(ctx, nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("LockOpen of no key = %v, %v", none, err)
	}
	none, err = e.Flex.LockOpen(ctx, []flex.Key{{Shift: "x", Path: ""}})
	if err != nil || len(none) != 0 {
		t.Fatalf("LockOpen of a key no row can hold = %v, %v", none, err)
	}
	// the path is compared byte for byte, case included
	none, err = e.Flex.LockOpen(ctx, []flex.Key{{Shift: id(1), Path: "pick"}})
	if err != nil || len(none) != 0 {
		t.Fatalf("LockOpen of another case = %v, %v", none, err)
	}
}

func flexLockOpenOfShift(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 2, id(1), "PACK", 2))
	saveFlex(t, e, fxOffer(t, 3, id(2), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 4, id(1), "AAA", 2))
	updateFlex(t, e, fxID(4), func(o *flex.Offer) error { return o.Withdraw(fxAt.Add(time.Hour)) })
	var got []*flex.Offer
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		var err error
		got, err = e.Flex.LockOpenOfShift(ctx, id(1))
		return err
	}))
	if len(got) != 2 || got[0].Id() != fxID(2) || got[1].Id() != fxID(1) {
		t.Fatalf("got %d offers, want PACK then PICK of the shift", len(got))
	}
	if none, err := e.Flex.LockOpenOfShift(ctx, "x"); err != nil || len(none) != 0 {
		t.Fatalf("a shift id no row can hold = %v, %v", none, err)
	}
}

func flexByteOrder(t *testing.T, e Env) {
	ctx := context.Background()
	// the order is the one of the bytes of (site, shift, path, id): upper case before lower case, a space before a letter
	for i, p := range []shared.QualificationName{"b", "B", "a b", "ab", "A"} {
		o := fxOffer(t, i+1, id(1), p, 1)
		saveFlex(t, e, o)
	}
	rows, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 10})
	must(t, err)
	var got []string
	for _, r := range rows {
		got = append(got, r.Path.String())
	}
	want := []string{"A", "B", "a b", "ab", "b"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func flexPaging(t *testing.T, e Env) {
	ctx := context.Background()
	for i := 1; i <= 7; i++ {
		saveFlex(t, e, fxOffer(t, i, id(1+i%3), shared.QualificationName(fmt.Sprintf("P%d", i)), 1))
	}
	all, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 100})
	must(t, err)
	if len(all) != 7 {
		t.Fatalf("all = %d", len(all))
	}
	var paged []repository.FlexSummary
	var after *repository.FlexCursor
	for {
		page, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 3, After: after})
		must(t, err)
		paged = append(paged, page...)
		if len(page) < 3 {
			break
		}
		last := page[len(page)-1]
		after = &repository.FlexCursor{Site: last.Site, Shift: last.Shift, Path: last.Path, Id: last.Id}
	}
	if len(paged) != len(all) {
		t.Fatalf("paged %d, all %d", len(paged), len(all))
	}
	for i := range all {
		if paged[i].Id != all[i].Id {
			t.Fatalf("page order differs at %d: %s, %s", i, paged[i].Id, all[i].Id)
		}
	}
}

func flexFilters(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 2, id(2), "PICK", 2))
	saveFlex(t, e, fxOffer(t, 3, id(2), "PACK", 2))
	v, err := flex.Open(fxID(4), "WH2", id(3), "PICK", flex.KindVTO, 1, flex.Window{Opens: fxAt, Closes: fxAt.Add(time.Hour)}, flex.ReasonOther,
		flex.Shift{Site: "WH2", Start: fxAt.Add(48 * time.Hour), End: fxAt.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 1, Published: 3}, fxAt)
	must(t, err)
	saveFlex(t, e, v)
	updateFlex(t, e, fxID(3), func(o *flex.Offer) error { return o.Withdraw(fxAt.Add(time.Hour)) })
	ids := func(f repository.FlexFilter) []flex.Id {
		f.Limit = 100
		rows, err := e.Flex.List(ctx, f)
		must(t, err)
		var out []flex.Id
		for _, r := range rows {
			out = append(out, r.Id)
		}
		return out
	}
	for name, tc := range map[string]struct {
		f    repository.FlexFilter
		want []flex.Id
	}{
		"site":        {repository.FlexFilter{Site: "WH2"}, []flex.Id{fxID(4)}},
		"shift":       {repository.FlexFilter{Shift: id(2)}, []flex.Id{fxID(3), fxID(2)}},
		"path":        {repository.FlexFilter{Path: "PACK"}, []flex.Id{fxID(3)}},
		"kind":        {repository.FlexFilter{Kind: flex.KindVTO}, []flex.Id{fxID(4)}},
		"state":       {repository.FlexFilter{State: flex.StateClosed}, []flex.Id{fxID(3)}},
		"open":        {repository.FlexFilter{State: flex.StateOpen}, []flex.Id{fxID(1), fxID(2), fxID(4)}},
		"two filters": {repository.FlexFilter{Site: "WH1", State: flex.StateOpen, Path: "PICK"}, []flex.Id{fxID(1), fxID(2)}},
		"none":        {repository.FlexFilter{Site: "WH9"}, nil},
		"every one":   {repository.FlexFilter{}, []flex.Id{fxID(1), fxID(3), fxID(2), fxID(4)}},
	} {
		if got := ids(tc.f); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func flexInvalidFilters(t *testing.T, e Env) {
	for name, f := range map[string]repository.FlexFilter{
		"no limit": {}, "negative limit": {Limit: -1}, "bad kind": {Limit: 1, Kind: "vet"}, "bad state": {Limit: 1, State: "DONE"},
	} {
		if _, err := e.Flex.List(context.Background(), f); !errors.Is(err, repository.ErrInvalidFlexFilter) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func flexCoverage(t *testing.T, e Env) {
	ctx := context.Background()
	key := coverage.Key{Shift: id(1), Path: "PICK"}
	read := func() flex.Coverage {
		var c flex.Coverage
		must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
			var err error
			c, err = e.Flex.ShareCoverage(ctx, flex.Key{Shift: id(1), Path: "PICK"})
			return err
		}))
		return c
	}
	if c := read(); c != (flex.Coverage{}) {
		t.Fatalf("a row that is not stored = %+v", c)
	}
	// a row made by a roster alone: not known
	refresh(t, e, "WH1", covAt, key)
	if c := read(); c.Known || c.Required != 0 {
		t.Fatalf("no plan = %+v", c)
	}
	storePlan(t, e, plan(id(1), "PICK", 4, 1))
	refresh(t, e, "WH1", covAt, key)
	if c := read(); c != (flex.Coverage{Known: true, Required: 4}) {
		t.Fatalf("a plan = %+v", c)
	}
	got, err := e.Flex.Coverage(ctx, []flex.Key{{Shift: id(1), Path: "PICK"}, {Shift: id(1), Path: "PACK"}, {Shift: "x", Path: "PICK"}})
	must(t, err)
	if len(got) != 1 || got[flex.Key{Shift: id(1), Path: "PICK"}] != (flex.Coverage{Known: true, Required: 4}) {
		t.Fatalf("coverage = %+v", got)
	}
	if none, err := e.Flex.Coverage(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("no keys = %v, %v", none, err)
	}
	// a plan of another site than the shift is a mismatch the offers never act on
	seedShift(t, e, 2, "WH2", "MIS", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	mismatched := plan(id(2), "PICK", 4, 1)
	mismatched.Key.ShiftId = "SHIFT-PM"
	storePlan(t, e, mismatched)
	refresh(t, e, "WH1", covAt, coverage.Key{Shift: id(2), Path: "PICK"})
	if c, err := e.Flex.Coverage(ctx, []flex.Key{{Shift: id(2), Path: "PICK"}}); err != nil || !c[flex.Key{Shift: id(2), Path: "PICK"}].SiteMismatch {
		t.Fatalf("a mismatch = %+v, %v", c, err)
	}
}

func flexScheduleCovering(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Schedules.Save(ctx, openSched(t, "WH1", "2026-12-21", "2027-01-03"), 0))
	must(t, e.Schedules.Save(ctx, openSched(t, "WH1", "2027-01-04", "2027-01-17"), 0))
	must(t, e.Schedules.Save(ctx, openSched(t, "WH2", "2026-12-21", "2027-01-17"), 0))
	for name, tc := range map[string]struct {
		site  shared.SiteCode
		day   string
		found bool
		from  string
	}{
		"first day":         {"WH1", "2026-12-21", true, "2026-12-21"},
		"last day":          {"WH1", "2027-01-03", true, "2026-12-21"},
		"first of the next": {"WH1", "2027-01-04", true, "2027-01-04"},
		"before":            {"WH1", "2026-12-20", false, ""},
		"after":             {"WH1", "2027-01-18", false, ""},
		"another site":      {"WH2", "2027-01-10", true, "2026-12-21"},
		"unknown site":      {"WH9", "2027-01-10", false, ""},
	} {
		key, found, err := e.FlexSchedules.ScheduleCovering(ctx, tc.site, localDate(t, tc.day))
		must(t, err)
		if found != tc.found || (found && (key.Site != tc.site || key.From.String() != tc.from)) {
			t.Errorf("%s: %v, %v", name, key, found)
		}
	}
	if _, found, err := e.FlexSchedules.ScheduleCovering(ctx, "", localDate(t, "2026-12-21")); err != nil || found {
		t.Errorf("an empty site = %v, %v", found, err)
	}
}

// The shift an offer is judged by is read as the roster reads it, with the row held in SHARE mode; an id that no shift has is
// not found, and an id a uuid column cannot hold is a miss and not a database error.
func flexShareShift(t *testing.T, e Env) {
	ctx := context.Background()
	night := seedShift(t, e, 1, "WH1", "NIGHT", "2026-12-21T22:00:00-03:00", "2026-12-22T06:00:00-03:00")
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		got, found, err := e.FlexSchedules.ShareShift(ctx, night.Id)
		if err != nil || !found || got.Id != night.Id || got.Site != night.Site || got.Date != night.Date || got.Cancelled ||
			!got.Window.Start.Equal(night.Window.Start) || !got.Window.End.Equal(night.Window.End) {
			t.Fatalf("ShareShift = %+v, %v, %v, want %+v", got, found, err, night)
		}
		for _, missing := range []shared.ScheduledShiftId{id(99), "x", ""} {
			if _, found, err := e.FlexSchedules.ShareShift(ctx, missing); err != nil || found {
				t.Fatalf("ShareShift(%q) = %v, %v", missing, found, err)
			}
		}
		return nil
	}))
	cancelShift(t, e, night.Id)
	got, found, err := e.FlexSchedules.ShareShift(ctx, night.Id)
	if err != nil || !found || !got.Cancelled {
		t.Fatalf("after the cancel: %+v, %v, %v", got, found, err)
	}
}
