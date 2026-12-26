package flex_test

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// TestPropAnOfferHoldsItsInvariantsWhateverTheCommands drives an offer with any sequence of acceptances, withdrawals and
// coverage closures, the clock going back now and then, and holds it to a model written here without the production code:
// the heads accepted never exceed the heads offered, an associate holds one head, an offer that ended takes none, the version
// is one plus the transitions and every transition raised exactly one event with a version one above the last.
func TestPropAnOfferHoldsItsInvariantsWhateverTheCommands(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom([]flex.Kind{flex.KindVET, flex.KindVTO}).Draw(t, "kind")
		heads := rapid.IntRange(1, 6).Draw(t, "heads")
		var o *flex.Offer
		if kind == flex.KindVET {
			o = openWith(t, kind, heads, flex.ReasonOther, flex.Coverage{Known: true, Required: 10, Published: 3})
		} else {
			o = openWith(t, kind, heads, flex.ReasonOther, flex.Coverage{Known: true, Required: 3, Published: 10})
		}
		o.PullEvents()
		m := struct {
			state    flex.State
			accepted map[shared.AssociateId]bool
			version  int64
			last     time.Time
		}{state: flex.StateOpen, accepted: map[shared.AssociateId]bool{}, version: 1}
		clock := now
		for range rapid.IntRange(1, 30).Draw(t, "steps") {
			clock = clock.Add(time.Duration(rapid.IntRange(-30, 90).Draw(t, "minutes")) * time.Minute)
			who := shared.AssociateId(rapid.SampledFrom([]string{"A1", "A2", "A3", "A4", "A5", "A6", "A7", "A8"}).Draw(t, "who"))
			before := o.Snapshot()
			var err error
			var wantEvents int
			switch rapid.IntRange(0, 2).Draw(t, "command") {
			case 0:
				var replayed bool
				replayed, err = o.Accept(who, clock)
				switch {
				case m.accepted[who]:
					if err != nil || !replayed {
						t.Fatalf("a replay: %v %v", replayed, err)
					}
				case m.state != flex.StateOpen:
					if !errors.Is(err, flex.ErrIllegalTransition) {
						t.Fatalf("accept on %s: %v", m.state, err)
					}
				case !o.Window().Contains(clock):
					if !errors.Is(err, flex.ErrOutsideWindow) {
						t.Fatalf("accept outside the window: %v", err)
					}
				default:
					if err != nil || replayed {
						t.Fatalf("accept refused: %v %v", replayed, err)
					}
					m.accepted[who] = true
					m.version++
					wantEvents = 1
					if len(m.accepted) == heads {
						m.state, m.version, wantEvents = flex.StateFilled, m.version+1, 2
					}
				}
			case 1:
				err = o.Withdraw(clock)
				if m.state != flex.StateOpen {
					if !errors.Is(err, flex.ErrIllegalTransition) {
						t.Fatalf("withdraw on %s: %v", m.state, err)
					}
				} else if err != nil {
					t.Fatalf("withdraw: %v", err)
				} else {
					m.state, m.version, wantEvents = flex.StateClosed, m.version+1, 1
				}
			default:
				cov := flex.Coverage{Known: rapid.Bool().Draw(t, "known"), Required: rapid.IntRange(0, 12).Draw(t, "required"), Published: rapid.IntRange(0, 12).Draw(t, "published")}
				var closed bool
				closed, err = o.CloseIfStale(cov, rapid.IntRange(0, 9).Draw(t, "cancelled") == 0, clock)
				if err != nil {
					t.Fatalf("close if stale: %v", err)
				}
				if closed {
					if m.state != flex.StateOpen {
						t.Fatalf("an offer that is %s was closed", m.state)
					}
					m.state, m.version, wantEvents = flex.StateClosed, m.version+1, 1
				}
			}
			evs := o.PullEvents()
			if len(evs) != wantEvents {
				t.Fatalf("%d events, want %d", len(evs), wantEvents)
			}
			assertEvents(t, evs, before.Version, &m.last)
			if o.State() != m.state || int64(o.Version()) != m.version || o.HeadsAccepted() != len(m.accepted) || o.HeadsAccepted() > o.HeadsOffered() {
				t.Fatalf("offer %+v, model %s v%d accepted %d", o.Snapshot(), m.state, m.version, len(m.accepted))
			}
			if wantEvents == 0 && o.Snapshot().Version != before.Version {
				t.Fatalf("a command that raised nothing moved the version")
			}
			back, rerr := flex.Restore(o.Snapshot())
			if rerr != nil || back.Version() != o.Version() {
				t.Fatalf("snapshot does not restore: %v", rerr)
			}
		}
	})
}

// assertEvents checks that the events of a command carry the versions after the version the offer had, one above the other.
func assertEvents(t *rapid.T, evs []flex.Event, from int64, last *time.Time) {
	v := from
	for _, ev := range evs {
		var h flex.Header
		switch e := ev.(type) {
		case flex.FlexOfferAccepted:
			h = e.Header
		case flex.FlexOfferClosed:
			h = e.Header
		default:
			t.Fatalf("unexpected event %T", ev)
		}
		v++
		if int64(h.Version) != v || h.OccurredAt.Before(*last) {
			t.Fatalf("event %T version %d at %v, want %d and not before %v", ev, h.Version, h.OccurredAt, v, *last)
		}
		*last = h.OccurredAt
	}
}

func openWith(t tb, kind flex.Kind, heads int, reason flex.Reason, cov flex.Coverage) *flex.Offer {
	t.Helper()
	o, err := flex.Open(id1, "WH1", shift, path, kind, heads, window(0, 24), reason, theShift(), cov, now)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return o
}
