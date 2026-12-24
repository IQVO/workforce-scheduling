package http_test

import (
	"net/url"
	"slices"
	"testing"
)

func TestListTheSchedulesInKeyOrderAcrossPagesAndFilters(t *testing.T) {
	f := rosterFixture(t)
	for _, tc := range []struct{ site, from, to string }{
		{"wh1", "2026-12-21", "2026-12-27"}, {"WH2", "2026-12-21", "2026-12-27"}, {"WH1", "2027-01-04", "2027-01-10"}, {"WH1", "2026-12-21", "2026-12-27"},
	} {
		if a := f.post("/sites/"+tc.site+"/work-schedules", `{"from":"`+tc.from+`","to":"`+tc.to+`"}`); a.status != 201 {
			t.Fatalf("open %v = %d %s", tc, a.status, a.body)
		}
	}
	var got []string
	cursor := ""
	for range 6 {
		target := "/work-schedules?limit=3"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		if a.status != 200 {
			t.Fatalf("page = %d %s", a.status, a.body)
		}
		m := a.json(t)
		for _, it := range m["items"].([]any) {
			row := it.(map[string]any)
			got = append(got, row["site"].(string)+"@"+row["from"].(string))
		}
		next, _ := m["nextCursor"].(string)
		if cursor = next; cursor == "" {
			break
		}
	}
	if want := []string{"WH1@2026-12-21", "WH1@2027-01-04", "WH2@2026-12-21", "wh1@2026-12-21"}; !slices.Equal(got, want) {
		t.Fatalf("listing = %v, want %v", got, want)
	}
	if a := f.get("/work-schedules?site=WH2&status=DRAFT"); a.status != 200 || len(a.json(t)["items"].([]any)) != 1 {
		t.Fatalf("filtered = %d %s", a.status, a.body)
	}
	if a := f.get("/work-schedules?status=PUBLISHED"); a.status != 200 || string(a.body) != "{\"items\":[]}\n" {
		t.Fatalf("no published schedule = %d %q", a.status, a.body)
	}
}

func TestListTheSchedulesRefusals(t *testing.T) {
	f := rosterFixture(t)
	for _, tc := range []struct {
		name, target, slug string
	}{
		{"an unknown parameter", "/work-schedules?color=red", "unknown-query-parameter"},
		{"a repeated site", "/work-schedules?site=WH1&site=WH2", "invalid-query-parameter"},
		{"a blank site", "/work-schedules?site=%20", "invalid-query-parameter"},
		{"a status that is not one", "/work-schedules?status=OPEN", "invalid-list-query"},
		{"a limit over the maximum", "/work-schedules?limit=501", "invalid-list-query"},
		{"a limit that is not a number", "/work-schedules?limit=ten", "invalid-query-parameter"},
		{"a cursor that is not one", "/work-schedules?cursor=nope", "invalid-list-query"},
	} {
		if a := f.get(tc.target); a.status != 400 || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want 400 %s", tc.name, a.status, a.body, tc.slug)
		}
	}
}
