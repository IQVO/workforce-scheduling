package repocontract

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// The windows of approved time off are only those of APPROVED requests (a requested, declined or cancelled one blocks
// nobody), of the associates asked about and whatever the site, and only those that share a moment with the span: one that
// ends when the span starts, or starts when it ends, does not.
func timeOffApprovedWindows(t *testing.T, e Env) {
	ctx := context.Background()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	saveTimeOff(t, e, toRequest(t, 1, "WH1", "A-1", 7, 9))   // approved
	saveTimeOff(t, e, toRequest(t, 2, "WH2", "A-1", 14, 15)) // approved at another site
	saveTimeOff(t, e, toRequest(t, 3, "WH1", "A-1", 10, 10)) // only requested
	saveTimeOff(t, e, toRequest(t, 4, "WH1", "A-1", 11, 11)) // declined
	saveTimeOff(t, e, toRequest(t, 5, "WH1", "A-1", 12, 12)) // cancelled after an approval
	saveTimeOff(t, e, toRequest(t, 6, "WH1", "A-2", 7, 9))   // another associate, approved
	at := created.Add(time.Hour)
	for _, n := range []int{1, 2, 5, 6} {
		decide(t, e, toID(n), approveAt(at))
	}
	decide(t, e, toID(4), func(r *timeoff.Request) error { return r.Decline(at) })
	decide(t, e, toID(5), func(r *timeoff.Request) error { return r.Cancel(at.Add(time.Minute)) })
	both := []shared.AssociateId{"A-1", "A-2"}
	got, err := e.Roster.ApprovedTimeOff(ctx, both, day(1), day(31))
	must(t, err)
	want := map[shared.AssociateId][]schedule.Window{
		"A-1": {{Start: day(7), End: day(10)}, {Start: day(14), End: day(16)}}, "A-2": {{Start: day(7), End: day(10)}},
	}
	if len(got) != 2 {
		t.Fatalf("ApprovedTimeOff = %v", got)
	}
	for who, ws := range want {
		if len(got[who]) != len(ws) {
			t.Fatalf("%s: %v, want %v", who, got[who], ws)
		}
		for i, w := range ws {
			if !got[who][i].Start.Equal(w.Start) || !got[who][i].End.Equal(w.End) || got[who][i].Start.Location() != time.UTC {
				t.Fatalf("%s window %d = %v, want %v in UTC", who, i, got[who][i], w)
			}
		}
	}
	for name, tc := range map[string]struct {
		from, to time.Time
		who      []shared.AssociateId
		want     int
	}{
		"a span inside":             {day(8), day(9), []shared.AssociateId{"A-1"}, 1},
		"a span ending at a start":  {day(1), day(7), []shared.AssociateId{"A-1"}, 0},
		"a span starting at an end": {day(10), day(14), []shared.AssociateId{"A-1"}, 0},
		"a minute inside the end":   {day(10).Add(-time.Minute), day(14), []shared.AssociateId{"A-1"}, 1},
		"a minute inside the start": {day(13), day(14).Add(time.Minute), []shared.AssociateId{"A-1"}, 1},
		"nobody":                    {day(1), day(31), nil, 0},
		"an associate with none":    {day(1), day(31), []shared.AssociateId{"A-3"}, 0},
		"an empty span":             {day(8), day(8), []shared.AssociateId{"A-1"}, 0},
		"a backwards span":          {day(9), day(8), []shared.AssociateId{"A-1"}, 0},
		"an id no row can hold":     {day(1), day(31), []shared.AssociateId{"a\x00b"}, 0},
		"the same associate twice":  {day(8), day(9), []shared.AssociateId{"A-1", "A-1"}, 1},
	} {
		got, err := e.Roster.ApprovedTimeOff(ctx, tc.who, tc.from, tc.to)
		must(t, err)
		n := 0
		for _, ws := range got {
			n += len(ws)
		}
		if n != tc.want {
			t.Errorf("%s: %d windows in %v, want %d", name, n, got, tc.want)
		}
	}
}

// The published assignments of an associate are those of schedules whose status is PUBLISHED, in any site, whose shift window
// shares a moment with the window: a draft holds none, a window that only touches does not count, another associate's do not
// count; they come in the order of the schedule and the shift, cut at the limit with the total counted.
func timeOffPublishedAssignments(t *testing.T, e Env) {
	ctx := context.Background()
	mon := seedShift(t, e, 1, "WH1", "MON", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	tue := seedShift(t, e, 2, "WH1", "TUE", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	wed := seedShift(t, e, 3, "WH1", "WED", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	other := seedShift(t, e, 4, "WH2", "MON", "2026-12-21T09:00:00Z", "2026-12-21T17:00:00Z")
	published := openSched(t, "WH1", "2026-12-21", "2026-12-27")
	for _, f := range []schedule.ShiftFact{mon, tue, wed} {
		assignTo(t, published, "A-1", f, "")
	}
	assignTo(t, published, "A-2", mon, "")
	publishedAt(t, published, factsOf(published, mon, tue, wed), "2026-12-21T07:00:00Z")
	saveSched(t, e, published)
	draft := openSched(t, "WH2", "2026-12-21", "2026-12-27")
	assignTo(t, draft, "A-3", other, "")
	saveSched(t, e, draft)
	asks := func(who string, from, to string, limit int) ([]timeoff.AssignmentRef, int) {
		t.Helper()
		w, err := timeoff.InstantWindow(instant(t, from), instant(t, to))
		must(t, err)
		refs, total, err := e.Roster.PublishedAssignments(ctx, shared.AssociateId(who), w, limit)
		must(t, err)
		return refs, total
	}
	refs, total := asks("A-1", "2026-12-20T00:00:00Z", "2026-12-30T00:00:00Z", 100)
	if total != 3 || len(refs) != 3 || refs[0].ScheduledShiftId != mon.Id || refs[1].ScheduledShiftId != tue.Id || refs[2].ScheduledShiftId != wed.Id {
		t.Fatalf("A-1 = %+v, %d", refs, total)
	}
	if r := refs[0]; r.Site != "WH1" || r.From != localDate(t, "2026-12-21") || r.To != localDate(t, "2026-12-27") {
		t.Fatalf("the schedule of the assignment = %+v", r)
	}
	if refs, total = asks("A-1", "2026-12-20T00:00:00Z", "2026-12-30T00:00:00Z", 2); total != 3 || len(refs) != 2 {
		t.Fatalf("limit 2 = %d of %d", len(refs), total)
	}
	for name, tc := range map[string]struct {
		who, from, to string
		want          int
	}{
		"a window that ends when the shift starts":  {"A-1", "2026-12-20T08:00:00Z", "2026-12-21T08:00:00Z", 0},
		"a window that starts when the shift ends":  {"A-1", "2026-12-23T16:00:00Z", "2026-12-24T16:00:00Z", 0},
		"a minute inside the end of the last shift": {"A-1", "2026-12-23T15:59:00Z", "2026-12-24T16:00:00Z", 1},
		"a minute inside the start of the first":    {"A-1", "2026-12-20T08:00:00Z", "2026-12-21T08:01:00Z", 1},
		"another associate":                         {"A-2", "2026-12-20T00:00:00Z", "2026-12-30T00:00:00Z", 1},
		"an associate of a draft":                   {"A-3", "2026-12-20T00:00:00Z", "2026-12-30T00:00:00Z", 0},
		"an associate with none":                    {"A-9", "2026-12-20T00:00:00Z", "2026-12-30T00:00:00Z", 0},
	} {
		if _, got := asks(tc.who, tc.from, tc.to, 100); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// LockAssociates is accepted for no associate, for one that no row can hold and for the same one twice, and takes the lock
// without error inside a unit of work; so do the lock of the publications (shared) and the lock of the approvals (exclusive),
// each alone and the associate lock then the exclusive one, the order an approval takes them in.
func timeOffLockAssociates(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Roster.LockAssociates(ctx, nil))
	must(t, e.Roster.LockAssociates(ctx, []shared.AssociateId{"a\x00b"}))
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		return e.Roster.LockAssociates(ctx, []shared.AssociateId{"B", "A", "B", "é", "a/b"})
	}))
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Roster.LockForPublication(ctx))
		return e.Roster.LockForPublication(ctx) // a transaction may take its own shared lock twice
	}))
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Roster.LockAssociates(ctx, []shared.AssociateId{"A"}))
		must(t, e.Roster.LockForApproval(ctx))
		return e.Roster.LockForApproval(ctx)
	}))
}
