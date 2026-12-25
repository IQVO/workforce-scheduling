package repocontract

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// mkRow is a stored row of the site for the shift n and the associate, the shift starting on the day (2027-01-DD).
func mkRow(n int, who string, site shared.SiteCode, day int, status adherence.Status) adherence.Row {
	start := time.Date(2027, 1, day, 8, 0, 0, 0, time.UTC)
	d, _ := shared.ParseLocalDate(fmt.Sprintf("2027-01-%02d", day))
	from, _ := shared.ParseLocalDate(covFrom)
	to, _ := shared.ParseLocalDate(covTo)
	r := adherence.Row{
		Key: adherence.Key{Shift: id(n), Associate: shared.AssociateId(who)}, Site: site, From: from, To: to, Day: d, Start: start, End: start.Add(8 * time.Hour),
		Status: status, EvaluatedAt: adhNow, Version: 1,
	}
	// The row says what its status rests on, as the domain writes it: a verdict that needs a start has one, and a miss was announced.
	switch status {
	case adherence.OnTime, adherence.Late, adherence.EarlyLeave:
		at := start.Add(time.Minute)
		r.StartedAt = &at
		if status == adherence.Late {
			r.MinutesLate = 1
		}
	}
	if status.Missed() {
		r.LastMissed = status
	}
	return r
}

func listAll(t *testing.T, e Env, f repository.AdherenceFilter) []adherence.Row {
	t.Helper()
	f.Limit = 100
	entries, err := e.AdherenceRead.List(context.Background(), f)
	must(t, err)
	out := make([]adherence.Row, 0, len(entries))
	for _, en := range entries {
		out = append(out, en.Row)
	}
	return out
}

func adherenceReaderGet(t *testing.T, e Env) {
	saveRows(t, e, mkRow(1, "A1", "WH1", 12, adherence.Late))
	got, err := e.AdherenceRead.Get(context.Background(), adherence.Key{Shift: id(1), Associate: "A1"})
	must(t, err)
	if got.Status != adherence.Late || got.Site != "WH1" || got.Day.String() != "2027-01-12" || got.ShiftCancelled || got.Version != 1 {
		t.Fatalf("%+v", got)
	}
	for _, k := range []adherence.Key{{Shift: id(2), Associate: "A1"}, {Shift: id(1), Associate: "a1"}} {
		if _, err := e.AdherenceRead.Get(context.Background(), k); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%+v: %v", k, err)
		}
	}
}

// The listing follows the byte order of (site, shift id, associate) whatever the collation of the database, and the
// keyset after any row continues exactly after it.
func adherenceReaderList(t *testing.T, e Env) {
	want := []adherence.Row{
		mkRow(1, "B", "WH1", 12, adherence.Pending), mkRow(1, "a", "WH1", 12, adherence.Pending), mkRow(1, "z", "WH1", 12, adherence.Pending),
		mkRow(1, "é", "WH1", 12, adherence.Pending), mkRow(2, "A", "WH1", 13, adherence.Pending), mkRow(1, "A", "WH2", 12, adherence.Pending),
	}
	saveRows(t, e, want[5], want[3], want[0], want[4], want[2], want[1])
	got := listAll(t, e, repository.AdherenceFilter{})
	if len(got) != len(want) {
		t.Fatalf("%d rows", len(got))
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Site != want[i].Site {
			t.Fatalf("row %d is %s/%s/%s, want %s/%s/%s (byte order)", i, got[i].Site, got[i].Shift, got[i].Associate, want[i].Site, want[i].Shift, want[i].Associate)
		}
	}
	for i := range want[:len(want)-1] {
		after := &repository.AdherencePosition{Site: want[i].Site, Key: want[i].Key}
		next := listAll(t, e, repository.AdherenceFilter{After: after})
		if len(next) != len(want)-i-1 || next[0].Key != want[i+1].Key {
			t.Fatalf("after row %d: %d rows, first %+v", i, len(next), next)
		}
	}
	if page, err := e.AdherenceRead.List(context.Background(), repository.AdherenceFilter{Limit: 2}); err != nil || len(page) != 2 {
		t.Fatalf("limit: %d %v", len(page), err)
	}
}

func adherenceReaderFilters(t *testing.T, e Env) {
	saveRows(t, e, mkRow(1, "A1", "WH1", 11, adherence.Late), mkRow(2, "A1", "WH1", 12, adherence.OnTime), mkRow(3, "A2", "WH1", 13, adherence.Late), mkRow(4, "A2", "WH2", 14, adherence.NoShow))
	day := func(s string) shared.LocalDate { return localDate(t, s) }
	for name, c := range map[string]struct {
		f    repository.AdherenceFilter
		want int
	}{
		"site": {repository.AdherenceFilter{Site: "WH1"}, 3}, "associate": {repository.AdherenceFilter{Associate: "A2"}, 2}, "shift": {repository.AdherenceFilter{Shift: id(3)}, 1},
		"status": {repository.AdherenceFilter{Status: adherence.Late}, 2}, "from": {repository.AdherenceFilter{From: day("2027-01-12")}, 3},
		"to": {repository.AdherenceFilter{To: day("2027-01-12")}, 2}, "from and to, both ends in": {repository.AdherenceFilter{From: day("2027-01-12"), To: day("2027-01-13")}, 2},
		"all of them": {repository.AdherenceFilter{Site: "WH1", Associate: "A2", Status: adherence.Late, From: day("2027-01-13"), To: day("2027-01-13")}, 1},
		"none":        {repository.AdherenceFilter{Site: "wh1"}, 0},
	} {
		if got := listAll(t, e, c.f); len(got) != c.want {
			t.Errorf("%s: %d rows, want %d", name, len(got), c.want)
		}
	}
}

func adherenceReaderInvalid(t *testing.T, e Env) {
	ctx := context.Background()
	day := func(s string) shared.LocalDate { return localDate(t, s) }
	for name, f := range map[string]repository.AdherenceFilter{
		"no limit": {}, "a negative limit": {Limit: -1}, "a status that is none": {Limit: 1, Status: "gone"},
		"an inverted range": {Limit: 1, From: day("2027-01-13"), To: day("2027-01-12")},
	} {
		if _, err := e.AdherenceRead.List(ctx, f); !errors.Is(err, repository.ErrInvalidAdherenceFilter) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.AdherenceRead.Unmatched(ctx, repository.UnmatchedAttendanceFilter{}); !errors.Is(err, repository.ErrInvalidAdherenceFilter) {
		t.Errorf("unmatched without a limit: %v", err)
	}
}

func adherenceReaderCancelledShift(t *testing.T, e Env) {
	live := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	gone := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	saveRows(t, e, mkRow(1, "A1", "WH1", 12, adherence.Pending), mkRow(2, "A1", "WH1", 13, adherence.Pending), mkRow(9, "A1", "WH1", 14, adherence.Pending))
	cancelShift(t, e, gone.Id)
	entries, err := e.AdherenceRead.List(context.Background(), repository.AdherenceFilter{Limit: 10})
	must(t, err)
	flags := map[shared.ScheduledShiftId]bool{}
	for _, en := range entries {
		flags[en.Shift] = en.ShiftCancelled
	}
	if len(entries) != 3 || flags[live.Id] || !flags[gone.Id] || flags[id(9)] {
		t.Fatalf("flags %v: a cancelled shift is flagged, one the calendar does not hold is not", flags)
	}
	got, err := e.AdherenceRead.Get(context.Background(), adherence.Key{Shift: gone.Id, Associate: "A1"})
	if must(t, err); !got.ShiftCancelled {
		t.Fatal("Get flags it too")
	}
}

func adherenceAttendanceUnmatched(t *testing.T, e Env) {
	at := time.Date(2027, 1, 12, 8, 0, 0, 123456000, time.FixedZone("far", -3*3600))
	recordFact(t, e, fact("b", adherence.Ended, "A1", "", at))
	recordFact(t, e, fact("a", adherence.Started, "A1", "", at.Add(-time.Hour)))
	recordFact(t, e, fact("c", adherence.Started, "A2", "WH1", at))
	if err := e.UoW.Do(context.Background(), func(ctx context.Context) error {
		return e.Attendance.Record(ctx, fact("a", adherence.Started, "A1", "", at), adhNow)
	}); err == nil {
		t.Fatal("a stored id is stored again")
	}
	n, err := e.AdherenceRead.CountUnmatched(context.Background())
	must(t, err)
	got, err := e.AdherenceRead.Unmatched(context.Background(), repository.UnmatchedAttendanceFilter{Limit: 10})
	must(t, err)
	if n != 2 || len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" || got[0].Site != "" || got[1].Kind != adherence.Ended || got[0].Associate != "A1" {
		t.Fatalf("count %d, facts %+v: the fact with a site is not here", n, got)
	}
	if !got[1].At.Equal(at) || got[1].At.Location() != time.UTC || !got[1].ReceivedAt.Equal(adhNow) {
		t.Fatalf("the instants are kept in UTC to the microsecond: %+v", got[1])
	}
	after, err := e.AdherenceRead.Unmatched(context.Background(), repository.UnmatchedAttendanceFilter{After: "a", Limit: 10})
	if must(t, err); len(after) != 1 || after[0].ID != "b" {
		t.Fatalf("%+v", after)
	}
}

func adherenceAttendanceBytes(t *testing.T, e Env) {
	for _, id := range []string{"é", "a", "Z", "b"} {
		recordFact(t, e, fact(id, adherence.Started, "A1", "", adhStart))
	}
	got, err := e.AdherenceRead.Unmatched(context.Background(), repository.UnmatchedAttendanceFilter{Limit: 10})
	must(t, err)
	order := ""
	for _, g := range got {
		order += g.ID
	}
	if order != "Zabé" {
		t.Fatalf("byte order of the ids: %q", order)
	}
}
