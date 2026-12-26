package flex_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

func variants(t *testing.T) map[string]*flex.Offer {
	t.Helper()
	out := map[string]*flex.Offer{"open": openVET(t, 3), "open VTO": openVTO(t, 2)}
	part := openVET(t, 3)
	_, _ = part.Accept("A1", now.Add(time.Hour))
	out["partly accepted"] = part
	filled := openVET(t, 2)
	_, _ = filled.Accept("A1", now.Add(time.Hour))
	_, _ = filled.Accept("A2", now.Add(2*time.Hour))
	out["filled"] = filled
	for name, mk := range map[string]func() *flex.Offer{
		"withdrawn": func() *flex.Offer { o := openVET(t, 3); _ = o.Withdraw(now.Add(time.Hour)); return o },
		"window ended": func() *flex.Offer {
			o := openVET(t, 3)
			_ = o.Withdraw(now.Add(30 * time.Hour))
			return o
		},
		"gap closed": func() *flex.Offer {
			o := openVET(t, 3)
			_, _ = o.CloseIfStale(flex.Coverage{Known: true, Required: 1, Published: 1}, false, now.Add(time.Hour))
			return o
		},
		"surplus gone": func() *flex.Offer {
			o := openVTO(t, 2)
			_, _ = o.CloseIfStale(flex.Coverage{Known: true, Required: 1, Published: 1}, false, now.Add(time.Hour))
			return o
		},
		"shift cancelled": func() *flex.Offer {
			o := openVTO(t, 2)
			_, _ = o.Accept("A1", now.Add(time.Hour))
			_, _ = o.CloseIfStale(surplus2(), true, now.Add(2*time.Hour))
			return o
		},
	} {
		out[name] = mk()
	}
	return out
}

func TestEverySnapshotOfAnOfferRestoresToTheSameOffer(t *testing.T) {
	for name, o := range variants(t) {
		snap := o.Snapshot()
		back, err := flex.Restore(snap)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		again := back.Snapshot()
		if again.Id != snap.Id || again.State != snap.State || again.Version != snap.Version || again.CloseReason != snap.CloseReason || len(again.Acceptances) != len(snap.Acceptances) ||
			!again.Opens.Equal(snap.Opens) || !again.Closes.Equal(snap.Closes) || !again.UpdatedAt.Equal(snap.UpdatedAt) || !again.ClosedAt.Equal(snap.ClosedAt) || again.Path != snap.Path || again.Reason != snap.Reason {
			t.Errorf("%s: %+v -> %+v", name, snap, again)
		}
		if len(back.PullEvents()) != 0 {
			t.Errorf("%s: a restored offer has no pending events", name)
		}
	}
}

func TestRestoreRefusesEverySnapshotTheCodeNeverWrites(t *testing.T) {
	good := func() flex.Snapshot { return variants(t)["partly accepted"].Snapshot() }
	filled := func() flex.Snapshot { return variants(t)["filled"].Snapshot() }
	closed := func() flex.Snapshot { return variants(t)["withdrawn"].Snapshot() }
	vtoClosed := func() flex.Snapshot { return variants(t)["surplus gone"].Snapshot() }
	for _, tc := range []struct {
		name string
		snap flex.Snapshot
		edit func(s *flex.Snapshot)
		want error
	}{
		{"id", good(), func(s *flex.Snapshot) { s.Id = "x" }, flex.ErrInvalidId},
		{"site", good(), func(s *flex.Snapshot) { s.Site = "" }, nil},
		{"shift", good(), func(s *flex.Snapshot) { s.ShiftId = "x" }, nil},
		{"path", good(), func(s *flex.Snapshot) { s.Path = "" }, nil},
		{"kind", good(), func(s *flex.Snapshot) { s.Kind = "vet" }, flex.ErrInvalidKind},
		{"reason of the other kind", good(), func(s *flex.Snapshot) { s.Reason = string(flex.ReasonLowVolume) }, flex.ErrInvalidReason},
		{"heads 0", good(), func(s *flex.Snapshot) { s.Heads = 0 }, flex.ErrInvalidHeads},
		{"heads 101", good(), func(s *flex.Snapshot) { s.Heads = 101 }, flex.ErrInvalidHeads},
		{"window seconds", good(), func(s *flex.Snapshot) { s.Closes = s.Closes.Add(time.Second) }, flex.ErrInvalidWindow},
		{"window empty", good(), func(s *flex.Snapshot) { s.Closes = s.Opens }, flex.ErrInvalidWindow},
		{"state", good(), func(s *flex.Snapshot) { s.State = "DONE" }, flex.ErrInvalidSnapshot},
		{"no opening stamp", good(), func(s *flex.Snapshot) { s.OpenedAt = time.Time{} }, flex.ErrInvalidSnapshot},
		{"more acceptances than heads", good(), func(s *flex.Snapshot) {
			s.Heads = 1
			s.Acceptances = append(s.Acceptances, flex.AcceptanceSnapshot{AssociateId: "A2", At: now.Add(2 * time.Hour)})
		}, flex.ErrInvalidSnapshot},
		{"version not one plus the transitions", good(), func(s *flex.Snapshot) { s.Version = 3 }, flex.ErrInvalidSnapshot},
		{"version of a closed offer without the closing", closed(), func(s *flex.Snapshot) { s.Version = 1 }, flex.ErrInvalidSnapshot},
		{"open with a close reason", good(), func(s *flex.Snapshot) { s.CloseReason = "WITHDRAWN" }, flex.ErrInvalidSnapshot},
		{"open with a close stamp", good(), func(s *flex.Snapshot) { s.ClosedAt = now.Add(time.Hour) }, flex.ErrInvalidSnapshot},
		{"open and full", filled(), func(s *flex.Snapshot) { s.State = "OPEN"; s.CloseReason = ""; s.ClosedAt = time.Time{}; s.Version = 3 }, flex.ErrInvalidSnapshot},
		{"filled but not full", filled(), func(s *flex.Snapshot) { s.Heads = 3 }, flex.ErrInvalidSnapshot},
		{"filled with another reason", filled(), func(s *flex.Snapshot) { s.CloseReason = "WITHDRAWN" }, flex.ErrInvalidSnapshot},
		{"filled without a close stamp", filled(), func(s *flex.Snapshot) { s.ClosedAt = time.Time{} }, flex.ErrInvalidSnapshot},
		{"closed and full", closed(), func(s *flex.Snapshot) {
			s.Heads = 1
			s.Acceptances = []flex.AcceptanceSnapshot{{AssociateId: "A1", At: now.Add(time.Hour)}}
			s.Version = 3
		}, flex.ErrInvalidSnapshot},
		{"closed with the reason FILLED", closed(), func(s *flex.Snapshot) { s.CloseReason = "FILLED" }, flex.ErrInvalidSnapshot},
		{"closed with a reason that is not one", closed(), func(s *flex.Snapshot) { s.CloseReason = "BORED" }, flex.ErrInvalidSnapshot},
		{"a VET closed by a surplus", closed(), func(s *flex.Snapshot) { s.CloseReason = "SURPLUS_GONE" }, flex.ErrInvalidSnapshot},
		{"a VTO closed by a gap", vtoClosed(), func(s *flex.Snapshot) { s.CloseReason = "GAP_CLOSED" }, flex.ErrInvalidSnapshot},
		{"closed without a close stamp", closed(), func(s *flex.Snapshot) { s.ClosedAt = time.Time{} }, flex.ErrInvalidSnapshot},
		{"the same associate twice", filled(), func(s *flex.Snapshot) { s.Acceptances[1].AssociateId = "A1" }, flex.ErrInvalidSnapshot},
		{"an acceptance with no associate", good(), func(s *flex.Snapshot) { s.Acceptances[0].AssociateId = "" }, flex.ErrInvalidSnapshot},
		{"an acceptance before the opening", good(), func(s *flex.Snapshot) { s.Acceptances[0].At = now.Add(-time.Hour); s.UpdatedAt = now.Add(-time.Hour) }, flex.ErrInvalidSnapshot},
		{"acceptances out of order", filled(), func(s *flex.Snapshot) { s.Acceptances[0].At = now.Add(3 * time.Hour) }, flex.ErrInvalidSnapshot},
		{"closed before the last acceptance", filled(), func(s *flex.Snapshot) { s.ClosedAt = now.Add(time.Hour); s.UpdatedAt = now.Add(time.Hour) }, flex.ErrInvalidSnapshot},
		{"withdrawn at the closing instant", closed(), func(s *flex.Snapshot) { s.ClosedAt, s.UpdatedAt = s.Closes, s.Closes }, flex.ErrInvalidSnapshot},
		{"window ended before the closing instant", closed(), func(s *flex.Snapshot) { s.CloseReason = "WINDOW_ENDED" }, flex.ErrInvalidSnapshot},
		{"filled at the closing instant", filled(), func(s *flex.Snapshot) { s.ClosedAt, s.UpdatedAt = s.Closes, s.Closes }, flex.ErrInvalidSnapshot},
		{"update time is not the last stamp", good(), func(s *flex.Snapshot) { s.UpdatedAt = s.UpdatedAt.Add(time.Minute) }, flex.ErrInvalidSnapshot},
	} {
		s := tc.snap
		s.Acceptances = append([]flex.AcceptanceSnapshot(nil), s.Acceptances...)
		tc.edit(&s)
		_, err := flex.Restore(s)
		if err == nil || !errors.Is(err, flex.ErrInvalidSnapshot) {
			t.Errorf("%s: err = %v, want ErrInvalidSnapshot", tc.name, err)
			continue
		}
		if tc.want != nil && tc.want != flex.ErrInvalidSnapshot && !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v inside", tc.name, err, tc.want)
		}
	}
}

// The heads of a stored offer are valid from the number it holds to the cap, both ends included.
func TestRestoreAcceptsTheHeadsAtBothEnds(t *testing.T) {
	for _, heads := range []int{2, flex.MaxHeads} {
		s := variants(t)["partly accepted"].Snapshot()
		s.Heads = heads
		if _, err := flex.Restore(s); err != nil {
			t.Errorf("heads %d: %v", heads, err)
		}
	}
}

// A close reason that depends on the window says so: a withdrawal and the fill come before the closing instant and the end of the
// window comes at or after it.
func TestRestoreAcceptsTheEndsTheWindowAllows(t *testing.T) {
	for name, edit := range map[string]func(s *flex.Snapshot){
		"window ended at the closing instant": func(s *flex.Snapshot) { s.CloseReason, s.ClosedAt, s.UpdatedAt = "WINDOW_ENDED", s.Closes, s.Closes },
		"window ended long after": func(s *flex.Snapshot) {
			s.CloseReason, s.ClosedAt, s.UpdatedAt = "WINDOW_ENDED", s.Closes.Add(48*time.Hour), s.Closes.Add(48*time.Hour)
		},
		"withdrawn a minute before the end": func(s *flex.Snapshot) {
			s.ClosedAt, s.UpdatedAt = s.Closes.Add(-time.Minute), s.Closes.Add(-time.Minute)
		},
		"gap closed after the window": func(s *flex.Snapshot) {
			s.CloseReason, s.ClosedAt, s.UpdatedAt = "GAP_CLOSED", s.Closes.Add(time.Hour), s.Closes.Add(time.Hour)
		},
	} {
		s := variants(t)["withdrawn"].Snapshot()
		edit(&s)
		if _, err := flex.Restore(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
