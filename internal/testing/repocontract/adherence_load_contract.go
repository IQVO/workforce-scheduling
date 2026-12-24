package repocontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func adherenceAssociateScope(t *testing.T, e Env) {
	s1 := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	s2 := seedShift(t, e, 2, "WH1", "S2", "2027-01-14T08:00:00Z", "2027-01-14T16:00:00Z")
	s3 := seedShift(t, e, 3, "WH1", "S3", "2027-01-17T08:00:00Z", "2027-01-17T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", s1}, seat{"A1", "", s2}, seat{"A1", "", s3}, seat{"A2", "", s1})
	at := time.Date(2027, 1, 12, 12, 0, 0, 0, time.UTC)
	full := loadSchedule(t, e, key)
	saveRows(t, e, rowFor(t, full, adhKey(s1, "A1"), adhNow), rowFor(t, full, adhKey(s3, "A1"), adhNow), rowFor(t, full, adhKey(s1, "A2"), adhNow))
	for _, r := range []adherence.Record{
		fact("in1", adherence.Started, "A1", "WH1", at.Add(-3*time.Hour)), fact("in2", adherence.Ended, "A1", "WH1", at.Add(adherence.Horizon())),
		fact("in3", adherence.Started, "A1", "WH1", at.Add(-adherence.Horizon())),
		fact("out1", adherence.Started, "A1", "WH1", at.Add(adherence.Horizon()+time.Microsecond)), fact("out2", adherence.Started, "A1", "WH1", at.Add(-adherence.Horizon()-time.Microsecond)),
		fact("out3", adherence.Started, "A2", "WH1", at), fact("out4", adherence.Started, "A1", "WH2", at), fact("out5", adherence.Started, "A1", "", at),
	} {
		recordFact(t, e, r)
	}
	sc := loadAssociate(t, e, "WH1", "A1", at)
	got := map[shared.ScheduledShiftId]bool{}
	for _, a := range sc.Assignments {
		got[a.Shift] = a.Associate == "A1"
	}
	if len(sc.Assignments) != 2 || !got[s1.Id] || !got[s2.Id] {
		t.Fatalf("the windows within the horizon of the instant, of the associate only: %+v", sc.Assignments)
	}
	if len(sc.Stored) != 1 || sc.Stored[0].Shift != s1.Id || sc.Stored[0].Associate != "A1" {
		t.Fatalf("the rows of those windows: %+v", sc.Stored)
	}
	if len(sc.Events) != 3 {
		t.Fatalf("the facts of the associate at the site within the horizon, both ends inclusive: %+v", sc.Events)
	}
	if other := loadAssociate(t, e, "WH2", "A1", at); len(other.Assignments)+len(other.Stored) != 0 {
		t.Fatalf("another site: %+v", other)
	}
}

func claimDue(t *testing.T, e Env, now time.Time) (row adherence.Row, found bool) {
	t.Helper()
	entry, found := claimDueEntry(t, e, now)
	return entry.Row, found
}

func claimDueEntry(t *testing.T, e Env, now time.Time) (entry repository.AdherenceEntry, found bool) {
	t.Helper()
	inUnit(t, e, func(ctx context.Context) (err error) {
		entry, found, err = e.Adherence.ClaimDue(ctx, now, time.Hour)
		return err
	})
	return entry, found
}

// Three pending rows whose windows start at 08:00, 09:00 and 10:00: one is due exactly an hour after its start, not a
// microsecond before, and the earliest comes first.
func adherenceClaimDue(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	b := seedShift(t, e, 2, "WH1", "S2", "2027-01-12T09:00:00Z", "2027-01-12T17:00:00Z")
	c := seedShift(t, e, 3, "WH1", "S3", "2027-01-12T10:00:00Z", "2027-01-12T18:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", a}, seat{"A2", "", b}, seat{"A3", "", c})
	sc := loadSchedule(t, e, key)
	rows := map[string]adherence.Row{"a": rowFor(t, sc, adhKey(a, "A1"), adhNow), "b": rowFor(t, sc, adhKey(b, "A2"), adhNow), "c": rowFor(t, sc, adhKey(c, "A3"), adhNow)}
	saveRows(t, e, rows["a"], rows["b"], rows["c"])
	if _, found := claimDue(t, e, adhStart.Add(time.Hour-time.Microsecond)); found {
		t.Fatal("a microsecond before the limit")
	}
	row, found := claimDue(t, e, adhStart.Add(time.Hour))
	if !found || row.Shift != a.Id || row.Status != adherence.Pending || row.Version != 1 || !row.Start.Equal(adhStart) {
		t.Fatalf("exactly at the limit: %+v %v", row, found)
	}
	// every row is due: the earliest first, and once it is judged the next one
	for _, want := range []string{"a", "b", "c"} {
		row, found = claimDue(t, e, adhStart.Add(6*time.Hour))
		if !found || row.Key != rows[want].Key {
			t.Fatalf("want %s, got %+v %v", want, row.Key, found)
		}
		row.Status, row.LastMissed, row.Version = adherence.NoShow, adherence.NoShow, row.Version+1
		saveRows(t, e, row)
	}
	if _, found = claimDue(t, e, adhStart.Add(6*time.Hour)); found {
		t.Fatal("a judged row is not claimed again")
	}
}

// A due row of a cancelled shift is claimed all the same, flagged, so the judgement can cancel it: left pending it would
// be skipped on every pass for ever.
func adherenceClaimFlagsCancelled(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", a})
	saveRows(t, e, rowFor(t, loadSchedule(t, e, key), adhKey(a, "A1"), adhNow))
	cancelShift(t, e, a.Id)
	if entry, found := claimDueEntry(t, e, adhStart.Add(6*time.Hour)); !found || !entry.ShiftCancelled || entry.Status != adherence.Pending {
		t.Fatalf("the claim says the shift was cancelled: %+v %v", entry, found)
	}
	if sc := loadSchedule(t, e, key); len(sc.Assignments) != 1 || !sc.Assignments[0].ShiftCancel {
		t.Fatalf("the assignment says its shift was cancelled: %+v", sc.Assignments)
	}
}

func adherenceRolledBack(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", a})
	r := rowFor(t, loadSchedule(t, e, key), adhKey(a, "A1"), adhNow)
	boom := errors.New("boom")
	err := e.UoW.Do(context.Background(), func(ctx context.Context) error {
		if err := e.Adherence.Save(ctx, []adherence.Row{r}); err != nil {
			return err
		}
		if err := e.Attendance.Record(ctx, fact("legacy", adherence.Started, "A1", "", adhStart), adhNow); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if sc := loadSchedule(t, e, key); len(sc.Stored) != 0 {
		t.Fatalf("a rolled-back unit left a row: %+v", sc.Stored)
	}
	if n, err := e.AdherenceRead.CountUnmatched(context.Background()); err != nil || n != 0 {
		t.Fatalf("a rolled-back unit left a fact: %d %v", n, err)
	}
}

// The row of an assignment that is gone stays stored and is handed back, so the recompute can cancel it.
func adherenceVanishedStored(t *testing.T, e Env) {
	a := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A2", "", a})
	gone := rowFor(t, loadSchedule(t, e, key), adhKey(a, "A2"), adhNow)
	gone.Associate = "A1"
	saveRows(t, e, gone)
	sc := loadSchedule(t, e, key)
	if len(sc.Assignments) != 1 || len(sc.Stored) != 1 || sc.Stored[0].Associate != "A1" {
		t.Fatalf("%+v", sc)
	}
	outs := adherence.Recompute(sc, adhNow, adherence.DefaultConfig())
	if len(outs) != 2 || outs[0].Row.Associate != "A1" || outs[0].Row.Status != adherence.Cancelled || !outs[0].Changed {
		t.Fatalf("%+v", outs)
	}
}
