package mcp_test

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// agent is a scripted model: it calls tools over the wire the way a host would and keeps what each call answered.
type agent struct {
	t       *testing.T
	session *sdk.ClientSession
}

func (a *agent) call(tool string, args map[string]any) (map[string]any, *sdk.CallToolResult) {
	a.t.Helper()
	res, err := a.session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	return structured(a.t, res), res
}

func newAgent(t *testing.T) (*agent, *rig) {
	t.Helper()
	r := seeded(t)
	_, err := r.profiles.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: "EMP-2001", Qualification: "PICK", ValidFrom: "2026-01-01"})
	must(t, err)
	r.assign("EMP-2001", "mon", "PICK")
	return &agent{t: t, session: wireSession(t, r.deps)}, r
}

// Scenario: "list the Monday roster". The agent finds Monday's shift, reads the schedule and sees who stands on it.
func TestEvalScenario_ListTheMondayRoster(t *testing.T) {
	a, r := newAgent(t)
	shifts, _ := a.call("list_scheduled_shifts", map[string]any{"site": "WH1", "from": "2026-12-28", "to": "2026-12-28"})
	if got := items(shifts); len(got) != 1 || got[0]["scheduled_shift_id"] != r.shifts["mon"] {
		t.Fatalf("Monday's shifts = %v", got)
	}
	sched, _ := a.call("get_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo})
	who := map[string]bool{}
	for _, as := range sched["assignments"].([]any) {
		if as.(map[string]any)["scheduled_shift_id"] == r.shifts["mon"] {
			who[as.(map[string]any)["associate_id"].(string)] = true
		}
	}
	if !who["EMP-1042"] || !who["EMP-2001"] || len(who) != 2 {
		t.Fatalf("on Monday: %v", who)
	}
}

// Scenario: "read a coverage gap". Before the publication the two heads on Monday are draft heads: the gap is open on both
// shifts. The agent publishes and asks again: Monday's gap is closed, Tuesday's stays open.
func TestEvalScenario_ReadACoverageGap(t *testing.T) {
	a, r := newAgent(t)
	gaps, _ := a.call("list_coverage", map[string]any{"site": "WH1", "gap": "open"})
	if len(items(gaps)) != 2 {
		t.Fatalf("open gaps = %v", gaps)
	}
	one, _ := a.call("get_coverage", map[string]any{"scheduled_shift_id": r.shifts["mon"], "path_id": "PICK"})
	if one["required_heads"] != 2.0 || one["draft_heads"] != 2.0 || one["published_heads"] != 0.0 || one["gap_heads"] != 2.0 {
		t.Fatalf("Monday PICK before the publication = %v", one)
	}
	if _, res := a.call("publish_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": "eval-gap"}); res.IsError {
		t.Fatal("the publication was refused")
	}
	closed, _ := a.call("list_coverage", map[string]any{"site": "WH1", "gap": "closed"})
	if got := items(closed); len(got) != 1 || got[0]["scheduled_shift_id"] != r.shifts["mon"] || got[0]["gap_heads"] != 0.0 {
		t.Fatalf("closed gaps after the publication = %v", got)
	}
	open, _ := a.call("list_coverage", map[string]any{"site": "WH1", "gap": "open"})
	if got := items(open); len(got) != 1 || got[0]["scheduled_shift_id"] != r.shifts["tue"] {
		t.Fatalf("open gaps after the publication = %v", got)
	}
}

// Scenario: "publish a roster with violations and read them". The refusal is a tool error that lists what is wrong; nothing
// was published; the agent reads the schedule to confirm it is still a draft.
func TestEvalScenario_PublishARosterWithViolations(t *testing.T) {
	a, r := newAgent(t)
	breakRoster(t, r)
	out, res := a.call("publish_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": "eval-1"})
	if !res.IsError || out["slug"] != "schedule-not-publishable" || out["violation_count"] != 1.0 {
		t.Fatalf("refusal = %v", out)
	}
	v := out["violations"].([]any)[0].(map[string]any)
	if v["code"] != "qualification-missing" || v["associate_id"] != "EMP-1042" {
		t.Fatalf("violation = %v", v)
	}
	if sched, _ := a.call("get_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo}); sched["status"] != "DRAFT" {
		t.Fatalf("schedule = %v", sched["status"])
	}
}

// Scenario: "publish, then replay". The second call with the same key and the same body answers the first answer.
func TestEvalScenario_PublishThenReplay(t *testing.T) {
	a, _ := newAgent(t)
	args := map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": "eval-2", "initiated_by": map[string]any{"agent": "eval"}}
	first, res1 := a.call("publish_work_schedule", args)
	again, res2 := a.call("publish_work_schedule", args)
	if res1.IsError || res2.IsError || replayed(res1) || !replayed(res2) || !equalJSON(first, again) {
		t.Fatalf("first %v (replayed %v), again %v (replayed %v)", first, replayed(res1), again, replayed(res2))
	}
}

// Scenario: "the same key with another body". The agent reuses a key for another period: refused, as REST does with 422.
func TestEvalScenario_TheSameKeyWithAnotherBodyIsRefused(t *testing.T) {
	a, _ := newAgent(t)
	args := map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": "eval-3"}
	if _, res := a.call("publish_work_schedule", args); res.IsError {
		t.Fatal("the first publication was refused")
	}
	args["to"] = "2027-01-24"
	out, res := a.call("publish_work_schedule", args)
	if !res.IsError || out["slug"] != "idempotency-key-reused" || out["retryable"] != false {
		t.Fatalf("reuse = %v", out)
	}
}
