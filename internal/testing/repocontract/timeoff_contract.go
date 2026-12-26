package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// RunTimeOffContract runs the contract of ports.TimeOffRepo against fresh implementations; Run calls it, so every adapter of
// the port passes it. The facts of the roster that rest on time off (the approved windows and the published assignments) are
// held to theirs in timeoff_facts_contract.go.
func RunTimeOffContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"timeoff-miss": timeOffMiss, "timeoff-round-trip": timeOffRoundTrip, "timeoff-version-guard": timeOffVersionGuard,
		"timeoff-lifecycle-persists": timeOffLifecycle, "timeoff-instants-are-utc": timeOffInstantsAreUTC, "timeoff-rollback": timeOffRollback,
		"timeoff-byte-order": timeOffByteOrder, "timeoff-paging": timeOffPaging, "timeoff-filters": timeOffFilters, "timeoff-invalid-filters": timeOffInvalidFilters,
		"timeoff-approved-windows": timeOffApprovedWindows, "timeoff-published-assignments": timeOffPublishedAssignments, "timeoff-lock-associates": timeOffLockAssociates,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func toID(n int) timeoff.Id { return timeoff.Id(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5e-%012x", n)) }

// toRequest is request n of the associate at the site, from the first to the last of the days of December 2026 (UTC).
func toRequest(t *testing.T, n int, siteCode shared.SiteCode, associate string, from, to int) *timeoff.Request {
	t.Helper()
	w, err := timeoff.InstantWindow(time.Date(2026, 12, from, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, to+1, 0, 0, 0, 0, time.UTC))
	must(t, err)
	r, err := timeoff.Submit(toID(n), siteCode, shared.AssociateId(associate), w, timeoff.ReasonAnnualLeave, created)
	must(t, err)
	return r
}

func saveTimeOff(t *testing.T, e Env, r *timeoff.Request) {
	t.Helper()
	must(t, e.TimeOff.Save(context.Background(), r, 0))
}

// decide loads the request under lock, applies the decision and saves it over the version it loaded.
func decide(t *testing.T, e Env, id timeoff.Id, step func(*timeoff.Request) error) {
	t.Helper()
	ctx := context.Background()
	r, err := e.TimeOff.GetForUpdate(ctx, id)
	must(t, err)
	loaded := int64(r.Version())
	must(t, step(r))
	must(t, e.TimeOff.Save(ctx, r, loaded))
}

func approveAt(at time.Time) func(*timeoff.Request) error {
	return func(r *timeoff.Request) error { return r.Approve(timeoff.Facts{}, at) }
}

func timeOffMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.TimeOff.Get(ctx, toID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of nothing = %v", err)
	}
	if _, err := e.TimeOff.GetForUpdate(ctx, toID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of nothing = %v", err)
	}
	for _, bad := range []timeoff.Id{"", "nope", "0194F3C2-7B1A-7C3E-8A5E-000000000001"} {
		if _, err := e.TimeOff.Get(ctx, bad); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q) = %v, want a miss and not a database error", bad, err)
		}
	}
}

func sameRequest(t *testing.T, got, want *timeoff.Request) {
	t.Helper()
	g, w := got.Snapshot(), want.Snapshot()
	same := g.Id == w.Id && g.Site == w.Site && g.AssociateId == w.AssociateId && g.Reason == w.Reason && g.State == w.State && g.Version == w.Version &&
		g.WindowStart.Equal(w.WindowStart) && g.WindowEnd.Equal(w.WindowEnd) && g.RequestedAt.Equal(w.RequestedAt) && g.ApprovedAt.Equal(w.ApprovedAt) &&
		g.DeclinedAt.Equal(w.DeclinedAt) && g.CancelledAt.Equal(w.CancelledAt) && g.UpdatedAt.Equal(w.UpdatedAt)
	if !same {
		t.Fatalf("stored %+v, want %+v", g, w)
	}
}

func timeOffRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	r := toRequest(t, 1, "WH1", "A-1", 7, 11)
	saveTimeOff(t, e, r)
	got, err := e.TimeOff.Get(ctx, toID(1))
	must(t, err)
	sameRequest(t, got, r)
	locked, err := e.TimeOff.GetForUpdate(ctx, toID(1))
	must(t, err)
	sameRequest(t, locked, r)
	if len(got.PullEvents()) != 0 {
		t.Fatal("a stored request carries no pending event")
	}
}

func timeOffVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	saveTimeOff(t, e, toRequest(t, 1, "WH1", "A-1", 7, 11))
	if err := e.TimeOff.Save(ctx, toRequest(t, 1, "WH1", "A-1", 7, 11), 0); !errors.Is(err, timeoff.ErrConcurrentUpdate) {
		t.Fatalf("a second insert of the id = %v", err)
	}
	r, err := e.TimeOff.GetForUpdate(ctx, toID(1))
	must(t, err)
	must(t, r.Decline(created.Add(time.Hour)))
	if err := e.TimeOff.Save(ctx, r, 7); !errors.Is(err, timeoff.ErrConcurrentUpdate) {
		t.Fatalf("a save over the wrong version = %v", err)
	}
	if err := e.TimeOff.Save(ctx, r, 2); !errors.Is(err, timeoff.ErrConcurrentUpdate) {
		t.Fatalf("a save over the version of the aggregate, which is not the one it loaded = %v", err)
	}
	must(t, e.TimeOff.Save(ctx, r, 1))
	if err := e.TimeOff.Save(ctx, r, 1); !errors.Is(err, timeoff.ErrConcurrentUpdate) {
		t.Fatalf("a second save over the same version = %v", err)
	}
	if err := e.TimeOff.Save(ctx, toRequest(t, 9, "WH1", "A-1", 7, 11), 1); !errors.Is(err, timeoff.ErrConcurrentUpdate) {
		t.Fatalf("an update of a request that is not stored = %v", err)
	}
	if got, _ := e.TimeOff.Get(ctx, toID(1)); got.State() != timeoff.StateDeclined || got.Version() != 2 {
		t.Fatalf("stored %+v", got.Snapshot())
	}
}

func timeOffLifecycle(t *testing.T, e Env) {
	ctx := context.Background()
	saveTimeOff(t, e, toRequest(t, 1, "WH1", "A-1", 7, 11))
	saveTimeOff(t, e, toRequest(t, 2, "WH1", "A-1", 14, 18))
	at := created.Add(time.Hour)
	decide(t, e, toID(1), approveAt(at))
	got, _ := e.TimeOff.Get(ctx, toID(1))
	if got.State() != timeoff.StateApproved || got.Version() != 2 || !got.ApprovedAt().Equal(at) || !got.DeclinedAt().IsZero() || !got.CancelledAt().IsZero() {
		t.Fatalf("approved: %+v", got.Snapshot())
	}
	decide(t, e, toID(1), func(r *timeoff.Request) error { return r.Cancel(at.Add(time.Hour)) })
	got, _ = e.TimeOff.Get(ctx, toID(1))
	if got.State() != timeoff.StateCancelled || got.Version() != 3 || !got.ApprovedAt().Equal(at) || !got.CancelledAt().Equal(at.Add(time.Hour)) {
		t.Fatalf("cancelled after an approval keeps the approval: %+v", got.Snapshot())
	}
	decide(t, e, toID(2), func(r *timeoff.Request) error { return r.Decline(at) })
	got, _ = e.TimeOff.Get(ctx, toID(2))
	if got.State() != timeoff.StateDeclined || !got.DeclinedAt().Equal(at) || !got.ApprovedAt().IsZero() {
		t.Fatalf("declined: %+v", got.Snapshot())
	}
}

func timeOffInstantsAreUTC(t *testing.T, e Env) {
	ctx := context.Background()
	zone := time.FixedZone("far", 5*3600+1800)
	w, err := timeoff.InstantWindow(time.Date(2026, 12, 7, 5, 30, 0, 0, zone), time.Date(2026, 12, 8, 5, 30, 0, 0, zone))
	must(t, err)
	r, err := timeoff.Submit(toID(1), "WH1", "A-1", w, timeoff.ReasonOther, created.In(zone).Add(123456*time.Microsecond))
	must(t, err)
	saveTimeOff(t, e, r)
	got, _ := e.TimeOff.Get(ctx, toID(1))
	if got.Window().Start.Location() != time.UTC || got.RequestedAt().Location() != time.UTC || !got.RequestedAt().Equal(created.Add(123456*time.Microsecond)) {
		t.Fatalf("stored %+v, want the instants in UTC with their microseconds", got.Snapshot())
	}
}

func timeOffRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.TimeOff.Save(ctx, toRequest(t, 1, "WH1", "A-1", 7, 11), 0))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.TimeOff.Get(ctx, toID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a rolled back save is stored: %v", err)
	}
}

// The listing is ordered by (site, associate, id) in byte order: capitals before lower case, the slash and non-ASCII
// letters where their bytes put them, and no locale of the database in it.
func timeOffByteOrder(t *testing.T, e Env) {
	ctx := context.Background()
	keys := [][2]string{{"WH1", "b"}, {"WH1", "B"}, {"WH1", "a/b"}, {"WH1", "é"}, {"wh1", "a"}, {"WH10", "a"}, {"WH1", "a"}, {"WH-2", "z"}}
	for i, k := range keys {
		saveTimeOff(t, e, toRequest(t, i+1, shared.SiteCode(k[0]), k[1], 7, 8))
	}
	got, err := e.TimeOff.List(ctx, repository.TimeOffFilter{Limit: 100})
	must(t, err)
	want := [][2]string{{"WH-2", "z"}, {"WH1", "B"}, {"WH1", "a"}, {"WH1", "a/b"}, {"WH1", "b"}, {"WH1", "é"}, {"WH10", "a"}, {"wh1", "a"}}
	if len(got) != len(want) {
		t.Fatalf("listed %d, want %d", len(got), len(want))
	}
	for i, r := range got {
		if r.Site().String() != want[i][0] || r.Associate().String() != want[i][1] {
			t.Fatalf("row %d = %s/%s, want %s/%s", i, r.Site(), r.Associate(), want[i][0], want[i][1])
		}
	}
}

func timeOffPaging(t *testing.T, e Env) {
	ctx := context.Background()
	for n := 1; n <= 5; n++ {
		saveTimeOff(t, e, toRequest(t, n, "WH1", "A-1", n, n)) // the same associate: the id breaks the tie
	}
	var after *repository.TimeOffCursor
	var seen []timeoff.Id
	for {
		page, err := e.TimeOff.List(ctx, repository.TimeOffFilter{Limit: 2, After: after})
		must(t, err)
		for _, r := range page {
			seen = append(seen, r.Id())
		}
		if len(page) < 2 {
			break
		}
		last := page[len(page)-1]
		after = &repository.TimeOffCursor{Site: last.Site(), Associate: last.Associate(), Id: last.Id()}
	}
	if len(seen) != 5 {
		t.Fatalf("paged %v", seen)
	}
	for i, id := range seen {
		if id != toID(i+1) {
			t.Fatalf("page order %v", seen)
		}
	}
	// A request inserted between two pages, behind the cursor, is not seen again and none of the others is skipped.
	cursor := &repository.TimeOffCursor{Site: "WH1", Associate: "A-1", Id: toID(2)}
	saveTimeOff(t, e, toRequest(t, 6, "WH1", "A-0", 1, 1))
	rest, err := e.TimeOff.List(ctx, repository.TimeOffFilter{Limit: 100, After: cursor})
	must(t, err)
	if len(rest) != 3 || rest[0].Id() != toID(3) {
		t.Fatalf("after the cursor: %d rows, first %v", len(rest), rest[0].Id())
	}
}

func timeOffFilters(t *testing.T, e Env) {
	ctx := context.Background()
	saveTimeOff(t, e, toRequest(t, 1, "WH1", "A-1", 7, 11))
	saveTimeOff(t, e, toRequest(t, 2, "WH1", "A-2", 14, 18))
	saveTimeOff(t, e, toRequest(t, 3, "WH2", "A-1", 11, 14))
	decide(t, e, toID(2), approveAt(created.Add(time.Hour)))
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		f    repository.TimeOffFilter
		want []int
	}{
		"nothing":                   {repository.TimeOffFilter{}, []int{1, 2, 3}},
		"a site":                    {repository.TimeOffFilter{Site: "WH1"}, []int{1, 2}},
		"an associate":              {repository.TimeOffFilter{Associate: "A-1"}, []int{1, 3}},
		"a state":                   {repository.TimeOffFilter{State: timeoff.StateApproved}, []int{2}},
		"a state nobody is in":      {repository.TimeOffFilter{State: timeoff.StateDeclined}, nil},
		"a site and an associate":   {repository.TimeOffFilter{Site: "WH2", Associate: "A-1"}, []int{3}},
		"the span, both ends":       {repository.TimeOffFilter{From: day(11), To: day(12)}, []int{1, 3}},
		"a span that touches":       {repository.TimeOffFilter{From: day(12), To: day(14)}, []int{3}},
		"a span after request 1":    {repository.TimeOffFilter{From: day(12)}, []int{2, 3}},
		"a span before request 2":   {repository.TimeOffFilter{To: day(14)}, []int{1, 3}},
		"the span ends at a start":  {repository.TimeOffFilter{To: day(7)}, nil},
		"the span starts at an end": {repository.TimeOffFilter{From: day(12)}, []int{2, 3}},
		"all of it":                 {repository.TimeOffFilter{Site: "WH1", Associate: "A-2", State: timeoff.StateApproved, From: day(14), To: day(15)}, []int{2}},
	} {
		tc.f.Limit = 100
		got, err := e.TimeOff.List(ctx, tc.f)
		must(t, err)
		if len(got) != len(tc.want) {
			t.Errorf("%s: listed %d, want %v", name, len(got), tc.want)
			continue
		}
		for i, r := range got {
			if r.Id() != toID(tc.want[i]) {
				t.Errorf("%s: row %d is %s", name, i, r.Id())
			}
		}
	}
}

func timeOffInvalidFilters(t *testing.T, e Env) {
	for name, f := range map[string]repository.TimeOffFilter{
		"no limit": {}, "a negative limit": {Limit: -1}, "a state that is not one": {Limit: 1, State: "PENDING"},
		"a span that is empty": {Limit: 1, From: created, To: created}, "a span that ends before it starts": {Limit: 1, From: created, To: created.Add(-time.Hour)},
	} {
		if _, err := e.TimeOff.List(context.Background(), f); !errors.Is(err, repository.ErrInvalidTimeOffFilter) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
