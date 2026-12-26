package repocontract

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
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
		"flex-invalid-filters": flexInvalidFilters, "flex-coverage": flexCoverage, "flex-schedule-covering": flexScheduleCovering, "flex-share-shift": flexShareShift, "flex-rollback": flexRollback,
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
	if g, w := utcSnapshot(got.Snapshot()), utcSnapshot(want.Snapshot()); !reflect.DeepEqual(g, w) {
		t.Fatalf("stored %+v, want %+v", g, w)
	}
}

// utcSnapshot is the snapshot with every instant in UTC, so that two snapshots of one instant compare equal.
func utcSnapshot(s flex.Snapshot) flex.Snapshot {
	s.Opens, s.Closes, s.OpenedAt, s.ClosedAt, s.UpdatedAt = s.Opens.UTC(), s.Closes.UTC(), s.OpenedAt.UTC(), s.ClosedAt.UTC(), s.UpdatedAt.UTC()
	acc := make([]flex.AcceptanceSnapshot, len(s.Acceptances))
	for i, a := range s.Acceptances {
		acc[i] = flex.AcceptanceSnapshot{AssociateId: a.AssociateId, At: a.At.UTC()}
	}
	s.Acceptances = acc
	return s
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
	var heads []string
	for _, a := range got.Acceptances() {
		heads = append(heads, a.Associate.String()+"@"+a.At.UTC().Format(time.RFC3339))
	}
	if want := []string{"B-2@" + fxAt.Add(time.Hour).UTC().Format(time.RFC3339), "A-1@" + fxAt.Add(2*time.Hour).UTC().Format(time.RFC3339)}; !slices.Equal(heads, want) || got.Version() != 3 {
		t.Fatalf("acceptances = %v version %d, want %v: the heads are kept in the order they were taken, not the order of the ids", heads, got.Version(), want)
	}
	updateFlex(t, e, fxID(1), accepting("C-3", fxAt.Add(3*time.Hour)))
	got, _ = e.Flex.Get(ctx, fxID(1))
	filled := fmt.Sprint(got.State(), got.HeadsAccepted(), got.Version(), got.CloseReason(), got.ClosedAt().UTC().Format(time.RFC3339))
	if want := fmt.Sprint(flex.StateFilled, 3, 5, flex.CloseFilled, fxAt.Add(3*time.Hour).UTC().Format(time.RFC3339)); filled != want {
		t.Fatalf("filled: %s, want %s", filled, want)
	}
	// a listing serves the count without the heads
	rows, err := e.Flex.List(ctx, repository.FlexFilter{Limit: 10})
	must(t, err)
	if len(rows) != 1 || fmt.Sprint(rows[0].HeadsAccepted, rows[0].State, rows[0].CloseReason, rows[0].Version) != fmt.Sprint(3, flex.StateFilled, flex.CloseFilled, 5) {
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
