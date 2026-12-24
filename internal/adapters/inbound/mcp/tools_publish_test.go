package mcp_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const replayedKey = "com.warehouse/idempotency-replayed"

func replayed(res *sdk.CallToolResult) bool {
	v, _ := res.Meta[replayedKey].(bool)
	return v
}

// published returns the SchedulePublished events the store holds and the messages of the outbox that carry them.
func published(r *rig) (evs []schedule.SchedulePublished, data []map[string]any) {
	for _, ev := range r.store.Appended() {
		if p, ok := ev.(schedule.SchedulePublished); ok {
			evs = append(evs, p)
		}
	}
	for _, m := range r.store.Messages() {
		if m.EventType != "com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished" {
			continue
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(m.Value, &env); err != nil {
			panic(err)
		}
		data = append(data, env.Data)
	}
	return evs, data
}

func TestPublishRunsThePublicationUseCaseAndStampsTheAgent(t *testing.T) {
	r := seeded(t)
	got := r.ok("publish_work_schedule", r.publishArgs(map[string]any{"initiated_by": map[string]any{"agent": " planner-7 "}}))
	field(t, got, "status", "PUBLISHED")
	field(t, got, "site", "WH1")
	field(t, got, "assignment_count", float64(1))
	field(t, got, "version", float64(3))
	if got["published_at"] == "" || got["published_at"] == nil {
		t.Fatalf("no published_at: %v", got)
	}
	evs, data := published(r)
	if len(evs) != 1 || len(data) != 1 {
		t.Fatalf("%d SchedulePublished events and %d messages", len(evs), len(data))
	}
	by, _ := shared.NewInitiator(shared.ViaMCP, "planner-7")
	if evs[0].InitiatedBy != by {
		t.Fatalf("event stamped %+v, want %+v", evs[0].InitiatedBy, by)
	}
	if want := map[string]any{"agent": "planner-7", "via": "mcp"}; !equalJSON(data[0]["initiated_by"], want) {
		t.Fatalf("outbox initiated_by = %v, want %v", data[0]["initiated_by"], want)
	}
	names := r.store.EventNames()
	at := slices.Index(names, "SchedulePublished")
	if at < 0 || names[at+1] != "AssociateScheduled" {
		t.Fatalf("events = %v", names)
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestPublishWithoutInitiatedByStampsNothing(t *testing.T) {
	r := seeded(t)
	r.ok("publish_work_schedule", r.publishArgs(nil))
	evs, data := published(r)
	if len(evs) != 1 || !evs[0].InitiatedBy.IsZero() {
		t.Fatalf("events = %+v", evs)
	}
	if _, has := data[0]["initiated_by"]; has {
		t.Fatalf("the outbox row carries initiated_by: %v", data[0])
	}
}

func TestPublishRefusesABadInitiatedByWithoutRunningTheUseCase(t *testing.T) {
	r := seeded(t)
	for name, by := range map[string]map[string]any{"blank": {"agent": "  "}, "too long": {"agent": strings.Repeat("a", 129)}, "a control character": {"agent": "a\nb"}} {
		got := r.refused("publish_work_schedule", r.publishArgs(map[string]any{"initiated_by": by}))
		if got["slug"] != "invalid-initiator" {
			t.Errorf("%s: %v", name, got)
		}
	}
	if evs, _ := published(r); len(evs) != 0 {
		t.Fatalf("a refused call published: %v", evs)
	}
}

func TestPublishRequiresAValidIdempotencyKey(t *testing.T) {
	r := seeded(t)
	args := r.publishArgs(nil)
	delete(args, "idempotency_key")
	if res := r.call("publish_work_schedule", args); !res.IsError {
		t.Fatal("a call without idempotency_key was accepted")
	}
	for name, tc := range map[string]struct{ key, slug string }{
		"empty": {"", "idempotency-key-required"}, "too long": {strings.Repeat("k", 129), "idempotency-key-invalid"},
		"not printable": {"a\tb", "idempotency-key-invalid"}, "not ascii": {"chave-\u00e9", "idempotency-key-invalid"},
	} {
		got := r.refused("publish_work_schedule", r.publishArgs(map[string]any{"idempotency_key": tc.key}))
		if got["slug"] != tc.slug {
			t.Errorf("%s: %v, want %s", name, got, tc.slug)
		}
	}
	for _, key := range []string{"k", strings.Repeat("k", 128), "~ printable !"} {
		args := r.publishArgs(map[string]any{"idempotency_key": key, "site": "WH9"})
		if got := r.refused("publish_work_schedule", args); got["slug"] != "work-schedule-not-found" {
			t.Errorf("key %q: %v", key, got)
		}
	}
	if evs, _ := published(r); len(evs) != 0 {
		t.Fatal("a refused call published")
	}
}

// An idempotency key holds printable ASCII only: every control character is refused, at the 0x1f boundary too.
func TestAnIdempotencyKeyMayNotHoldAControlCharacter(t *testing.T) {
	r := seeded(t)
	for _, key := range []string{"a\x1fb", "a\x7fb", "a\tb", "a\x00b"} {
		if got := r.refused("publish_work_schedule", r.publishArgs(map[string]any{"idempotency_key": key})); got["slug"] != "idempotency-key-invalid" {
			t.Errorf("key %q: %v", key, got)
		}
	}
}

func TestPublishReplayAnswersTheStoredAnswerAndRaisesNothingNew(t *testing.T) {
	r := seeded(t)
	args := r.publishArgs(nil)
	first := r.call("publish_work_schedule", args)
	if first.IsError || replayed(first) {
		t.Fatalf("first call: %s %v", text(first), first.Meta)
	}
	before := len(r.store.Appended())
	again := r.call("publish_work_schedule", args)
	if again.IsError || !replayed(again) {
		t.Fatalf("the replay: error %v replayed %v: %s", again.IsError, replayed(again), text(again))
	}
	if !equalJSON(again.StructuredContent, first.StructuredContent) {
		t.Fatalf("replay %v differs from the first answer %v", again.StructuredContent, first.StructuredContent)
	}
	if len(r.store.Appended()) != before {
		t.Fatal("the replay raised events")
	}
	// Another agent id retrying the same publication is the same call: attribution is not part of the request.
	other := map[string]any{"initiated_by": map[string]any{"agent": "someone-else"}}
	for k, v := range args {
		other[k] = v
	}
	if res := r.call("publish_work_schedule", other); res.IsError || !replayed(res) {
		t.Fatalf("a retry by another agent: %s", text(res))
	}
}

func TestPublishTheSameKeyWithAnotherPeriodIsRefusedAsInRest(t *testing.T) {
	r := seeded(t)
	args := r.publishArgs(nil)
	r.ok("publish_work_schedule", args)
	for name, change := range map[string]map[string]any{
		"another site": {"site": "WH2"}, "another start": {"from": "2026-12-22"}, "another end": {"to": "2027-01-18"},
	} {
		other := map[string]any{}
		for k, v := range args {
			other[k] = v
		}
		for k, v := range change {
			other[k] = v
		}
		got := r.refused("publish_work_schedule", other)
		if got["slug"] != "idempotency-key-reused" || got["retryable"] != false {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func breakRoster(t *testing.T, r *rig) {
	t.Helper()
	// The associate loses the qualification the roster names after the assignment: the publication judges it again.
	_, err := r.profiles.RevokeQualification(context.Background(), "EMP-1042", "PICK")
	must(t, err)
}

func TestPublishARosterThatBreaksARuleIsRefusedWholeAndListsTheViolations(t *testing.T) {
	r := seeded(t)
	breakRoster(t, r)
	events := len(r.store.Appended())
	got := r.refused("publish_work_schedule", r.publishArgs(nil))
	if got["slug"] != "schedule-not-publishable" || got["retryable"] != true {
		t.Fatalf("refusal = %v", got)
	}
	field(t, got, "violation_count", float64(1))
	v := got["violations"].([]any)
	if len(v) != 1 {
		t.Fatalf("violations = %v", v)
	}
	one := v[0].(map[string]any)
	if one["code"] != "qualification-missing" || one["associate_id"] != "EMP-1042" || one["scheduled_shift_id"] != r.shifts["mon"] {
		t.Fatalf("violation = %v", one)
	}
	if len(r.store.Appended()) != events {
		t.Fatal("a refused publication raised events")
	}
	if sc := r.ok("get_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo}); sc["status"] != "DRAFT" {
		t.Fatalf("the refused schedule is %v", sc["status"])
	}
}

func TestARetryableRefusalIsNotStoredSoTheSameKeyRetriesTheWork(t *testing.T) {
	r := seeded(t)
	breakRoster(t, r)
	args := r.publishArgs(nil)
	if got := r.refused("publish_work_schedule", args); got["slug"] != "schedule-not-publishable" {
		t.Fatalf("first: %v", got)
	}
	// The roster is mended: the associate holds the qualification again, and the SAME key now publishes.
	_, err := r.profiles.GrantQualification(context.Background(), grantPick())
	must(t, err)
	res := r.call("publish_work_schedule", args)
	if res.IsError || replayed(res) {
		t.Fatalf("the retry with the same key: error %v replayed %v: %s", res.IsError, replayed(res), text(res))
	}
	// And another body under a released key is a new request, not a reuse.
	if got := r.refused("publish_work_schedule", r.publishArgs(map[string]any{"idempotency_key": "free-key", "to": "2027-01-10"})); got["slug"] != "work-schedule-not-found" {
		t.Fatalf("a missing schedule: %v", got)
	}
	if got := r.refused("publish_work_schedule", r.publishArgs(map[string]any{"idempotency_key": "free-key"})); got["slug"] != "schedule-already-published" {
		t.Fatalf("the released key with another body: %v", got)
	}
}

func TestAFinalRefusalIsStoredAndReplayed(t *testing.T) {
	r := seeded(t)
	r.ok("publish_work_schedule", r.publishArgs(nil))
	args := r.publishArgs(map[string]any{"idempotency_key": "final-key"})
	first := r.call("publish_work_schedule", args)
	if !first.IsError || structured(t, first)["slug"] != "schedule-already-published" || replayed(first) {
		t.Fatalf("first refusal: %s %v", text(first), first.Meta)
	}
	if got := structured(t, first); got["retryable"] != false {
		t.Fatalf("a FINAL refusal is retryable: %v", got)
	}
	again := r.call("publish_work_schedule", args)
	if !again.IsError || !replayed(again) || structured(t, again)["slug"] != "schedule-already-published" {
		t.Fatalf("replayed refusal: %s %v", text(again), again.Meta)
	}
	if got := r.refused("publish_work_schedule", map[string]any{"site": "WH1", "from": periodFrom, "to": "2027-01-10", "idempotency_key": "final-key"}); got["slug"] != "idempotency-key-reused" {
		t.Fatalf("reuse after a stored refusal: %v", got)
	}
}

func TestPublishAnAbsentScheduleAndABadPeriodAreRefusedWithTheSlugsOfRest(t *testing.T) {
	r := seeded(t)
	for name, tc := range map[string]struct {
		args map[string]any
		slug string
	}{
		"no such schedule":   {map[string]any{"to": "2027-01-10"}, "work-schedule-not-found"},
		"a bad site":         {map[string]any{"site": " "}, "invalid-site-code"},
		"a bad day":          {map[string]any{"from": "2026-13-01"}, "invalid-local-date"},
		"a period backwards": {map[string]any{"from": "2027-01-10", "to": "2026-12-21"}, "invalid-period"},
	} {
		if got := r.refused("publish_work_schedule", r.publishArgs(tc.args)); got["slug"] != tc.slug {
			t.Errorf("%s: %v, want %s", name, got, tc.slug)
		}
	}
}

func TestConcurrentIdenticalPublishesAreOneExecutionAndReplays(t *testing.T) {
	r := seeded(t)
	args := r.publishArgs(nil)
	const n = 20
	results := make([]*sdk.CallToolResult, n)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := r.session.CallTool(context.Background(), &sdk.CallToolParams{Name: "publish_work_schedule", Arguments: args})
			if err != nil {
				t.Errorf("call %d: %v", i, err)
				return
			}
			results[i] = res
		}()
	}
	wg.Wait()
	fresh := 0
	for i, res := range results {
		switch {
		case res == nil:
		case res.IsError:
			t.Errorf("call %d refused: %s", i, text(res))
		case !replayed(res):
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("%d calls ran the publication, want exactly one", fresh)
	}
	if evs, _ := published(r); len(evs) != 1 {
		t.Fatalf("%d SchedulePublished events", len(evs))
	}
}

func TestPublishIsUnavailableWithoutAnyPortOfItsIdempotencyGuard(t *testing.T) {
	for name, drop := range map[string]func(*inboundmcp.IdempotencyDeps){
		"the whole guard":  func(g *inboundmcp.IdempotencyDeps) { *g = inboundmcp.IdempotencyDeps{} },
		"the unit of work": func(g *inboundmcp.IdempotencyDeps) { g.UoW = nil },
		"the store":        func(g *inboundmcp.IdempotencyDeps) { g.Store = nil },
		"the clock":        func(g *inboundmcp.IdempotencyDeps) { g.Clock = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRigWith(t, func(d *inboundmcp.Deps) { drop(&d.Idempotency) })
			res, err := r.session.ListTools(context.Background(), nil)
			must(t, err)
			for _, tool := range res.Tools {
				if tool.Name == "publish_work_schedule" {
					t.Fatal("publish_work_schedule is registered without a port of its idempotency guard")
				}
			}
			if len(res.Tools) != 13 {
				t.Fatalf("%d tools without the guard, want the 13 reads", len(res.Tools))
			}
		})
	}
}
