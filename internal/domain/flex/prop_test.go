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
		cov := flex.Coverage{Known: true, Required: 10, Published: 3}
		if kind == flex.KindVTO {
			cov = flex.Coverage{Known: true, Required: 3, Published: 10}
		}
		o := openWith(t, kind, heads, flex.ReasonOther, cov)
		o.PullEvents()
		m := &propModel{o: o, heads: heads, state: flex.StateOpen, accepted: map[shared.AssociateId]bool{}, version: 1, clock: now}
		for range rapid.IntRange(1, 30).Draw(t, "steps") {
			m.clock = m.clock.Add(time.Duration(rapid.IntRange(-30, 90).Draw(t, "minutes")) * time.Minute)
			before := o.Snapshot()
			wantEvents := m.step(t)
			m.check(t, before, wantEvents)
		}
	})
}

// propModel is the offer as the property sees it, written without the production code.
type propModel struct {
	o        *flex.Offer
	heads    int
	state    flex.State
	accepted map[shared.AssociateId]bool
	version  int64
	last     time.Time
	clock    time.Time
}

// step draws one command, runs it on the offer and the model and returns how many events it must have raised.
func (m *propModel) step(t *rapid.T) int {
	who := shared.AssociateId(rapid.SampledFrom([]string{"A1", "A2", "A3", "A4", "A5", "A6", "A7", "A8"}).Draw(t, "who"))
	switch rapid.IntRange(0, 2).Draw(t, "command") {
	case 0:
		return m.accept(t, who)
	case 1:
		return m.withdraw(t)
	}
	return m.stale(t)
}

func (m *propModel) ends(events int) int {
	m.state, m.version = flex.StateClosed, m.version+1
	return events
}

func (m *propModel) accept(t *rapid.T, who shared.AssociateId) int {
	replayed, err := m.o.Accept(who, m.clock)
	switch {
	case m.accepted[who]:
		if err != nil || !replayed {
			t.Fatalf("a replay: %v %v", replayed, err)
		}
		return 0
	case m.state != flex.StateOpen:
		wantErr(t, "accept on "+string(m.state), err, flex.ErrIllegalTransition)
		return 0
	case !m.o.Window().Contains(m.clock):
		wantErr(t, "accept outside the window", err, flex.ErrOutsideWindow)
		return 0
	}
	if err != nil || replayed {
		t.Fatalf("accept refused: %v %v", replayed, err)
	}
	m.accepted[who] = true
	m.version++
	if len(m.accepted) < m.heads {
		return 1
	}
	m.state, m.version = flex.StateFilled, m.version+1
	return 2
}

func (m *propModel) withdraw(t *rapid.T) int {
	err := m.o.Withdraw(m.clock)
	if m.state != flex.StateOpen {
		wantErr(t, "withdraw on "+string(m.state), err, flex.ErrIllegalTransition)
		return 0
	}
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	return m.ends(1)
}

func (m *propModel) stale(t *rapid.T) int {
	cov := flex.Coverage{Known: rapid.Bool().Draw(t, "known"), Required: rapid.IntRange(0, 12).Draw(t, "required"), Published: rapid.IntRange(0, 12).Draw(t, "published")}
	closed, err := m.o.CloseIfStale(cov, rapid.IntRange(0, 9).Draw(t, "cancelled") == 0, m.clock)
	if err != nil {
		t.Fatalf("close if stale: %v", err)
	}
	if !closed {
		return 0
	}
	if m.state != flex.StateOpen {
		t.Fatalf("an offer that is %s was closed", m.state)
	}
	return m.ends(1)
}

// check holds the offer to the model after a command: the events, the state, the version, the heads and the snapshot.
func (m *propModel) check(t *rapid.T, before flex.Snapshot, wantEvents int) {
	evs := m.o.PullEvents()
	if len(evs) != wantEvents {
		t.Fatalf("%d events, want %d", len(evs), wantEvents)
	}
	assertEvents(t, evs, before.Version, &m.last)
	same(t, "state", m.o.State(), m.state)
	same(t, "version", int64(m.o.Version()), m.version)
	same(t, "heads accepted", m.o.HeadsAccepted(), len(m.accepted))
	if m.o.HeadsAccepted() > m.o.HeadsOffered() {
		t.Fatalf("offer %+v holds more heads than offered", m.o.Snapshot())
	}
	if wantEvents == 0 {
		same(t, "version of a command that raised nothing", m.o.Snapshot().Version, before.Version)
	}
	back, err := flex.Restore(m.o.Snapshot())
	if err != nil {
		t.Fatalf("snapshot does not restore: %v", err)
	}
	same(t, "restored version", back.Version(), m.o.Version())
}

// wantErr fails the test unless err is want.
func wantErr(t tb, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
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
