package mcp_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Every filter of a list tool must narrow the answer ON ITS OWN. The table case of readCases sends all the filters of a
// tool in one call, so each is redundant with another and dropping one is invisible there. widen adds a second site (a
// shift, a plan and a schedule), a second period of WH1 and an agency worker at WH2, and the tests below ask with ONE filter
// at a time.

func widen(t *testing.T, r *rig) {
	t.Helper()
	ctx := context.Background()
	d := "2026-12-30"
	v, err := r.svc.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH2", Code: "WED", Date: d, Window: usecases.WindowInput{Start: d + "T08:00:00Z", End: d + "T16:00:00Z"}})
	must(t, err)
	r.shifts["wh2"] = v.Id
	_, err = r.recorder().Execute(ctx, "plan-wh2", coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH2", ShiftId: "SHIFT-wh2", Path: shared.QualificationName("PICK")},
		PlannedHeads: 1, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(v.Id), Version: 1,
	})
	must(t, err)
	_, err = r.schedules.OpenSchedule(ctx, usecases.ScheduleRef{Site: "WH2", From: periodFrom, To: periodTo})
	must(t, err)
	_, err = r.schedules.OpenSchedule(ctx, usecases.ScheduleRef{Site: "WH1", From: "2027-01-18", To: "2027-02-14"})
	must(t, err)
	_, err = r.profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: "AGY-1", ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH2", Employment: "AGENCY", ContractedWeeklyMinutes: 1200, EngagementEndsOn: "2027-06-30"}})
	must(t, err)
}

func keysOf(its []map[string]any, key string) []any {
	var out []any
	for _, it := range its {
		out = append(out, it[key])
	}
	return out
}

func TestEachFilterOfAListToolNarrowsOnItsOwn(t *testing.T) {
	r := seeded(t)
	widen(t, r)
	one := func(tool string, args map[string]any, key string, want any) {
		t.Helper()
		got := keysOf(items(r.ok(tool, args)), key)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s %v: %s = %v, want exactly [%v]", tool, args, key, got, want)
		}
	}
	one("list_scheduled_shifts", map[string]any{"site": "WH1", "code": "TUE"}, "scheduled_shift_id", r.shifts["tue"])
	one("list_work_profiles", map[string]any{"site": "WH2"}, "associate_id", "AGY-1")
	one("list_work_profiles", map[string]any{"employment": "AGENCY"}, "associate_id", "AGY-1")
	one("list_coverage", map[string]any{"site": "WH2"}, "scheduled_shift_id", r.shifts["wh2"])
	one("list_coverage", map[string]any{"scheduled_shift_id": r.shifts["tue"]}, "scheduled_shift_id", r.shifts["tue"])
	one("list_coverage", map[string]any{"path_id": "PACK"}, "scheduled_shift_id", r.shifts["tue"])
	one("list_work_schedules", map[string]any{"site": "WH2"}, "site", "WH2")
	if n := len(items(r.ok("list_work_schedules", map[string]any{"site": "WH1"}))); n != 2 {
		t.Errorf("list_work_schedules site WH1 = %d items, want 2", n)
	}
	if n := len(items(r.ok("list_work_schedules", map[string]any{"status": "PUBLISHED"}))); n != 0 {
		t.Errorf("list_work_schedules status PUBLISHED = %d items, want 0 (every schedule is a draft)", n)
	}
}

func TestListWorkSchedulesPagesWithTheKeysetCursor(t *testing.T) {
	r := seeded(t)
	widen(t, r)
	walked := walk(t, r, "list_work_schedules", map[string]any{"site": "WH1"}, func(m map[string]any) string { return m["from"].(string) })
	if len(walked) != 2 || walked[0] == walked[1] {
		t.Fatalf("walked %v, want the two distinct WH1 schedules", walked)
	}
}

// The six list tools refuse a limit of 0 and a negative one as the REST API does (400 invalid-list-query): 0 is "given",
// not "omitted".
func TestAListToolRefusesALimitOfZeroOrLess(t *testing.T) {
	r := seeded(t)
	for _, tool := range []string{"list_scheduled_shifts", "list_work_profiles", "list_work_rules", "list_work_schedules", "list_coverage", "list_unmatched_plans"} {
		base := map[string]any{}
		if tool == "list_scheduled_shifts" {
			base["site"] = "WH1"
		}
		for _, limit := range []int{0, -1} {
			args := map[string]any{"limit": limit}
			for k, v := range base {
				args[k] = v
			}
			if got := r.refused(tool, args); got["slug"] != "invalid-list-query" {
				t.Errorf("%s with limit %d: %v", tool, limit, got)
			}
		}
		args := map[string]any{"limit": 1}
		for k, v := range base {
			args[k] = v
		}
		if res := r.call(tool, args); res.IsError {
			t.Errorf("%s with limit 1 is refused: %s", tool, text(res))
		}
	}
}
