package mcp_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// readCase is one read tool called with arguments: what the answer must hold.
type readCase struct {
	name  string
	tool  string
	args  func(r *rig) map[string]any
	check func(t *testing.T, r *rig, got map[string]any)
}

func field(t *testing.T, m map[string]any, key string, want any) {
	t.Helper()
	if got := m[key]; got != want {
		t.Errorf("%s = %v (%T), want %v (%T) in %v", key, got, got, want, want, m)
	}
}

func seeded(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.seed()
	r.assign("EMP-1042", "mon", "PICK")
	return r
}

func definePattern(t *testing.T, r *rig) {
	t.Helper()
	for _, code := range []string{"DAY", "OLD"} {
		_, err := r.svc.DefinePattern(context.Background(), usecases.DefinePatternCmd{Site: "WH1", Code: code, PatternSpec: usecases.PatternSpec{
			Name: "Day", Zone: "Europe/Lisbon", Weekdays: []string{"Monday", "Tuesday"}, Start: "06:00", End: "14:00",
			Breaks: []usecases.BreakInput{{OffsetMinutes: 240, Minutes: 30, Paid: false}},
		}})
		must(t, err)
	}
	_, err := r.svc.RetirePattern(context.Background(), "WH1", "OLD")
	must(t, err)
}

var readCases = []readCase{
	{"a shift by id", "get_scheduled_shift",
		func(r *rig) map[string]any { return map[string]any{"scheduled_shift_id": r.shifts["mon"]} },
		func(t *testing.T, r *rig, got map[string]any) {
			field(t, got, "scheduled_shift_id", r.shifts["mon"])
			field(t, got, "site", "WH1")
			field(t, got, "date", "2026-12-28")
			field(t, got, "code", "MON")
			field(t, got, "status", "SCHEDULED")
		}},
	{"the shifts of a site in a range", "list_scheduled_shifts",
		func(*rig) map[string]any {
			return map[string]any{"site": "WH1", "from": "2026-12-29", "to": "2026-12-31", "status": "SCHEDULED", "code": "TUE"}
		},
		func(t *testing.T, r *rig, got map[string]any) {
			it := items(got)
			if len(it) != 1 || it[0]["scheduled_shift_id"] != r.shifts["tue"] {
				t.Fatalf("items = %v, want only the Tuesday shift", it)
			}
		}},
	{"the patterns of a site", "list_shift_patterns",
		func(*rig) map[string]any { return map[string]any{"site": "WH1"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			it := items(got)
			if len(it) != 1 || it[0]["code"] != "DAY" || it[0]["zone"] != "Europe/Lisbon" || it[0]["status"] != "ACTIVE" {
				t.Fatalf("items = %v", it)
			}
		}},
	{"one pattern", "get_shift_pattern",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "code": "DAY"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			field(t, got, "code", "DAY")
			field(t, got, "start", "06:00")
			field(t, got, "end", "14:00")
		}},
	{"one profile", "get_work_profile",
		func(*rig) map[string]any { return map[string]any{"associate_id": "EMP-1042"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			field(t, got, "associate_id", "EMP-1042")
			field(t, got, "home_site", "WH1")
			field(t, got, "employment", "EMPLOYEE")
			field(t, got, "contracted_weekly_minutes", float64(2400))
			if q := got["qualifications"].([]any); len(q) != 1 || q[0].(map[string]any)["name"] != "PICK" {
				t.Fatalf("qualifications = %v", q)
			}
		}},
	{"the profiles that hold a qualification on a day", "list_work_profiles",
		func(*rig) map[string]any {
			return map[string]any{"site": "WH1", "employment": "EMPLOYEE", "qualified_for": "PICK", "on": "2026-12-28"}
		},
		func(t *testing.T, _ *rig, got map[string]any) {
			if it := items(got); len(it) != 1 || it[0]["associate_id"] != "EMP-1042" {
				t.Fatalf("items = %v", it)
			}
		}},
	{"the rules of a site", "get_work_rules",
		func(*rig) map[string]any { return map[string]any{"site": "WH1"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			field(t, got, "max_shift_minutes", float64(600))
			field(t, got, "min_rest_minutes", float64(660))
			field(t, got, "max_weekly_minutes", float64(2400))
			field(t, got, "max_consecutive_days", float64(5))
			field(t, got, "publish_notice_days", float64(7))
		}},
	{"the rules of every site", "list_work_rules",
		func(*rig) map[string]any { return map[string]any{} },
		func(t *testing.T, _ *rig, got map[string]any) {
			if it := items(got); len(it) != 1 || it[0]["site"] != "WH1" {
				t.Fatalf("items = %v", it)
			}
		}},
	{"one schedule with its assignments", "get_work_schedule",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo} },
		func(t *testing.T, r *rig, got map[string]any) {
			field(t, got, "status", "DRAFT")
			field(t, got, "assignment_count", float64(1))
			a := got["assignments"].([]any)
			if len(a) != 1 || a[0].(map[string]any)["associate_id"] != "EMP-1042" || a[0].(map[string]any)["intended_path"] != "PICK" || a[0].(map[string]any)["scheduled_shift_id"] != r.shifts["mon"] {
				t.Fatalf("assignments = %v", a)
			}
		}},
	{"no published schedule while the only one is a draft", "list_work_schedules",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "status": "PUBLISHED"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			if it := items(got); len(it) != 0 {
				t.Fatalf("items = %v, want none", it)
			}
		}},
	{"the retired patterns of a site", "list_shift_patterns",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "include_retired": true} },
		func(t *testing.T, _ *rig, got map[string]any) {
			var codes []string
			for _, it := range items(got) {
				codes = append(codes, it["code"].(string)+"/"+it["status"].(string))
			}
			if len(codes) != 2 {
				t.Fatalf("patterns with the retired ones = %v, want DAY/ACTIVE and OLD/RETIRED", codes)
			}
		}},
	{"the schedules of a site by status", "list_work_schedules",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "status": "DRAFT"} },
		func(t *testing.T, _ *rig, got map[string]any) {
			if it := items(got); len(it) != 1 || it[0]["from"] != periodFrom || it[0]["to"] != periodTo {
				t.Fatalf("items = %v", it)
			}
			if _, has := got["nextCursor"]; has {
				t.Errorf("the last page carries a nextCursor: %v", got)
			}
		}},
	{"the coverage of one shift and path", "get_coverage",
		func(r *rig) map[string]any {
			return map[string]any{"scheduled_shift_id": r.shifts["mon"], "path_id": "PICK"}
		},
		func(t *testing.T, _ *rig, got map[string]any) {
			field(t, got, "required_heads", float64(2))
			field(t, got, "draft_heads", float64(1))
			field(t, got, "published_heads", float64(0))
			field(t, got, "gap_heads", float64(2))
		}},
	{"the open coverage gaps of a site", "list_coverage",
		func(*rig) map[string]any { return map[string]any{"site": "WH1", "gap": "open", "path_id": "PACK"} },
		func(t *testing.T, r *rig, got map[string]any) {
			if it := items(got); len(it) != 1 || it[0]["scheduled_shift_id"] != r.shifts["tue"] || it[0]["path_id"] != "PACK" {
				t.Fatalf("items = %v", it)
			}
		}},
	{"the plans that name no shift", "list_unmatched_plans",
		func(*rig) map[string]any { return map[string]any{} },
		func(t *testing.T, _ *rig, got map[string]any) {
			field(t, got, "count", float64(1))
			it := items(got)
			if len(it) != 1 || it[0]["path_id"] != "LOAD" || it[0]["planned_heads"] != float64(4) {
				t.Fatalf("items = %v", it)
			}
		}},
}

func TestEveryReadToolAnswersWhatTheUseCaseAnswers(t *testing.T) {
	r := seeded(t)
	definePattern(t, r)
	recordUnmatched(t, r)
	for _, tc := range readCases {
		t.Run(tc.tool+" "+tc.name, func(t *testing.T) {
			tc.check(t, r, r.ok(tc.tool, tc.args(r)))
		})
	}
	covered := map[string]bool{}
	for _, tc := range readCases {
		covered[tc.tool] = true
	}
	if len(covered) != 13 {
		t.Fatalf("%d read tools have a case, want all 13", len(covered))
	}
}

// refusalCases are the arguments a read tool is refused for and the slug of the REST problem that says why.
var refusalCases = []struct {
	tool string
	args map[string]any
	slug string
}{
	{"get_scheduled_shift", map[string]any{"scheduled_shift_id": "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"}, "not-found"},
	{"get_scheduled_shift", map[string]any{"scheduled_shift_id": "nope"}, "invalid-scheduled-shift-id"},
	{"list_scheduled_shifts", map[string]any{"site": " "}, "invalid-site-code"},
	{"list_scheduled_shifts", map[string]any{"site": "WH1", "status": "HALF"}, "invalid-list-query"},
	{"list_scheduled_shifts", map[string]any{"site": "WH1", "from": "2026-12-30", "to": "2026-12-01"}, "invalid-range"},
	{"list_scheduled_shifts", map[string]any{"site": "WH1", "from": "30/12/2026"}, "invalid-local-date"},
	{"get_shift_pattern", map[string]any{"site": "WH1", "code": "NIGHT"}, "not-found"},
	{"get_shift_pattern", map[string]any{"site": "WH1", "code": "a b"}, "invalid-shift-code"},
	{"get_work_profile", map[string]any{"associate_id": "EMP-9"}, "profile-not-found"},
	{"list_work_profiles", map[string]any{"qualified_for": "PICK"}, "invalid-list-query"},
	{"get_work_rules", map[string]any{"site": "WH9"}, "work-rules-not-found"},
	{"list_work_rules", map[string]any{"cursor": "%%%"}, "invalid-list-query"},
	{"get_work_schedule", map[string]any{"site": "WH1", "from": "2026-01-01", "to": "2026-01-07"}, "work-schedule-not-found"},
	{"get_work_schedule", map[string]any{"site": "WH1", "from": "2026-01-07", "to": "2026-01-01"}, "invalid-period"},
	{"list_work_schedules", map[string]any{"status": "HALF"}, "invalid-list-query"},
	{"get_coverage", map[string]any{"scheduled_shift_id": "0194f3c2-7b1a-7c3e-8a5d-1234567890ab", "path_id": "PICK"}, "coverage-not-found"},
	{"list_coverage", map[string]any{"gap": "half"}, "invalid-list-query"},
	{"list_unmatched_plans", map[string]any{"limit": -1}, "invalid-list-query"},
}

func TestAReadToolRefusalCarriesTheSlugOfItsRESTProblem(t *testing.T) {
	r := seeded(t)
	for _, tc := range refusalCases {
		res := r.call(tc.tool, tc.args)
		if !res.IsError {
			t.Errorf("%s %v: not refused", tc.tool, tc.args)
			continue
		}
		got := structured(t, res)
		if got["slug"] != tc.slug || got["detail"] == "" || got["retryable"] == nil {
			t.Errorf("%s %v: refusal = %v, want slug %s", tc.tool, tc.args, got, tc.slug)
		}
		if want := tc.slug + ": " + got["detail"].(string); text(res) != want {
			t.Errorf("%s: text = %q, want %q", tc.tool, text(res), want)
		}
	}
}

// pagedCalls are the list tools with the arguments that give several pages and the key of an item.
var pagedCalls = []struct {
	tool string
	args map[string]any
	id   func(map[string]any) string
}{
	{"list_scheduled_shifts", map[string]any{"site": "WH1"}, func(m map[string]any) string { return m["scheduled_shift_id"].(string) }},
	{"list_work_profiles", map[string]any{}, func(m map[string]any) string { return m["associate_id"].(string) }},
	{"list_coverage", map[string]any{}, func(m map[string]any) string { return m["scheduled_shift_id"].(string) + m["path_id"].(string) }},
	{"list_unmatched_plans", map[string]any{}, func(m map[string]any) string { return m["path_id"].(string) }},
}

// walk reads a list tool page by page with limit 1, following nextCursor, and returns the key of every item it met.
func walk(t *testing.T, r *rig, tool string, base map[string]any, id func(map[string]any) string) []string {
	t.Helper()
	args := map[string]any{"limit": 1}
	for k, v := range base {
		args[k] = v
	}
	var walked []string
	for page := 0; page < 5; page++ {
		got := r.ok(tool, args)
		it := items(got)
		if len(it) != 1 {
			t.Fatalf("page %d holds %d items with limit 1: %v", page, len(it), got)
		}
		walked = append(walked, id(it[0]))
		cursor, more := got["nextCursor"].(string)
		if !more {
			break
		}
		args["cursor"] = cursor
	}
	return walked
}

func TestAListToolPagesWithTheKeysetCursorOfTheUseCase(t *testing.T) {
	r := seeded(t)
	recordUnmatched(t, r)
	recordUnmatchedAgain(t, r)
	for _, tc := range pagedCalls {
		t.Run(tc.tool, func(t *testing.T) {
			walked := walk(t, r, tc.tool, tc.args, tc.id)
			if len(walked) != 2 || walked[0] == walked[1] {
				t.Fatalf("walked %v, want the two distinct items there are", walked)
			}
		})
	}
}

func TestAListToolRefusesALimitOverTheCapOfTheRESTAPI(t *testing.T) {
	r := seeded(t)
	for _, tool := range []string{"list_scheduled_shifts", "list_work_profiles", "list_work_rules", "list_work_schedules", "list_coverage", "list_unmatched_plans"} {
		args := map[string]any{"site": "WH1", "limit": usecases.MaxListLimit + 1}
		if tool == "list_work_rules" || tool == "list_unmatched_plans" {
			args = map[string]any{"limit": usecases.MaxListLimit + 1}
		}
		if got := r.refused(tool, args); got["slug"] != "invalid-list-query" {
			t.Errorf("%s with limit %d: %v", tool, usecases.MaxListLimit+1, got)
		}
		args["limit"] = usecases.MaxListLimit
		if res := r.call(tool, args); res.IsError {
			t.Errorf("%s with limit %d is refused: %s", tool, usecases.MaxListLimit, text(res))
		}
	}
}

func TestAnUnknownArgumentIsRefusedBeforeTheUseCaseRuns(t *testing.T) {
	r := seeded(t)
	res := r.call("get_work_rules", map[string]any{"site": "WH1", "colour": "red"})
	if !res.IsError || text(res) == "" {
		t.Fatalf("an unknown argument was accepted: %s", text(res))
	}
}
