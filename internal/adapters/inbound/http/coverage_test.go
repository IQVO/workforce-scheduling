package http_test

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var planSeq int

// plan applies a labour plan through the use case the consumer drives, onto the twin of the fixture. A shift of "" is a
// legacy plan that names none.
func (f *fixture) plan(site, shiftKey, scheduled, path string, heads int, version int64) {
	f.t.Helper()
	planSeq++
	rec := &usecases.RecordLabourRequirement{
		Requirements: f.store.Requirements(), Consumed: f.store.ConsumedEvents(), Coverage: f.store.Coverage(), UoW: f.store, Clock: f.clock, Events: f.store,
	}
	req := coverage.Requirement{
		Key:            coverage.PlanKey{Site: shared.SiteCode(site), ShiftId: shiftKey, Path: shared.QualificationName(path)},
		ScheduledShift: shared.ScheduledShiftId(scheduled), PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceForecast, Version: version,
	}
	if scheduled == "" {
		req.ShiftStart = time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	}
	if _, err := rec.Execute(context.Background(), "event-"+strconv.Itoa(planSeq), req); err != nil {
		f.t.Fatal(err)
	}
}

func rowsOf(t *testing.T, a answer) []map[string]any {
	t.Helper()
	if a.status != 200 {
		t.Fatalf("list = %d %s", a.status, a.body)
	}
	var out []map[string]any
	for _, it := range a.json(t)["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func keysOf(rows []map[string]any) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s/%s", r["scheduled_shift_id"], r["path_id"]))
	}
	return out
}

// The coverage follows the plan and the roster: a plan opens a full gap, a draft shows beside it without counting, the
// publication closes part of it, and the row, the listing and the filters say so.
func TestTheCoverageFollowsThePlanAndTheRoster(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	f.grant("EMP-1042", "PICK", "2026-01-01", "")
	mon := f.scheduleOne("2026-12-28")
	if a := f.get("/coverage"); a.status != 200 || string(a.body) != "{\"items\":[]}\n" {
		t.Fatalf("an empty listing = %d %q", a.status, a.body)
	}
	f.plan("WH1", "SHIFT-AM", mon, "PICK", 2, 3)
	f.wantRow(t, mon, map[string]any{"required_heads": 2.0, "required_version": 3.0, "published_heads": 0.0, "gap_heads": 2.0, "site": "WH1", "site_mismatch": false})
	if a := f.get("/coverage/" + mon + "/%50ICK"); a.status != 200 || a.json(t)["path_id"] != "PICK" {
		t.Fatalf("an escaped path = %d %s: it must name the same row as its decoded spelling", a.status, a.body)
	}
	f.assign("EMP-1042", mon, "PICK")
	f.wantRow(t, mon, map[string]any{"draft_heads": 1.0, "published_heads": 0.0, "gap_heads": 2.0})
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	f.wantRow(t, mon, map[string]any{"draft_heads": 0.0, "published_heads": 1.0, "gap_heads": 1.0, "version": 3.0, "updated_at": "2026-12-20T12:00:00Z"})
	f.checkTheFilters(t, mon)
}

// wantRow reads the row of the shift on PICK and compares the fields named.
func (f *fixture) wantRow(t *testing.T, shift string, want map[string]any) {
	t.Helper()
	row := f.get("/coverage/" + shift + "/PICK").json(t)
	for k, v := range want {
		if row[k] != v {
			t.Errorf("%s = %v, want %v (row %v)", k, row[k], v, row)
		}
	}
}

// checkTheFilters asks the listing for the one published row through every filter that keeps it and every one that
// drops it.
func (f *fixture) checkTheFilters(t *testing.T, mon string) {
	t.Helper()
	for target, want := range map[string]int{
		"/coverage?gap=open": 1, "/coverage?gap=closed": 0, "/coverage?path_id=PICK": 1, "/coverage?path_id=pick": 0, "/coverage?site=WH1": 1,
		"/coverage?site=WH2": 0, "/coverage?scheduled_shift_id=" + mon: 1, "/coverage?scheduled_shift_id=" + f.scheduleOne("2026-12-29"): 0,
		"/coverage?site=WH1&path_id=PICK&gap=open&scheduled_shift_id=" + mon: 1,
	} {
		if got := len(rowsOf(t, f.get(target))); got != want {
			t.Errorf("%s: %d rows, want %d", target, got, want)
		}
	}
}

// The listing is in the byte order of (site, scheduled shift, path) across pages, and every row is seen once.
func TestTheCoverageListingPagesInKeyOrder(t *testing.T) {
	f := rosterFixture(t)
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.plan("WH1", "A", mon, "PICK", 1, 1)
	f.plan("WH1", "A", mon, "PACK", 1, 1)
	f.plan("WH1", "B", tue, "PICK", 1, 1)
	f.plan("WH1", "B", tue, "pick", 1, 1)
	want := []string{mon + "/PACK", mon + "/PICK", tue + "/PICK", tue + "/pick"}
	if mon > tue {
		want = []string{tue + "/PICK", tue + "/pick", mon + "/PACK", mon + "/PICK"}
	}
	var got []string
	cursor := ""
	for range 6 {
		target := "/coverage?limit=3"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		got = append(got, keysOf(rowsOf(t, a))...)
		if cursor, _ = a.json(t)["nextCursor"].(string); cursor == "" {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listing = %v, want %v", got, want)
	}
}

func TestACoverageThatIsNotThereIsAProblem(t *testing.T) {
	f := rosterFixture(t)
	mon := f.scheduleOne("2026-12-28")
	if a := f.get("/coverage/" + mon + "/PICK"); a.status != 404 || a.slug(t) != "coverage-not-found" {
		t.Fatalf("= %d %s", a.status, a.body)
	}
}

func TestTheCoverageReadsRefuseWhatIsNotWrittenExactly(t *testing.T) {
	f := rosterFixture(t)
	mon := f.scheduleOne("2026-12-28")
	for _, tc := range []struct{ name, target, slug string }{
		{"an unknown parameter", "/coverage?color=red", "unknown-query-parameter"},
		{"a repeated site", "/coverage?site=WH1&site=WH2", "invalid-query-parameter"},
		{"a blank site", "/coverage?site=%20", "invalid-query-parameter"},
		{"a site with whitespace around it", "/coverage?site=%20WH1", "invalid-query-parameter"},
		{"a replacement character in the site", "/coverage?site=WH%EF%BF%BD", "invalid-query-parameter"},
		{"a shift that is not an id", "/coverage?scheduled_shift_id=nope", "invalid-query-parameter"},
		{"an empty shift", "/coverage?scheduled_shift_id=", "invalid-query-parameter"},
		{"an upper case shift", "/coverage?scheduled_shift_id=" + url.QueryEscape("0194F3C2-7B1A-7C3E-8A5D-1234567890AB"), "invalid-query-parameter"},
		{"a path with whitespace around it", "/coverage?path_id=PICK%20", "invalid-query-parameter"},
		{"an empty path", "/coverage?path_id=", "invalid-query-parameter"},
		{"a gap that is neither", "/coverage?gap=wide", "invalid-list-query"},
		{"a limit of zero", "/coverage?limit=0", "invalid-list-query"},
		{"a limit over the maximum", "/coverage?limit=501", "invalid-list-query"},
		{"a limit that is not a number", "/coverage?limit=ten", "invalid-query-parameter"},
		{"a cursor that is not one", "/coverage?cursor=!!", "invalid-list-query"},
		{"a repeated cursor", "/coverage?cursor=a&cursor=b", "invalid-query-parameter"},
		{"an unmatched listing with a filter", "/coverage/unmatched?site=WH1", "unknown-query-parameter"},
		{"an unmatched listing with a limit of zero", "/coverage/unmatched?limit=0", "invalid-list-query"},
		{"an unmatched listing with a bad cursor", "/coverage/unmatched?cursor=!!", "invalid-list-query"},
		{"a shift that is not an id in the path", "/coverage/nope/PICK", "invalid-path-parameter"},
		{"a path with whitespace in the path", "/coverage/" + mon + "/%20PICK", "invalid-path-parameter"},
		{"a replacement character in the path", "/coverage/" + mon + "/PI%EF%BF%BD", "invalid-path-parameter"},
	} {
		if a := f.get(tc.target); a.status != 400 || a.slug(t) != tc.slug {
			t.Errorf("%s: %s = %d %s, want 400 %s", tc.name, tc.target, a.status, a.body, tc.slug)
		}
	}
	for _, tc := range []struct{ method, target string }{{"POST", "/coverage"}, {"DELETE", "/coverage/" + mon + "/PICK"}, {"PUT", "/coverage/unmatched"}} {
		if a := f.do(tc.method, tc.target, ""); a.status != 405 {
			t.Errorf("%s %s = %d, want 405", tc.method, tc.target, a.status)
		}
	}
}

// A plan without a scheduled shift is listed, counted whole whatever the page, and feeds no coverage row.
func TestAPlanThatNamesNoShiftIsListedAsUnmatched(t *testing.T) {
	f := rosterFixture(t)
	if a := f.get("/coverage/unmatched"); a.status != 200 || string(a.body) != "{\"count\":0,\"items\":[]}\n" {
		t.Fatalf("an empty listing = %d %q", a.status, a.body)
	}
	f.plan("WH1", "SHIFT-AM", "", "PICK", 4, 2)
	f.plan("WH1", "SHIFT-AM", "", "PACK", 1, 1)
	f.plan("WH1", "SHIFT-PM", "", "PICK", 2, 1)
	if rows := rowsOf(t, f.get("/coverage")); len(rows) != 0 {
		t.Fatalf("a legacy plan fed a coverage row: %v", rows)
	}
	var got []string
	cursor := ""
	for range 5 {
		target := "/coverage/unmatched?limit=2"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		m := a.json(t)
		if m["count"] != 3.0 {
			t.Fatalf("count = %v on %s", m["count"], a.body)
		}
		for _, it := range m["items"].([]any) {
			row := it.(map[string]any)
			got = append(got, fmt.Sprintf("%s/%s/%s", row["site"], row["shift_id"], row["path_id"]))
			if row["shift_start"] != "2026-12-29T06:00:00Z" || row["heads_source"] != "forecast" {
				t.Fatalf("row = %v", row)
			}
		}
		if cursor, _ = m["nextCursor"].(string); cursor == "" {
			break
		}
	}
	if want := []string{"WH1/SHIFT-AM/PACK", "WH1/SHIFT-AM/PICK", "WH1/SHIFT-PM/PICK"}; !slices.Equal(got, want) {
		t.Fatalf("listing = %v, want %v", got, want)
	}
}

// A plan of another site than the shift is kept, listed and flagged.
func TestAPlanOfAnotherSiteIsFlagged(t *testing.T) {
	f := rosterFixture(t)
	mon := f.scheduleOne("2026-12-28")
	f.plan("WH2", "SHIFT-AM", mon, "PICK", 2, 1)
	row := f.get("/coverage/" + mon + "/PICK").json(t)
	if row["site_mismatch"] != true || row["site"] != "WH2" || row["required_heads"] != 2.0 {
		t.Fatalf("row = %v", row)
	}
}
