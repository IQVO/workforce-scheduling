package usecases_test

import (
	"context"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// spyOffers is the offer repository of the twin that remembers what it was asked: the keys of every LockOpen and the number of
// listings. It sits where the use cases meet the repository, to hold them to what they pass down.
type spyOffers struct {
	ports.FlexOfferRepo
	locked [][]flex.Key
	lists  int
}

func (s *spyOffers) LockOpen(ctx context.Context, keys []flex.Key) ([]*flex.Offer, error) {
	s.locked = append(s.locked, slices.Clone(keys))
	return s.FlexOfferRepo.LockOpen(ctx, keys)
}

func (s *spyOffers) List(ctx context.Context, f repository.FlexFilter) ([]repository.FlexSummary, error) {
	s.lists++
	return s.FlexOfferRepo.List(ctx, f)
}

// The closer asks for the open offers of the keys a change moved: each key once, and never a key of an assignment that names no
// path, which no offer can be about. The order of the locks is the repository's (its contract tests hold it to the byte order).
func TestTheCloserLocksEachKeyOnceAndNeverAPathlessAssignment(t *testing.T) {
	f := newFlexEnv(t)
	spy := &spyOffers{FlexOfferRepo: f.store.FlexOffers()}
	f.closer.Offers = spy
	// two heads on each of two shifts, and one assignment with no path
	f.plan(f.sh["tue"], 4, 1)
	f.plan(f.sh["mon"], 4, 1)
	for _, a := range []struct{ who, shift string }{{"A1", "tue"}, {"A2", "tue"}, {"A1", "mon"}, {"A2", "mon"}} {
		if _, err := f.assign(ref, a.who, f.sh[a.shift], "PICK"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.assign(ref, "A3", f.sh["mon-late"], ""); err != nil {
		t.Fatal(err)
	}
	spy.locked = nil
	if _, err := f.svc.PublishSchedule(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if len(spy.locked) != 1 {
		t.Fatalf("a publication looked for open offers %d times, want once: %v", len(spy.locked), spy.locked)
	}
	want := []flex.Key{{Shift: shared.ScheduledShiftId(f.sh["mon"]), Path: "PICK"}, {Shift: shared.ScheduledShiftId(f.sh["tue"]), Path: "PICK"}}
	if !slices.Equal(spy.locked[0], want) {
		t.Fatalf("keys = %v, want each once: %v", spy.locked[0], want)
	}
	spy.locked = nil
	if _, err := f.assign(ref, "A4", f.sh["tue"], ""); err != nil {
		t.Fatal(err)
	}
	for _, keys := range spy.locked {
		if slices.ContainsFunc(keys, func(k flex.Key) bool { return k.Path == "" }) {
			t.Fatalf("an assignment with no path asked for the offers of %v", keys)
		}
	}
}

// A listing that cannot be served is refused by the use case and never sent to the repository: the repository does not have to
// know every way a request can be wrong.
func TestAnInvalidListingNeverReachesTheRepository(t *testing.T) {
	f := newFlexEnv(t)
	spy := &spyOffers{FlexOfferRepo: f.store.FlexOffers()}
	svc := usecases.NewFlexService(usecases.FlexDeps{
		Offers: spy, Roster: f.store.Roster(), Finder: f.store.FlexSchedules(), Schedules: f.svc, Closer: f.closer, UoW: f.store, Clock: f.clock, Ids: memory.NewSeqIds(),
	})
	for _, q := range []usecases.FlexQuery{{Kind: "vet"}, {State: "done"}, {State: "open"}, {Limit: 501}, {Limit: -1}, {Cursor: "x"}, {ScheduledShiftId: "x"}, {Path: " "}} {
		if _, err := svc.ListFlexOffers(context.Background(), q); err == nil {
			t.Errorf("%+v was accepted", q)
		}
	}
	if spy.lists != 0 {
		t.Fatalf("%d invalid listings reached the repository", spy.lists)
	}
	if _, err := svc.ListFlexOffers(context.Background(), usecases.FlexQuery{State: "OPEN"}); err != nil || spy.lists != 1 {
		t.Fatalf("a valid listing = %v after %d reads of the repository", err, spy.lists)
	}
}
