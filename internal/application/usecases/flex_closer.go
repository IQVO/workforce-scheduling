package usecases

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// FlexCloser keeps open flex offers honest against the coverage and the calendar (ADR 0019): the unit of work that moves the
// coverage of a (scheduled shift, path), a roster that published or was amended or a labour plan that arrived, or that cancels
// the shift, calls it as its LAST step, and it closes the open offers of the keys that no longer stand, with a reason code and
// one FlexOfferClosed each, in the same unit of work. An offer is never closed by a read and never by a timer.
//
// It takes the rows of the offers, the last rank of the lock order of ADR 0018 and 0019, in one statement in the byte order of
// their keys, after the coverage rows the change itself holds.
type FlexCloser struct {
	Offers ports.FlexOfferRepo
	Events ports.EventSink
	// Observer, when set, is told of each transition raised.
	Observer ports.FlexObserver
}

// AfterCoverage evaluates the open offers of the keys against the coverage the unit of work just recomputed and closes the
// ones whose gap is closed (VET) or whose surplus is gone (VTO), or whose window is over. A key that holds no open offer costs
// nothing beyond the lock statement.
func (c *FlexCloser) AfterCoverage(ctx context.Context, now time.Time, keys []flex.Key) error {
	keys = normaliseKeys(keys)
	if len(keys) == 0 {
		return nil
	}
	offers, err := c.Offers.LockOpen(ctx, keys)
	if err != nil || len(offers) == 0 {
		return err
	}
	return c.evaluate(ctx, now, offers, false)
}

// ShiftCancelled closes every open offer of the shift, whatever its path, with the reason SHIFT_CANCELLED, in the unit of work
// of the cancellation.
func (c *FlexCloser) ShiftCancelled(ctx context.Context, now time.Time, shift shared.ScheduledShiftId) error {
	offers, err := c.Offers.LockOpenOfShift(ctx, shift)
	if err != nil || len(offers) == 0 {
		return err
	}
	return c.evaluate(ctx, now, offers, true)
}

// ShiftRescheduled closes the open offers of the shift whose window ends after the bound of the shift as it is now (a VET must
// close by the start and a VTO by the end), with the reason SHIFT_RESCHEDULED, in the unit of work of the reschedule. An offer
// whose window still ends by the bound stands.
func (c *FlexCloser) ShiftRescheduled(ctx context.Context, now time.Time, shift shared.ScheduledShiftId, start, end time.Time) error {
	sh := flex.Shift{Start: start, End: end}
	offers, err := c.Offers.LockOpenOfShift(ctx, shift)
	if err != nil || len(offers) == 0 {
		return err
	}
	var closed []*flex.Offer
	for _, o := range offers {
		loaded := int64(o.Version())
		did, err := o.CloseIfOutsideShift(sh, now)
		if err != nil {
			return err
		}
		if !did {
			continue
		}
		if err := c.Offers.Save(ctx, o, loaded); err != nil {
			return err
		}
		closed = append(closed, o)
	}
	return c.emit(ctx, closed...)
}

// evaluate closes the offers that no longer stand and saves and announces them, in the order of their keys. The offers are
// locked by the caller. The coverage is read once for all of them, as the unit of work that recomputed it left it.
func (c *FlexCloser) evaluate(ctx context.Context, now time.Time, offers []*flex.Offer, cancelled bool) error {
	var cov map[flex.Key]flex.Coverage
	if !cancelled {
		keys := make([]flex.Key, 0, len(offers))
		for _, o := range offers {
			keys = append(keys, o.Key())
		}
		var err error
		if cov, err = c.Offers.Coverage(ctx, normaliseKeys(keys)); err != nil {
			return err
		}
	}
	var closed []*flex.Offer
	for _, o := range offers {
		loaded := int64(o.Version())
		did, err := o.CloseIfStale(cov[o.Key()], cancelled, now)
		if err != nil {
			return err
		}
		if !did {
			continue
		}
		if err := c.Offers.Save(ctx, o, loaded); err != nil {
			return err
		}
		closed = append(closed, o)
	}
	return c.emit(ctx, closed...)
}

// emit puts the events the offers raised on the outbox, in the order of the offers, and tells the observer.
func (c *FlexCloser) emit(ctx context.Context, offers ...*flex.Offer) error {
	var evs []calendar.Event
	for _, o := range offers {
		for _, ev := range o.PullEvents() {
			evs = append(evs, ev)
			if c.Observer != nil {
				c.Observer.OfferTransitioned(ctx, ev.EventName(), string(o.Kind()), closeReasonOf(ev))
			}
		}
	}
	if len(evs) == 0 {
		return nil
	}
	return c.Events.Append(ctx, evs...)
}

// closeReasonOf is the close reason code of a FlexOfferClosed and "none" for any other event: a bounded label.
func closeReasonOf(ev flex.Event) string {
	if v, ok := ev.(flex.FlexOfferClosed); ok {
		return v.Reason.String()
	}
	return "none"
}

// normaliseKeys returns the keys without repeats. A publication hands it one key for each assignment, up to 5000, so the repeats
// are found with a set and not by comparing each key with the ones kept. The order of the locks is the repository's, not the
// caller's: LockOpen takes the rows of the keys in one statement in the byte order of the keys.
func normaliseKeys(keys []flex.Key) []flex.Key {
	seen := make(map[flex.Key]struct{}, len(keys))
	out := make([]flex.Key, 0, len(keys))
	for _, k := range keys {
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	return out
}
