package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// A request that can never be valid is refused as what it is whatever the state of the key: with an offer standing it was a
// retryable "an offer exists" and only without one the 422 it deserves.
func TestARequestThatCanNeverBeValidIsRefusedAsInvalidWhileAnOfferStands(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	standing := f.open(f.vet(f.sh["mon"], 1))
	for name, tc := range map[string]struct {
		edit func(c *usecases.OpenFlexOfferCmd)
		want error
	}{
		"no heads":                        {func(c *usecases.OpenFlexOfferCmd) { c.Heads = 0 }, flex.ErrInvalidHeads},
		"a hundred and one heads":         {func(c *usecases.OpenFlexOfferCmd) { c.Heads = 101 }, flex.ErrInvalidHeads},
		"a window that is not one":        {func(c *usecases.OpenFlexOfferCmd) { c.OpensAt, c.ClosesAt = f.at(5), f.at(5) }, flex.ErrInvalidWindow},
		"a window that is not an instant": {func(c *usecases.OpenFlexOfferCmd) { c.ClosesAt = "tomorrow" }, flex.ErrInvalidWindow},
		"a window after the shift":        {func(c *usecases.OpenFlexOfferCmd) { c.ClosesAt = "2026-12-30T00:00:00Z" }, flex.ErrWindowAfterShift},
		"another site":                    {func(c *usecases.OpenFlexOfferCmd) { c.Site = "WH2" }, flex.ErrSiteMismatch},
		"a reason of the other kind":      {func(c *usecases.OpenFlexOfferCmd) { c.Reason = "OVERSTAFFED" }, flex.ErrInvalidReason},
	} {
		cmd := f.vet(f.sh["mon"], 1)
		tc.edit(&cmd)
		if _, err := f.flex.OpenFlexOffer(context.Background(), cmd); !errors.Is(err, tc.want) || errors.Is(err, flex.ErrOpenOfferExists) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	same(t, "the standing offer", f.get(standing.Id).State, "OPEN")
}

// An opening the roster would refuse for a request that can never be valid does nothing: the window that was over is still to
// be closed by the next request that is fine, and not by one that was refused.
func TestARefusedOpeningLeavesAnOfferWhoseWindowIsOverAsItWas(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	standing := f.open(f.vet(f.sh["mon"], 1))
	before := len(f.flexEvents())
	f.clock.Set(t0.Add(25 * time.Hour))
	bad := f.vet(f.sh["mon"], 0)
	bad.OpensAt, bad.ClosesAt = f.at(25), f.at(30)
	if _, err := f.flex.OpenFlexOffer(context.Background(), bad); !errors.Is(err, flex.ErrInvalidHeads) {
		t.Fatalf("got %v", err)
	}
	same(t, "events", len(f.flexEvents()), before)
	same(t, "state", f.get(standing.Id).State, "OPEN")
}
