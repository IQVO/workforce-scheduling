package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// TestMain keeps the expected "unexpected error" log lines out of the output.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// t0 is "now" in the tests: Sunday 2026-12-20 at noon UTC.
var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

const (
	periodFrom = "2026-12-21"
	periodTo   = "2027-01-17"
)

// rig is the MCP adapter over the in-memory twin: the real tools, the real idempotency guard, the real use cases and a
// real MCP client session over in-memory transports.
type rig struct {
	t         *testing.T
	store     *memory.Store
	clock     *memory.FixedClock
	svc       *usecases.Service
	profiles  *usecases.ProfileService
	rules     *usecases.RulesService
	schedules *usecases.ScheduleService
	coverage  *usecases.CoverageService
	deps      inboundmcp.Deps
	session   *sdk.ClientSession
	shifts    map[string]string // label -> scheduled shift id
	keys      int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return newRigWith(t, nil)
}

// newRigWith builds the rig; adjust may drop or swap a dependency before the server is built.
func newRigWith(t *testing.T, adjust func(*inboundmcp.Deps)) *rig {
	t.Helper()
	return newRigCfg(t, adherence.DefaultConfig(), adjust)
}

// newRigCfg is newRigWith with the configuration of the adherence chosen (the default one collects no facts).
func newRigCfg(t *testing.T, cfg adherence.Config, adjust func(*inboundmcp.Deps)) *rig {
	t.Helper()
	s := memory.NewStore()
	clock := memory.NewFixedClock(t0)
	r := &rig{t: t, store: s, clock: clock, shifts: map[string]string{}}
	r.svc = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clock, Ids: memory.NewSeqIds(), Events: s})
	r.profiles = usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: clock, Events: s})
	r.rules = usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: clock, Events: s})
	r.schedules = usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: availability.NoTimeOff{},
		UoW: s, Clock: clock, Events: s, Coverage: s.Coverage(),
		Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg),
	})
	r.coverage = usecases.NewCoverageService(s.CoverageReader())
	r.deps = inboundmcp.Deps{
		Calendar: r.svc, Profiles: r.profiles, Rules: r.rules, Schedules: r.schedules, Coverage: r.coverage,
		Idempotency: inboundmcp.IdempotencyDeps{UoW: s, Store: s.Idempotency(), Clock: clock},
	}
	if adjust != nil {
		adjust(&r.deps)
	}
	r.session = connect(t, inboundmcp.NewServer(r.deps))
	return r
}

// connect opens a client session on server over in-memory transports.
func connect(t *testing.T, server *sdk.Server) *sdk.ClientSession {
	t.Helper()
	ct, st := sdk.NewInMemoryTransports()
	ss, err := server.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seed gives WH1 two one-off shifts, the work rules, two associates, an open schedule and a labour plan for each shift.
func (r *rig) seed() {
	r.t.Helper()
	ctx := context.Background()
	for label, day := range map[string]string{"mon": "2026-12-28", "tue": "2026-12-29"} {
		v, err := r.svc.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH1", Code: strings.ToUpper(label), Date: day, Window: usecases.WindowInput{Start: day + "T08:00:00Z", End: day + "T16:00:00Z"}})
		must(r.t, err)
		r.shifts[label] = v.Id
	}
	_, _, err := r.rules.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7})
	must(r.t, err)
	for _, id := range []string{"EMP-1042", "EMP-2001"} {
		_, err = r.profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}})
		must(r.t, err)
	}
	_, err = r.profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: "EMP-1042", Qualification: "PICK", ValidFrom: "2026-01-01"})
	must(r.t, err)
	_, err = r.schedules.OpenSchedule(ctx, r.ref())
	must(r.t, err)
	for label, path := range map[string]string{"mon": "PICK", "tue": "PACK"} {
		_, err = r.recorder().Execute(ctx, "plan-"+label, coverage.Requirement{
			Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-" + label, Path: shared.QualificationName(path)},
			PlannedHeads: 2, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(r.shifts[label]), Version: 1,
		})
		must(r.t, err)
	}
}

func (r *rig) recorder() *usecases.RecordLabourRequirement {
	return &usecases.RecordLabourRequirement{Requirements: r.store.Requirements(), Consumed: r.store.ConsumedEvents(), Coverage: r.store.Coverage(), UoW: r.store, Clock: r.clock, Events: r.store}
}

func (r *rig) ref() usecases.ScheduleRef {
	return usecases.ScheduleRef{Site: "WH1", From: periodFrom, To: periodTo}
}

func (r *rig) assign(who, shift, path string) {
	r.t.Helper()
	_, err := r.schedules.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: r.ref(), AssociateId: who, ScheduledShiftId: r.shifts[shift], IntendedPath: path})
	must(r.t, err)
}

// call calls a tool and returns its result.
func (r *rig) call(name string, args map[string]any) *sdk.CallToolResult {
	r.t.Helper()
	res, err := r.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		r.t.Fatalf("call %s: %v", name, err)
	}
	return res
}

// ok calls a tool that must succeed and returns its structured answer.
func (r *rig) ok(name string, args map[string]any) map[string]any {
	r.t.Helper()
	res := r.call(name, args)
	if res.IsError {
		r.t.Fatalf("%s refused: %s", name, text(res))
	}
	return structured(r.t, res)
}

// refused calls a tool that must be refused and returns the structured refusal.
func (r *rig) refused(name string, args map[string]any) map[string]any {
	r.t.Helper()
	res := r.call(name, args)
	if !res.IsError {
		r.t.Fatalf("%s was not refused: %s", name, text(res))
	}
	return structured(r.t, res)
}

func (r *rig) key() string {
	r.keys++
	return fmt.Sprintf("key-%d", r.keys)
}

func text(res *sdk.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func structured(t *testing.T, res *sdk.CallToolResult) map[string]any {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("structured content is not an object: %s", raw)
	}
	return m
}

func items(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, it := range m["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func (r *rig) publishArgs(extra map[string]any) map[string]any {
	args := map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": r.key()}
	for k, v := range extra {
		args[k] = v
	}
	return args
}
