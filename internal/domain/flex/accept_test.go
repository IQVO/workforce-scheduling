package flex_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestAcceptTakesOneHeadAndRaisesOneEventWithTheCount(t *testing.T) {
	o := openVET(t, 3)
	at := now.Add(time.Hour)
	replayed, err := o.Accept("A1", at)
	if err != nil || replayed {
		t.Fatalf("accept = %v, %v", replayed, err)
	}
	same(t, "heads accepted", o.HeadsAccepted(), 1)
	same(t, "version", o.Version(), 2)
	same(t, "state", o.State(), flex.StateOpen)
	same(t, "A1 holds a head", o.Has("A1"), true)
	same(t, "A2 holds a head", o.Has("A2"), false)
	sameTime(t, "updated at", o.UpdatedAt(), at)
	acc := o.Acceptances()
	same(t, "acceptances", len(acc), 1)
	same(t, "associate", acc[0].Associate, "A1")
	sameTime(t, "accepted at", acc[0].At, at)
	evs := o.PullEvents()
	same(t, "events", len(evs), 1)
	ev, ok := evs[0].(flex.FlexOfferAccepted)
	same(t, "the event is FlexOfferAccepted", ok, true)
	same(t, "event name", ev.EventName(), "FlexOfferAccepted")
	same(t, "event heads accepted", ev.HeadsAccepted, 1)
	same(t, "event heads offered", ev.HeadsOffered, 3)
	same(t, "event version", ev.Version, 2)
	sameTime(t, "event occurred at", ev.OccurredAt, at)
	// The returned list is a copy.
	acc[0].Associate = "X"
	same(t, "the offer still holds A1", o.Has("A1"), true)
	same(t, "the offer holds X", o.Has("X"), false)
}

func TestTheLastHeadFillsTheOfferInASecondTransition(t *testing.T) {
	o := openVET(t, 2)
	if _, err := o.Accept("A1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.PullEvents()
	at := now.Add(2 * time.Hour)
	if _, err := o.Accept("A2", at); err != nil {
		t.Fatal(err)
	}
	same(t, "state", o.State(), flex.StateFilled)
	same(t, "close reason", o.CloseReason(), flex.CloseFilled)
	same(t, "heads accepted", o.HeadsAccepted(), 2)
	same(t, "version", o.Version(), 4)
	sameTime(t, "closed at", o.ClosedAt(), at)
	evs := o.PullEvents()
	same(t, "events", len(evs), 2)
	acc, ok1 := evs[0].(flex.FlexOfferAccepted)
	closed, ok2 := evs[1].(flex.FlexOfferClosed)
	same(t, "the first event is FlexOfferAccepted", ok1, true)
	same(t, "the second event is FlexOfferClosed", ok2, true)
	same(t, "accepted version", acc.Version, 3)
	same(t, "accepted heads", acc.HeadsAccepted, 2)
	same(t, "closed version", closed.Version, 4)
	same(t, "closed heads", closed.HeadsAccepted, 2)
	same(t, "closed reason", closed.Reason, flex.CloseFilled)
	same(t, "closed name", closed.EventName(), "FlexOfferClosed")
}

func TestADuplicateAcceptanceIsAReplayWhateverTheStateIs(t *testing.T) {
	o := openVET(t, 2)
	if _, err := o.Accept("A1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.PullEvents()
	before := o.Snapshot()
	// open, inside the window, at a time past the close and after the offer filled: always the same replay
	for _, at := range []time.Time{now.Add(2 * time.Hour), now.Add(48 * time.Hour)} {
		replayed, err := o.Accept("A1", at)
		if err != nil || !replayed {
			t.Fatalf("replay at %v = %v, %v", at, replayed, err)
		}
	}
	if _, err := o.Accept("A2", now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.PullEvents()
	before = o.Snapshot()
	replayed, err := o.Accept("A1", now.Add(4*time.Hour))
	if err != nil || !replayed {
		t.Fatalf("replay on a filled offer = %v, %v", replayed, err)
	}
	if len(o.PullEvents()) != 0 || len(o.Snapshot().Acceptances) != len(before.Acceptances) || o.Snapshot().Version != before.Version {
		t.Fatalf("a replay changed the offer: %+v -> %+v", before, o.Snapshot())
	}
}

func TestAcceptRefusesWhatTheStateAndTheWindowForbid(t *testing.T) {
	// the window is [now+1h, now+3h)
	mk := func() *flex.Offer {
		o, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 3, window(1, 3), flex.ReasonOther, theShift(), gap3(), now)
		if err != nil {
			t.Fatal(err)
		}
		o.PullEvents()
		return o
	}
	for _, tc := range []struct {
		name string
		at   time.Time
		want error
	}{
		{"a minute before the window opens", now.Add(time.Hour - time.Minute), flex.ErrOutsideWindow},
		{"at the opening", now.Add(time.Hour), nil},
		{"a minute before the closing", now.Add(3*time.Hour - time.Minute), nil},
		{"at the closing", now.Add(3 * time.Hour), flex.ErrOutsideWindow},
		{"after the closing", now.Add(4 * time.Hour), flex.ErrOutsideWindow},
		{"the zero time", time.Time{}, flex.ErrInvalidInstant},
	} {
		o := mk()
		before := o.Snapshot()
		_, err := o.Accept("A1", tc.at)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
		if tc.want != nil && (len(o.PullEvents()) != 0 || o.Snapshot().Version != before.Version || o.HeadsAccepted() != 0) {
			t.Errorf("%s: a refused acceptance changed the offer", tc.name)
		}
	}
	o := mk()
	if _, err := o.Accept("", now.Add(time.Hour)); !errors.Is(err, shared.ErrInvalidAssociateId) {
		t.Errorf("an empty associate: %v", err)
	}
}

func TestAcceptOnAnOfferThatEndedIsRefusedWithTheState(t *testing.T) {
	filled := openVET(t, 1)
	if _, err := filled.Accept("A1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	closed := openVET(t, 2)
	if err := closed.Withdraw(now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		o     *flex.Offer
		state flex.State
	}{{"filled", filled, flex.StateFilled}, {"closed", closed, flex.StateClosed}} {
		before := tc.o.Snapshot()
		_, err := tc.o.Accept("A9", now.Add(2*time.Hour))
		var te *flex.TransitionError
		if !errors.Is(err, flex.ErrIllegalTransition) || !errors.As(err, &te) || te.State != tc.state || err.Error() == "" {
			t.Errorf("%s: err = %#v", tc.name, err)
		}
		if tc.o.Snapshot().Version != before.Version {
			t.Errorf("%s: a refused acceptance moved the version", tc.name)
		}
	}
}

func TestAClockBehindTheLastChangeIsTakenAsThatChange(t *testing.T) {
	o := openVET(t, 3)
	if _, err := o.Accept("A1", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.PullEvents()
	// another instance whose clock is an hour behind
	if _, err := o.Accept("A2", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	acc := o.Acceptances()
	if !acc[1].At.Equal(now.Add(2*time.Hour)) || !o.UpdatedAt().Equal(now.Add(2*time.Hour)) {
		t.Fatalf("acceptances = %+v updated %v", acc, o.UpdatedAt())
	}
	if ev := o.PullEvents()[0].(flex.FlexOfferAccepted); !ev.OccurredAt.Equal(now.Add(2 * time.Hour)) {
		t.Fatalf("event at %v", ev.OccurredAt)
	}
}

func TestWithdrawClosesWithTheReasonTheWindowSays(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Time
		want flex.CloseReason
	}{
		{"inside the window", now.Add(time.Hour), flex.CloseWithdrawn},
		{"a minute before the closing", now.Add(24*time.Hour - time.Minute), flex.CloseWithdrawn},
		{"at the closing", now.Add(24 * time.Hour), flex.CloseWindowEnded},
		{"after the closing", now.Add(30 * time.Hour), flex.CloseWindowEnded},
	} {
		o := openVET(t, 2)
		if err := o.Withdraw(tc.at); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if o.State() != flex.StateClosed || o.CloseReason() != tc.want || o.Version() != 2 || !o.ClosedAt().Equal(tc.at) {
			t.Errorf("%s: offer = %+v", tc.name, o.Snapshot())
		}
		evs := o.PullEvents()
		ev, ok := evs[0].(flex.FlexOfferClosed)
		if len(evs) != 1 || !ok || ev.Reason != tc.want || ev.Version != 2 || ev.HeadsAccepted != 0 {
			t.Errorf("%s: events = %+v", tc.name, evs)
		}
	}
	if err := openVET(t, 1).Withdraw(time.Time{}); !errors.Is(err, flex.ErrInvalidInstant) {
		t.Errorf("zero now: %v", err)
	}
}

// The transitions table: every command in every state. Only OPEN moves; a command that is refused changes nothing.
func TestTransitionsTable(t *testing.T) {
	states := map[flex.State]func() *flex.Offer{
		flex.StateOpen: func() *flex.Offer { return openVET(t, 3) },
		flex.StateFilled: func() *flex.Offer {
			o := openVET(t, 1)
			_, _ = o.Accept("A1", now.Add(time.Hour))
			o.PullEvents()
			return o
		},
		flex.StateClosed: func() *flex.Offer { o := openVET(t, 3); _ = o.Withdraw(now.Add(time.Hour)); o.PullEvents(); return o },
	}
	commands := map[string]func(o *flex.Offer) error{
		"accept":   func(o *flex.Offer) error { _, err := o.Accept("A7", now.Add(2*time.Hour)); return err },
		"withdraw": func(o *flex.Offer) error { return o.Withdraw(now.Add(2 * time.Hour)) },
		"stale": func(o *flex.Offer) error {
			_, err := o.CloseIfStale(flex.Coverage{Known: true, Required: 1, Published: 1}, false, now.Add(2*time.Hour)) // the gap is closed
			return err
		},
	}
	for state, mk := range states {
		for name, run := range commands {
			o := mk()
			before := o.Snapshot()
			err := run(o)
			assertTransition(t, name, state, before, o, err)
		}
	}
}

// assertTransition holds one command on one state to the table: only OPEN moves, a command that is refused changes nothing, and an
// offer that is not open is never stale, so nothing happens and nothing is refused.
func assertTransition(t *testing.T, name string, state flex.State, before flex.Snapshot, o *flex.Offer, err error) {
	t.Helper()
	evs := o.PullEvents()
	moved := o.Snapshot().Version != before.Version
	switch {
	case state == flex.StateOpen:
		if err != nil || len(evs) != 1 || int64(o.Version()) != before.Version+1 {
			t.Errorf("%s from OPEN: err = %v events %d version %d", name, err, len(evs), o.Version())
		}
	case name == "stale":
		if err != nil || len(evs) != 0 || moved {
			t.Errorf("%s from %s: err = %v events %d", name, state, err, len(evs))
		}
	default:
		if !errors.Is(err, flex.ErrIllegalTransition) || len(evs) != 0 || moved || o.State() != state {
			t.Errorf("%s from %s: err = %v events %d", name, state, err, len(evs))
		}
	}
}

func TestClosureReasonByPrecedence(t *testing.T) {
	closedGap := flex.Coverage{Known: true, Required: 2, Published: 2}
	openGap := gap3()
	surplus := surplus2()
	past := now.Add(25 * time.Hour)
	for _, tc := range []struct {
		name      string
		o         *flex.Offer
		cov       flex.Coverage
		cancelled bool
		at        time.Time
		want      flex.CloseReason
		stale     bool
	}{
		{"VET standing", openVET(t, 2), openGap, false, now, "", false},
		{"VET gap closed", openVET(t, 2), closedGap, false, now, flex.CloseGapClosed, true},
		{"VET gap turned into a surplus", openVET(t, 2), surplus, false, now, flex.CloseGapClosed, true},
		{"VET plan unknown", openVET(t, 2), flex.Coverage{Required: 4}, false, now, flex.CloseGapClosed, true},
		{"VET plan of another site", openVET(t, 2), flex.Coverage{Known: true, SiteMismatch: true, Required: 5}, false, now, flex.CloseGapClosed, true},
		{"VET cancelled beats the gap", openVET(t, 2), closedGap, true, now, flex.CloseShiftCancelled, true},
		{"VET cancelled with a gap", openVET(t, 2), openGap, true, now, flex.CloseShiftCancelled, true},
		{"VET window over", openVET(t, 2), openGap, false, past, flex.CloseWindowEnded, true},
		{"VET at the closing instant", openVET(t, 2), openGap, false, now.Add(24 * time.Hour), flex.CloseWindowEnded, true},
		{"VET a minute before the closing", openVET(t, 2), openGap, false, now.Add(24*time.Hour - time.Minute), "", false},
		{"VET gap closed beats the window", openVET(t, 2), closedGap, false, past, flex.CloseGapClosed, true},
		{"VTO standing", openVTO(t, 2), surplus, false, now, "", false},
		{"VET with a gap of exactly one stands", openVET(t, 2), flex.Coverage{Known: true, Required: 3, Published: 2}, false, now, "", false},
		{"VTO with a surplus of exactly one stands", openVTO(t, 2), flex.Coverage{Known: true, Required: 2, Published: 3}, false, now, "", false},
		{"VTO surplus gone", openVTO(t, 2), flex.Coverage{Known: true, Required: 3, Published: 3}, false, now, flex.CloseSurplusGone, true},
		{"VTO turned into a gap", openVTO(t, 2), openGap, false, now, flex.CloseSurplusGone, true},
		{"VTO plan unknown", openVTO(t, 2), flex.Coverage{Published: 4}, false, now, flex.CloseSurplusGone, true},
		{"VTO cancelled", openVTO(t, 2), surplus, true, now, flex.CloseShiftCancelled, true},
		{"VTO window over", openVTO(t, 2), surplus, false, past, flex.CloseWindowEnded, true},
	} {
		got, stale := tc.o.ClosureReason(tc.cov, tc.cancelled, tc.at)
		if got != tc.want || stale != tc.stale {
			t.Errorf("%s: ClosureReason = %q, %v, want %q, %v", tc.name, got, stale, tc.want, tc.stale)
		}
		closed, err := tc.o.CloseIfStale(tc.cov, tc.cancelled, tc.at)
		if err != nil || closed != tc.stale {
			t.Errorf("%s: CloseIfStale = %v, %v", tc.name, closed, err)
			continue
		}
		if tc.stale && (tc.o.State() != flex.StateClosed || tc.o.CloseReason() != tc.want || tc.o.Version() != 2 || len(tc.o.PullEvents()) != 1) {
			t.Errorf("%s: closed offer = %+v", tc.name, tc.o.Snapshot())
		}
		if !tc.stale && (tc.o.State() != flex.StateOpen || tc.o.Version() != 1) {
			t.Errorf("%s: a standing offer changed: %+v", tc.name, tc.o.Snapshot())
		}
	}
	if _, err := openVET(t, 1).CloseIfStale(gap3(), false, time.Time{}); !errors.Is(err, flex.ErrInvalidInstant) {
		t.Errorf("zero now: %v", err)
	}
}

func TestAnAcceptedHeadKeepsTheOfferStandingWhileTheGapHolds(t *testing.T) {
	o := openVET(t, 3)
	if _, err := o.Accept("A1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.PullEvents()
	// one head taken: the gap fell from 3 to 2 and the offer still stands for the two it has left
	if closed, err := o.CloseIfStale(flex.Coverage{Known: true, Required: 5, Published: 3}, false, now.Add(time.Hour)); closed || err != nil {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	// the last head of the roster closes it, with one of the three heads still unaccepted
	if closed, err := o.CloseIfStale(flex.Coverage{Known: true, Required: 5, Published: 5}, false, now.Add(time.Hour)); !closed || err != nil {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	if o.State() != flex.StateClosed || o.CloseReason() != flex.CloseGapClosed || o.HeadsAccepted() != 1 {
		t.Fatalf("offer = %+v", o.Snapshot())
	}
}
