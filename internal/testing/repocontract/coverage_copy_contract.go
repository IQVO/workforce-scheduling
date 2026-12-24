package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// A plan is stored with every field it carries: an absent shift start stays absent, a start keeps its microsecond
// and is read back in UTC, a legacy plan keeps no scheduled shift.
func requirementsRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	r := plan(id(1), "PICK", 15, 3)
	r.ShiftStart = time.Date(2026, 10, 5, 5, 0, 0, 123456000, time.FixedZone("x", -3*3600))
	r.HeadsSource, r.Hours = coverage.SourceForecast, 7.25
	legacy := plan("", "PACK", 0, 1)
	legacy.Key.ShiftId = "LEGACY ÅÄ"
	storePlan(t, e, r)
	storePlan(t, e, legacy)
	if _, found, err := e.Requirements.GetForUpdate(ctx, coverage.PlanKey{Site: "WH1", ShiftId: "NOPE", Path: "PICK"}); err != nil || found {
		t.Fatalf("a plan nobody sent: found=%v err=%v", found, err)
	}
	for _, want := range []coverage.Requirement{r, legacy} {
		var got coverage.Requirement
		var found bool
		must(t, e.UoW.Do(ctx, func(ctx context.Context) (err error) {
			got, found, err = e.Requirements.GetForUpdate(ctx, want.Key)
			return err
		}))
		want = want.Normalised()
		if !found || got.Key != want.Key || got.PlannedHeads != want.PlannedHeads || got.Hours != want.Hours || got.HeadsSource != want.HeadsSource ||
			got.ScheduledShift != want.ScheduledShift || got.Version != want.Version || !got.ShiftStart.Equal(want.ShiftStart) || got.ShiftStart.IsZero() != want.ShiftStart.IsZero() {
			t.Fatalf("stored plan %+v, want %+v", got, want)
		}
		if !got.ShiftStart.IsZero() && got.ShiftStart.Location() != time.UTC {
			t.Fatalf("the shift start is read back in %v, want UTC", got.ShiftStart.Location())
		}
	}
}

// Only a higher version replaces a stored plan: the store's own guard, whatever the caller checked.
func requirementsVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	storePlan(t, e, plan(id(1), "PICK", 5, 3))
	for _, v := range []int64{3, 2, 1} {
		var changed bool
		must(t, e.UoW.Do(ctx, func(ctx context.Context) (err error) {
			changed, err = e.Requirements.Save(ctx, plan(id(1), "PICK", 99, v), covAt)
			return err
		}))
		if changed {
			t.Fatalf("version %d replaced version 3", v)
		}
	}
	later := plan(id(2), "PICK", 6, 4)
	later.ShiftStart = time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	storePlan(t, e, later)
	var got coverage.Requirement
	must(t, e.UoW.Do(ctx, func(ctx context.Context) (err error) {
		got, _, err = e.Requirements.GetForUpdate(ctx, plan(id(1), "PICK", 0, 1).Key)
		return err
	}))
	if got.PlannedHeads != 6 || got.Version != 4 || got.ScheduledShift != id(2) || !got.ShiftStart.Equal(later.ShiftStart) {
		t.Fatalf("after a higher version: %+v", got)
	}
}

func consumedClaims(t *testing.T, e Env) {
	ctx := context.Background()
	claim := func(consumer, eventID string) bool {
		var isNew bool
		must(t, e.UoW.Do(ctx, func(ctx context.Context) (err error) {
			isNew, err = e.Consumed.Claim(ctx, consumer, eventID)
			return err
		}))
		return isNew
	}
	if !claim("labour-plan", "evt-1") || claim("labour-plan", "evt-1") || !claim("labour-plan", "evt-2") {
		t.Fatal("the first claim of an id wins, the second is refused, another id is new")
	}
	if !claim("other-consumer", "evt-1") {
		t.Fatal("a claim belongs to its consumer")
	}
}

func consumedClaimRolledBack(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		if isNew, err := e.Consumed.Claim(ctx, "labour-plan", "evt-1"); err != nil || !isNew {
			t.Fatalf("claim = %v, %v", isNew, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		if isNew, err := e.Consumed.Claim(ctx, "labour-plan", "evt-1"); err != nil || !isNew {
			t.Fatalf("a rolled-back claim must be released: %v, %v", isNew, err)
		}
		return nil
	}))
}

func coverageRolledBack(t *testing.T, e Env) {
	ctx := context.Background()
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	storePlan(t, e, plan(sh.Id, "PICK", 2, 1))
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		if _, err := e.Coverage.Refresh(ctx, []coverage.Target{{Key: key, Site: "WH1"}}, covAt); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if _, err := e.CoverageRead.Get(ctx, key); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back row is stored: %v", err)
	}
}

func coverageReaderGet(t *testing.T, e Env) {
	if _, err := e.CoverageRead.Get(context.Background(), coverage.Key{Shift: id(1), Path: "PICK"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing row = %v, want ErrNotFound", err)
	}
	storePlan(t, e, plan(id(1), "PICK", 2, 1))
	refresh(t, e, "WH1", covAt, coverage.Key{Shift: id(1), Path: "PICK"})
	got := row(t, e, coverage.Key{Shift: id(1), Path: "PICK"})
	if got.Site != "WH1" || got.Required != 2 || got.Gap != 2 || got.Version != 1 || !got.UpdatedAt.Equal(covAt) || got.UpdatedAt.Location() != time.UTC || !got.Announced || got.LastGap != 2 {
		t.Fatalf("row = %+v", got)
	}
}

// seedRows stores rows on sites and paths whose byte order differs from the order of their characters.
func seedRows(t *testing.T, e Env) []coverage.Row {
	t.Helper()
	i := 0
	for _, site := range []shared.SiteCode{"WH1", "WH10", "WH2", "ÅWH", "wh1"} {
		for _, path := range []shared.QualificationName{"PICK", "PACK", "É", "Z", "a"} {
			i++
			r := plan(id(i), path, i%4, 1)
			r.Key.Site, r.Key.ShiftId = site, fmt.Sprintf("S%d", i)
			storePlan(t, e, r)
			refresh(t, e, site, covAt, coverage.Key{Shift: r.ScheduledShift, Path: path})
		}
	}
	entries, err := e.CoverageRead.List(context.Background(), repository.CoverageFilter{Limit: 100})
	must(t, err)
	return rowsOf(entries)
}

func rowsOf(entries []repository.CoverageEntry) []coverage.Row {
	rows := make([]coverage.Row, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, e.Row)
	}
	return rows
}

func coverageReaderList(t *testing.T, e Env) {
	all := seedRows(t, e)
	for i := 1; i < len(all); i++ {
		a, b := all[i-1], all[i]
		if string(a.Site) > string(b.Site) || (a.Site == b.Site && a.Key.Compare(b.Key) >= 0) {
			t.Fatalf("rows %d and %d are out of byte order: %v then %v", i-1, i, a.Key, b.Key)
		}
	}
	var walked []coverage.Row
	var after *repository.CoveragePosition
	for {
		page, err := e.CoverageRead.List(context.Background(), repository.CoverageFilter{Limit: 4, After: after})
		must(t, err)
		walked = append(walked, rowsOf(page)...)
		if len(page) < 4 {
			break
		}
		last := page[len(page)-1].Row
		after = &repository.CoveragePosition{Site: last.Site, Key: last.Key}
	}
	if len(walked) != len(all) {
		t.Fatalf("keyset walk found %d rows, the full list has %d", len(walked), len(all))
	}
	for i := range all {
		if walked[i].Key != all[i].Key || walked[i].Site != all[i].Site {
			t.Fatalf("keyset walk differs at %d: %v vs %v", i, walked[i].Key, all[i].Key)
		}
	}
}

func coverageReaderFilters(t *testing.T, e Env) {
	all := seedRows(t, e)
	ctx := context.Background()
	count := func(f repository.CoverageFilter, keep func(coverage.Row) bool) {
		t.Helper()
		f.Limit = 100
		got, err := e.CoverageRead.List(ctx, f)
		must(t, err)
		n := 0
		for _, r := range all {
			if keep(r) {
				n++
			}
		}
		if len(got) != n || n == 0 {
			t.Fatalf("filter %+v found %d rows, want %d (and some)", f, len(got), n)
		}
	}
	count(repository.CoverageFilter{Site: "WH1"}, func(r coverage.Row) bool { return r.Site == "WH1" })
	count(repository.CoverageFilter{Path: "É"}, func(r coverage.Row) bool { return r.Key.Path == "É" })
	count(repository.CoverageFilter{Shift: id(2)}, func(r coverage.Row) bool { return r.Key.Shift == id(2) })
	count(repository.CoverageFilter{Gap: repository.GapOpen}, func(r coverage.Row) bool { return r.Gap > 0 })
	count(repository.CoverageFilter{Gap: repository.GapClosed}, func(r coverage.Row) bool { return r.Gap == 0 })
	count(repository.CoverageFilter{Site: "WH2", Path: "PICK", Gap: repository.GapOpen}, func(r coverage.Row) bool { return r.Site == "WH2" && r.Key.Path == "PICK" && r.Gap > 0 })
}

func coverageReaderUnmatched(t *testing.T, e Env) {
	ctx := context.Background()
	for i, shift := range []string{"S3", "S1", "S2", "É"} {
		r := plan("", "PICK", i, 1)
		r.Key.ShiftId = shift
		storePlan(t, e, r)
	}
	storePlan(t, e, plan(id(1), "PICK", 1, 1)) // matched: never listed
	if n, err := e.CoverageRead.CountUnmatched(ctx); err != nil || n != 4 {
		t.Fatalf("CountUnmatched = %d, %v", n, err)
	}
	var got []string
	var after *coverage.PlanKey
	for {
		page, err := e.CoverageRead.Unmatched(ctx, repository.UnmatchedFilter{Limit: 3, After: after})
		must(t, err)
		for _, r := range page {
			got = append(got, r.Key.ShiftId)
		}
		if len(page) < 3 {
			break
		}
		after = &page[len(page)-1].Key
	}
	if fmt.Sprint(got) != "[S1 S2 S3 É]" {
		t.Fatalf("unmatched in byte order = %v", got)
	}
}

func coverageReaderInvalid(t *testing.T, e Env) {
	ctx := context.Background()
	for _, f := range []repository.CoverageFilter{{Limit: 0}, {Limit: -1}, {Limit: 5, Gap: "half"}} {
		if _, err := e.CoverageRead.List(ctx, f); !errors.Is(err, repository.ErrInvalidCoverageFilter) {
			t.Errorf("List(%+v) = %v, want ErrInvalidCoverageFilter", f, err)
		}
	}
	if _, err := e.CoverageRead.Unmatched(ctx, repository.UnmatchedFilter{Limit: 0}); !errors.Is(err, repository.ErrInvalidCoverageFilter) {
		t.Errorf("Unmatched with no limit = %v", err)
	}
}
