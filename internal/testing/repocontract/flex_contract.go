package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunFlexContract runs the contract of ports.FlexOfferRepo and ports.FlexSchedules against fresh implementations; Run calls it, so
// every adapter of the ports passes it.
func RunFlexContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"flex-miss": flexMiss, "flex-round-trip": flexRoundTrip, "flex-version-guard": flexVersionGuard, "flex-heads-persist-in-order": flexHeadsPersist,
		"flex-instants-are-utc": flexInstantsAreUTC, "flex-one-open-offer-per-key": flexOneOpenPerKey, "flex-lock-open": flexLockOpen,
		"flex-lock-open-of-shift": flexLockOpenOfShift, "flex-byte-order": flexByteOrder, "flex-paging": flexPaging, "flex-filters": flexFilters,
		"flex-invalid-filters": flexInvalidFilters, "flex-coverage": flexCoverage, "flex-schedule-covering": flexScheduleCovering, "flex-rollback": flexRollback,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func fxID(n int) flex.Id { return flex.Id(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5f-%012x", n)) }

var fxAt = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

// fxOffer is offer n, a VET of heads heads on the shift and path, opened at fxAt with a window of a day over a gap of 90.
func fxOffer(t *testing.T, n int, shift shared.ScheduledShiftId, path shared.QualificationName, heads int) *flex.Offer {
	t.Helper()
	o, err := flex.Open(fxID(n), "WH1", shift, path, flex.KindVET, heads, flex.Window{Opens: fxAt, Closes: fxAt.Add(24 * time.Hour)}, flex.ReasonUnderstaffed,
		flex.Shift{Site: "WH1", Start: fxAt.Add(48 * time.Hour), End: fxAt.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 100, Published: 10}, fxAt)
	must(t, err)
	return o
}

func saveFlex(t *testing.T, e Env, o *flex.Offer) {
	t.Helper()
	must(t, e.Flex.Save(context.Background(), o, 0))
}

// updateFlex loads the offer under lock, applies the step and saves it over the version it loaded.
func updateFlex(t *testing.T, e Env, id flex.Id, step func(*flex.Offer) error) {
	t.Helper()
	ctx := context.Background()
	o, err := e.Flex.GetForUpdate(ctx, id)
	must(t, err)
	loaded := int64(o.Version())
	must(t, step(o))
	must(t, e.Flex.Save(ctx, o, loaded))
}

func accepting(who string, at time.Time) func(*flex.Offer) error {
	return func(o *flex.Offer) error { _, err := o.Accept(shared.AssociateId(who), at); return err }
}

func sameOffer(t *testing.T, got, want *flex.Offer) {
	t.Helper()
	g, w := got.Snapshot(), want.Snapshot()
	same := g.Id == w.Id && g.Site == w.Site && g.ShiftId == w.ShiftId && g.Path == w.Path && g.Kind == w.Kind && g.Heads == w.Heads && g.Reason == w.Reason &&
		g.State == w.State && g.CloseReason == w.CloseReason && g.Version == w.Version && g.Opens.Equal(w.Opens) && g.Closes.Equal(w.Closes) &&
		g.OpenedAt.Equal(w.OpenedAt) && g.ClosedAt.Equal(w.ClosedAt) && g.UpdatedAt.Equal(w.UpdatedAt) && len(g.Acceptances) == len(w.Acceptances)
	for i := range g.Acceptances {
		same = same && g.Acceptances[i].AssociateId == w.Acceptances[i].AssociateId && g.Acceptances[i].At.Equal(w.Acceptances[i].At)
	}
	if !same {
		t.Fatalf("stored %+v, want %+v", g, w)
	}
}

func flexMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.Flex.Get(ctx, fxID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of nothing = %v", err)
	}
	if _, err := e.Flex.GetForUpdate(ctx, fxID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of nothing = %v", err)
	}
	for _, bad := range []flex.Id{"", "nope", "0194F3C2-7B1A-7C3E-8A5F-000000000001"} {
		if _, err := e.Flex.Get(ctx, bad); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q) = %v, want a miss and not a database error", bad, err)
		}
		if _, err := e.Flex.GetForUpdate(ctx, bad); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetForUpdate(%q) = %v, want a miss and not a database error", bad, err)
		}
	}
}

func flexRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	o := fxOffer(t, 1, id(1), "PICK", 3)
	saveFlex(t, e, o)
	got, err := e.Flex.Get(ctx, fxID(1))
	must(t, err)
	sameOffer(t, got, o)
	locked, err := e.Flex.GetForUpdate(ctx, fxID(1))
	must(t, err)
	sameOffer(t, locked, o)
	if len(got.PullEvents()) != 0 {
		t.Fatal("a stored offer carries no pending event")
	}
	// a VTO and a path with a slash and a space
	v, err := flex.Open(fxID(2), "WH1", id(2), "PICK / A b", flex.KindVTO, 2, flex.Window{Opens: fxAt, Closes: fxAt.Add(time.Hour)}, flex.ReasonLowVolume,
		flex.Shift{Site: "WH1", Start: fxAt.Add(48 * time.Hour), End: fxAt.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 1, Published: 9}, fxAt)
	must(t, err)
	saveFlex(t, e, v)
	back, err := e.Flex.Get(ctx, fxID(2))
	must(t, err)
	sameOffer(t, back, v)
}

func flexVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 3))
	if err := e.Flex.Save(ctx, fxOffer(t, 1, id(1), "PICK", 3), 0); !errors.Is(err, flex.ErrConcurrentUpdate) {
		t.Fatalf("a second insert of the id = %v", err)
	}
	o, err := e.Flex.GetForUpdate(ctx, fxID(1))
	must(t, err)
	_, err = o.Accept("A1", fxAt.Add(time.Hour))
	must(t, err)
	if err := e.Flex.Save(ctx, o, 7); !errors.Is(err, flex.ErrConcurrentUpdate) {
		t.Fatalf("a save over the wrong version = %v", err)
	}
	if err := e.Flex.Save(ctx, o, 2); !errors.Is(err, flex.ErrConcurrentUpdate) {
		t.Fatalf("a save over the version of the aggregate, which is not the one it loaded = %v", err)
	}
	must(t, e.Flex.Save(ctx, o, 1))
	if err := e.Flex.Save(ctx, o, 1); !errors.Is(err, flex.ErrConcurrentUpdate) {
		t.Fatalf("a second save over the same version = %v", err)
	}
	if err := e.Flex.Save(ctx, fxOffer(t, 9, id(9), "PICK", 3), 1); !errors.Is(err, flex.ErrConcurrentUpdate) {
		t.Fatalf("an update of an offer that is not stored = %v", err)
	}
	got, _ := e.Flex.Get(ctx, fxID(1))
	if got.HeadsAccepted() != 1 || got.Version() != 2 {
		t.Fatalf("stored %+v", got.Snapshot())
	}
}

func flexHeadsPersist(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 3))
	plus5 := time.FixedZone("x", 5*3600)
	updateFlex(t, e, fxID(1), accepting("B-2", fxAt.Add(time.Hour).In(plus5)))
	updateFlex(t, e, fxID(1), accepting("A-1", fxAt.Add(2*time.Hour)))
	got, err := e.Flex.Get(ctx, fxID(1))
	must(t, err)
	acc := got.Acceptances()
	if len(acc) != 2 || acc[0].Associate != "B-2" || acc[1].Associate != "A-1" || !acc[0].At.Equal(fxAt.Add(time.Hour)) || got.Version() != 3 {
		t.Fatalf("acceptances = %+v version %d: the heads are kept in the order they were taken, not the order of the ids", acc, got.Version())
	}
	updateFlex(t, e, fxID(1), accepting("C-3", fxAt.Add(3*time.Hour)))
	got, _ = e.Flex.Get(ctx, fxID(1))
	if got.State() != flex.StateFilled || got.HeadsAccepted() != 3 || got.Version() != 5 || !got.ClosedAt().Equal(fxAt.Add(3*time.Hour)) || got.CloseReason() != flex.CloseFilled {
		t.Fatalf("filled: %+v", got.Snapshot())
	}
	// a listing serves the count without the heads
	rows, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 10})
	must(t, err)
	if len(rows) != 1 || rows[0].HeadsAccepted != 3 || rows[0].State != flex.StateFilled || rows[0].CloseReason != flex.CloseFilled || rows[0].Version != 5 {
		t.Fatalf("rows = %+v", rows)
	}
}

func flexInstantsAreUTC(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 3))
	plus3 := time.FixedZone("x", 3*3600)
	updateFlex(t, e, fxID(1), accepting("A-1", fxAt.Add(time.Hour).In(plus3)))
	got, _ := e.Flex.Get(ctx, fxID(1))
	for _, at := range []time.Time{got.Window().Opens, got.Window().Closes, got.OpenedAt(), got.UpdatedAt(), got.Acceptances()[0].At} {
		if at.Location() != time.UTC {
			t.Fatalf("%v is not in UTC", at)
		}
	}
	rows, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 10})
	must(t, err)
	for _, at := range []time.Time{rows[0].Opens, rows[0].Closes, rows[0].OpenedAt, rows[0].UpdatedAt} {
		if at.Location() != time.UTC {
			t.Fatalf("%v is not in UTC", at)
		}
	}
}

func flexOneOpenPerKey(t *testing.T, e Env) {
	ctx := context.Background()
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 3))
	if err := e.Flex.Save(ctx, fxOffer(t, 2, id(1), "PICK", 1), 0); !errors.Is(err, flex.ErrOpenOfferExists) {
		t.Fatalf("a second open offer of the key = %v", err)
	}
	saveFlex(t, e, fxOffer(t, 3, id(1), "PACK", 1)) // another path
	saveFlex(t, e, fxOffer(t, 4, id(2), "PICK", 1)) // another shift
	if _, err := e.Flex.Get(ctx, fxID(2)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the refused offer was stored: %v", err)
	}
	// once the first one ended, the key is free again, and the ended offers pile up beside the open one
	updateFlex(t, e, fxID(1), func(o *flex.Offer) error { return o.Withdraw(fxAt.Add(time.Hour)) })
	saveFlex(t, e, fxOffer(t, 5, id(1), "PICK", 2))
	updateFlex(t, e, fxID(5), func(o *flex.Offer) error { return o.Withdraw(fxAt.Add(2 * time.Hour)) })
	saveFlex(t, e, fxOffer(t, 6, id(1), "PICK", 2))
	rows, err := e.Flex.List(ctx, repository.FlexFilter{Shift: id(1), Path: "PICK", Limit: 10})
	must(t, err)
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
}

func flexRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		if err := e.Flex.Save(ctx, fxOffer(t, 1, id(1), "PICK", 3), 0); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.Flex.Get(ctx, fxID(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a rolled back offer is stored: %v", err)
	}
	saveFlex(t, e, fxOffer(t, 1, id(1), "PICK", 3))
	err = e.UoW.Do(ctx, func(ctx context.Context) error {
		o, err := e.Flex.GetForUpdate(ctx, fxID(1))
		if err != nil {
			return err
		}
		if _, err := o.Accept("A-1", fxAt.Add(time.Hour)); err != nil {
			return err
		}
		if err := e.Flex.Save(ctx, o, 1); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	got, _ := e.Flex.Get(ctx, fxID(1))
	if got.HeadsAccepted() != 0 || got.Version() != 1 {
		t.Fatalf("a rolled back head is stored: %+v", got.Snapshot())
	}
}
