package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// An offer whose window is over stays OPEN until something touches it (nothing closes it by the passing of time), and the reads
// say so: expired is derived at the read from the clock, never stored. It is true from the closing instant (the closing is
// excluded from the window) and only while the offer is OPEN.
func TestAnOpenOfferIsExpiredFromTheInstantItsWindowCloses(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	off := f.open(f.vet(f.sh["mon"], 2)) // closes at t0 + 24 h
	closes := t0.Add(24 * time.Hour)
	for name, tc := range map[string]struct {
		at   time.Time
		want bool
	}{
		"as it opens":            {t0, false},
		"a nanosecond before":    {closes.Add(-time.Nanosecond), false},
		"at the closing instant": {closes, true},
		"a nanosecond after":     {closes.Add(time.Nanosecond), true},
		"a day after":            {closes.Add(24 * time.Hour), true},
	} {
		f.clock.Set(tc.at)
		same(t, name+": get", f.get(off.Id).Expired, tc.want)
		page, err := f.flex.ListFlexOffers(context.Background(), usecases.FlexQuery{Site: "WH1"})
		must(t, err)
		same(t, name+": list", page.Items[0].Expired, tc.want)
	}
	same(t, "the state stays as stored", f.get(off.Id).State, "OPEN")
	same(t, "no event is raised by a read", len(f.flexEvents()), 1)
}

func TestAnOfferThatEndedIsNeverExpired(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	filled := f.open(f.vet(f.sh["mon"], 1))
	f.mustAccept(filled.Id, "A2")
	f.clock.Set(t0.Add(48 * time.Hour))
	same(t, "a filled offer", f.get(filled.Id).Expired, false)
	f.clock.Set(t0)
	f.plan(f.sh["tue"], 3, 1)
	other := f.open(f.vet(f.sh["tue"], 1))
	_, err := f.flex.CloseFlexOffer(context.Background(), other.Id)
	must(t, err)
	f.clock.Set(t0.Add(48 * time.Hour))
	same(t, "a closed offer", f.get(other.Id).Expired, false)
}

// An acceptance after the closing instant is refused, the offer is as it was and it still says it is expired.
func TestAnAcceptanceAtTheClosingInstantIsRefusedAndTheOfferIsExpired(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	off := f.open(f.vet(f.sh["mon"], 2))
	f.clock.Set(t0.Add(24*time.Hour - time.Nanosecond))
	if _, err := f.accept(off.Id, "A2"); err != nil {
		t.Fatalf("a head a nanosecond before the closing: %v", err)
	}
	f.clock.Set(t0.Add(24 * time.Hour))
	if _, err := f.accept(off.Id, "A3"); !errors.Is(err, flex.ErrOutsideWindow) {
		t.Fatalf("a head at the closing instant = %v, want %v", err, flex.ErrOutsideWindow)
	}
	got := f.get(off.Id)
	same(t, "heads", got.HeadsAccepted, 1)
	same(t, "expired", got.Expired, true)
	replay, err := f.accept(off.Id, "A2")
	must(t, err)
	same(t, "a replay says it too", replay.Expired, true)
}
