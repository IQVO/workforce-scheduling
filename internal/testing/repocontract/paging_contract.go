package repocontract

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// seedPaging stores seven shifts of WH1 and one of WH2 whose listing order is (date, start
// instant, id): ids 2, 1, 4, 5, 3 on the 21st (3 is a night shift in Sao Paulo, a later instant
// than the Lisbon-less UTC ones although it starts at 22:00 local), then 6 and 7. Shifts 1, 4
// and 5 start at the same instant, so only the id orders them. Shift 7 is cancelled.
func seedPaging(t *testing.T, e Env) {
	t.Helper()
	ctx := context.Background()
	for _, s := range []*calendar.ScheduledShift{
		declared(t, 1, "A", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
		declared(t, 2, "B", "2026-12-21T06:00:00Z", "2026-12-21T14:00:00Z"),
		declared(t, 3, "N", "2026-12-21T22:00:00-03:00", "2026-12-22T06:00:00-03:00"),
		declared(t, 5, "C", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
		declared(t, 4, "D", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
		declared(t, 6, "A", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z"),
		declaredAt(t, 10, "WH2", "A", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
	} {
		must(t, e.Shifts.Save(ctx, s, 0))
	}
	last := declared(t, 7, "A", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	must(t, e.Shifts.Save(ctx, last, 0))
	must(t, last.Cancel(created, "SITE_CLOSED"))
	must(t, e.Shifts.Save(ctx, last, 1))
}

func ids(list []*calendar.ScheduledShift) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.Id().String()[len(s.Id().String())-12:])
	}
	return out
}

func idsOf(ns ...int) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		s := id(n).String()
		out = append(out, s[len(s)-12:])
	}
	return out
}

func list(t *testing.T, e Env, f repository.ShiftFilter) []*calendar.ScheduledShift {
	t.Helper()
	got, err := e.Shifts.List(context.Background(), f)
	must(t, err)
	return got
}

func after(s *calendar.ScheduledShift) *repository.ShiftAfter {
	return &repository.ShiftAfter{Date: s.Date(), Start: s.Window().Start, Id: s.Id()}
}

// pageAll follows the keyset until a short page, returning every id in the order served. A keyset
// that repeats a row never reaches a short page, so the walk fails after as many pages as there
// are rows plus two instead of hanging the suite.
func pageAll(t *testing.T, e Env, f repository.ShiftFilter) []string {
	t.Helper()
	all := f
	all.Limit, all.After = 1<<20, nil
	maxPages := len(list(t, e, all)) + 2
	var out []string
	for range maxPages {
		page := list(t, e, f)
		out = append(out, ids(page)...)
		if len(page) < f.Limit {
			return out
		}
		f.After = after(page[len(page)-1])
	}
	t.Fatalf("paging did not terminate after %d pages: %v", maxPages, out)
	return nil
}

// Keyset paging serves (date, start instant, id) ascending, one row once.
func shiftPaging(t *testing.T, e Env) {
	seedPaging(t, e)
	want := idsOf(2, 1, 4, 5, 3, 6, 7)
	for _, limit := range []int{1, 2, 3, 7, 50} {
		if got := pageAll(t, e, repository.ShiftFilter{Site: site, Limit: limit}); !reflect.DeepEqual(got, want) {
			t.Fatalf("limit %d served %v, want %v", limit, got, want)
		}
	}
}

// Rows inserted between two pages never duplicate or skip a row that was not behind the cursor.
func shiftPagingWithInserts(t *testing.T, e Env) {
	seedPaging(t, e)
	ctx := context.Background()
	f := repository.ShiftFilter{Site: site, Limit: 3}
	first := list(t, e, f)
	if got := ids(first); !reflect.DeepEqual(got, idsOf(2, 1, 4)) {
		t.Fatalf("first page = %v", got)
	}
	must(t, e.Shifts.Save(ctx, declared(t, 8, "E", "2026-12-21T05:00:00Z", "2026-12-21T13:00:00Z"), 0))
	must(t, e.Shifts.Save(ctx, declared(t, 9, "F", "2026-12-21T09:00:00Z", "2026-12-21T17:00:00Z"), 0))
	f.After = after(first[len(first)-1])
	rest := pageAll(t, e, f)
	if want := idsOf(5, 9, 3, 6, 7); !reflect.DeepEqual(rest, want) {
		t.Fatalf("the pages after the inserts = %v, want %v", rest, want)
	}
}

type filterCase struct {
	name string
	f    repository.ShiftFilter
	want []int
}

// Every filter narrows, together they intersect, and the site comes first.
func shiftFilters(t *testing.T, e Env) {
	seedPaging(t, e)
	cases := []filterCase{
		{"site", repository.ShiftFilter{Site: site}, []int{2, 1, 4, 5, 3, 6, 7}},
		{"other site", repository.ShiftFilter{Site: "WH2"}, []int{10}},
		{"no site narrows nothing", repository.ShiftFilter{}, []int{2, 1, 4, 5, 10, 3, 6, 7}},
		{"from is inclusive", repository.ShiftFilter{Site: site, From: localDate(t, "2026-12-22")}, []int{6, 7}},
		{"to is inclusive", repository.ShiftFilter{Site: site, To: localDate(t, "2026-12-21")}, []int{2, 1, 4, 5, 3}},
		{"one day", repository.ShiftFilter{Site: site, From: localDate(t, "2026-12-22"), To: localDate(t, "2026-12-22")}, []int{6}},
		{"code", repository.ShiftFilter{Site: site, Code: "A"}, []int{1, 6, 7}},
		{"cancelled", repository.ShiftFilter{Site: site, Status: calendar.ShiftStatusCancelled}, []int{7}},
		{"scheduled", repository.ShiftFilter{Site: site, Status: calendar.ShiftStatusScheduled}, []int{2, 1, 4, 5, 3, 6}},
		{"all together", repository.ShiftFilter{Site: site, Code: "A", Status: calendar.ShiftStatusScheduled, From: localDate(t, "2026-12-21"), To: localDate(t, "2026-12-22")}, []int{1, 6}},
		{"nothing matches", repository.ShiftFilter{Site: site, Code: "ZZ"}, nil},
	}
	for _, c := range cases {
		c.f.Limit = 50
		if got := ids(list(t, e, c.f)); !reflect.DeepEqual(got, idsOf(c.want...)) {
			t.Fatalf("%s = %v, want %v", c.name, got, idsOf(c.want...))
		}
	}
	for _, limit := range []int{0, -1} {
		if _, err := e.Shifts.List(context.Background(), repository.ShiftFilter{Site: site, Limit: limit}); err == nil {
			t.Fatalf("a limit of %d must be refused", limit)
		}
	}
}
