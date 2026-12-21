package http_test

import (
	"net/url"
	"strings"
	"testing"
)

func (f *fixture) listAll(target string) (ids []string, pages int) {
	f.t.Helper()
	cursor := ""
	for {
		u := target
		if cursor != "" {
			u += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(u)
		if a.status != 200 {
			f.t.Fatalf("list %s = %d %s", u, a.status, a.body)
		}
		m := a.json(f.t)
		for _, it := range m["items"].([]any) {
			ids = append(ids, it.(map[string]any)["date"].(string))
		}
		pages++
		next, _ := m["nextCursor"].(string)
		if next == "" {
			return ids, pages
		}
		cursor = next
	}
}

func TestCursorPagingWalksEveryShiftOnceInOrder(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	if a := f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2027-01-10"}`); a.status != 201 {
		t.Fatal(a.body)
	}
	ids, pages := f.listAll("/sites/WH1/scheduled-shifts?limit=4")
	if len(ids) != 15 || pages != 4 {
		t.Fatalf("walked %d shifts in %d pages, want 15 in 4: %v", len(ids), pages, ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i-1] >= ids[i] {
			t.Fatalf("order broken at %d: %v", i, ids)
		}
	}
	last := f.get("/sites/WH1/scheduled-shifts?limit=15")
	if _, has := last.json(t)["nextCursor"]; has {
		t.Fatalf("a page that ends the listing carries nextCursor: %s", last.body)
	}
	if def := f.get("/sites/WH1/scheduled-shifts").json(t)["items"].([]any); len(def) != 15 {
		t.Fatalf("default page = %d", len(def))
	}
}

func TestListFilters(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-25"}`)
	f.post("/sites/WH1/scheduled-shifts", `{"code":"EXTRA","date":"2026-12-22","start":"2026-12-22T18:00:00Z","end":"2026-12-22T22:00:00Z"}`)
	id := f.get("/sites/WH1/scheduled-shifts?code=DAY&from=2026-12-23&to=2026-12-23").json(t)["items"].([]any)[0].(map[string]any)["scheduled_shift_id"].(string)
	f.post("/scheduled-shifts/"+id+"/cancellations", `{"reason":"SITE_CLOSED"}`)
	count := func(q string) int { return len(f.get("/sites/WH1/scheduled-shifts?" + q).json(t)["items"].([]any)) }
	for q, want := range map[string]int{"": 6, "code=EXTRA": 1, "code=DAY": 5, "from=2026-12-23": 3, "to=2026-12-22": 3, "from=2026-12-22&to=2026-12-23": 3, "status=CANCELLED": 1, "status=SCHEDULED": 5} {
		if got := count(q); got != want {
			t.Errorf("filter %q = %d shifts, want %d", q, got, want)
		}
	}
}

func TestListRefusals(t *testing.T) {
	f := newFixture(t)
	for q, slug := range map[string]string{
		"limit=0": "invalid-list-query", "limit=501": "invalid-list-query", "limit=abc": "invalid-query-parameter", "limit=1&limit=2": "invalid-query-parameter",
		"status=DONE": "invalid-list-query", "cursor=%25%25": "invalid-list-query", "cursor=bm90IGEgY3Vyc29y": "invalid-list-query", "cursor=!!!": "invalid-list-query",
		"from=2026-02-30": "invalid-query-parameter", "from=x": "invalid-query-parameter", "to=2026-13-01": "invalid-query-parameter", "from=2026-12-02&to=2026-12-01": "invalid-range",
		"code=-x": "invalid-shift-code", "after=abc": "unknown-query-parameter", "offset=1": "unknown-query-parameter", "from=2026-12-01&from=2026-12-02": "invalid-query-parameter",
	} {
		a := f.get("/sites/WH1/scheduled-shifts?" + q)
		if a.status == 200 {
			t.Errorf("query %q was accepted: %s", q, a.body)
			continue
		}
		if a.slug(t) != slug {
			t.Errorf("query %q = %d %s, want %s", q, a.status, a.body, slug)
		}
		wantStatus := 400
		if strings.HasPrefix(slug, "invalid-range") || slug == "invalid-shift-code" {
			wantStatus = 422
		}
		if a.status != wantStatus {
			t.Errorf("query %q status = %d, want %d", q, a.status, wantStatus)
		}
	}
}

// The cursor is opaque to the adapter: a token the use case issued is accepted back unchanged, a
// forged one is a 400 and never reaches the store.
func TestForgedCursorsAreRefused(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-25"}`)
	next := f.get("/sites/WH1/scheduled-shifts?limit=2").json(t)["nextCursor"].(string)
	if a := f.get("/sites/WH1/scheduled-shifts?cursor=" + url.QueryEscape(next)); a.status != 200 {
		t.Fatalf("a real cursor = %d %s", a.status, a.body)
	}
	if a := f.get("/sites/WH1/scheduled-shifts?cursor=" + url.QueryEscape("e30")); a.status != 400 || a.slug(t) != "invalid-list-query" {
		t.Fatalf("a cursor holding {} = %d %s", a.status, a.body)
	}
}
