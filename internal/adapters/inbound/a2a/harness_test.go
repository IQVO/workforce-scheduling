package a2a_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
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
	agentURL   = "http://workforce-scheduling-a2a.warehouse-systems.svc.cluster.local:8093/"
)

// harness is the real A2A executor over the in-memory twin: the real use cases seed the data the way the REST adapter and the
// consumers would, and the agent reads it through composition.NewReads, as cmd/a2a wires it (minus Postgres).
type harness struct {
	t         *testing.T
	store     *memory.Store
	clock     *memory.FixedClock
	svc       *usecases.Service
	profiles  *usecases.ProfileService
	rules     *usecases.RulesService
	schedules *usecases.ScheduleService
	flex      *usecases.FlexService
	timeOff   *usecases.TimeOffService
	uc        composition.UseCases
	shifts    map[string]string // label -> scheduled shift id
}

func newHarness(t *testing.T) *harness { return newHarnessCfg(t, adherence.DefaultConfig()) }

func newHarnessCfg(t *testing.T, cfg adherence.Config) *harness {
	t.Helper()
	s := memory.NewStore()
	clock := memory.NewFixedClock(t0)
	h := &harness{t: t, store: s, clock: clock, shifts: map[string]string{}}
	h.svc = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clock, Ids: memory.NewSeqIds(), Events: s})
	h.profiles = usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: clock, Events: s})
	h.rules = usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: clock, Events: s})
	closer := &usecases.FlexCloser{Offers: s.FlexOffers(), Events: s}
	h.schedules = usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: availability.NoTimeOff{},
		UoW: s, Clock: clock, Events: s, Coverage: s.Coverage(), Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg), Flex: closer,
	})
	h.flex = usecases.NewFlexService(usecases.FlexDeps{
		Offers: s.FlexOffers(), Roster: s.Roster(), Finder: s.FlexSchedules(), Schedules: h.schedules, Closer: closer, UoW: s, Clock: clock, Ids: memory.NewSeqIds(),
	})
	h.timeOff = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: s.TimeOff(), Roster: s.Roster(), UoW: s, Clock: clock, Ids: memory.NewSeqIds(), Events: s})
	h.uc = composition.UseCases{
		Calendar: h.svc, Profiles: h.profiles, Rules: h.rules, Schedules: h.schedules, TimeOff: h.timeOff, Flex: h.flex,
		Coverage: usecases.NewCoverageService(s.CoverageReader()), Adherence: usecases.NewAdherenceService(s.AdherenceReader()),
	}
	return h
}

func (h *harness) deps() inbounda2a.Deps { return inbounda2a.Deps{Reads: composition.NewReads(h.uc)} }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (h *harness) ref() usecases.ScheduleRef {
	return usecases.ScheduleRef{Site: "WH1", From: periodFrom, To: periodTo}
}

// seed gives WH1 two one-off shifts, the work rules, two associates, an open schedule and a labour plan of two heads for each
// shift (PICK on Monday, PACK on Tuesday).
func (h *harness) seed() *harness {
	h.t.Helper()
	ctx := context.Background()
	for label, day := range map[string]string{"mon": "2026-12-28", "tue": "2026-12-29"} {
		v, err := h.svc.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH1", Code: strings.ToUpper(label), Date: day, Window: usecases.WindowInput{Start: day + "T08:00:00Z", End: day + "T16:00:00Z"}})
		must(h.t, err)
		h.shifts[label] = v.Id
	}
	_, _, err := h.rules.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7})
	must(h.t, err)
	for _, id := range []string{"EMP-1042", "EMP-2001"} {
		_, err = h.profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}})
		must(h.t, err)
	}
	for who, path := range map[string]string{"EMP-1042": "PICK", "EMP-2001": "PACK"} {
		_, err = h.profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: who, Qualification: path, ValidFrom: "2026-01-01"})
		must(h.t, err)
	}
	_, err = h.schedules.OpenSchedule(ctx, h.ref())
	must(h.t, err)
	rec := &usecases.RecordLabourRequirement{Requirements: h.store.Requirements(), Consumed: h.store.ConsumedEvents(), Coverage: h.store.Coverage(), UoW: h.store, Clock: h.clock, Events: h.store}
	for label, path := range map[string]string{"mon": "PICK", "tue": "PACK"} {
		_, err = rec.Execute(ctx, "plan-"+label, coverage.Requirement{
			Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-" + label, Path: shared.QualificationName(path)},
			PlannedHeads: 2, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(h.shifts[label]), Version: 1,
		})
		must(h.t, err)
	}
	return h
}

// roster assigns Monday to EMP-1042 (PICK) and Tuesday to EMP-2001, and publishes: a gap of 1 head on Monday and 1 on Tuesday.
func (h *harness) roster() *harness {
	h.t.Helper()
	ctx := context.Background()
	_, err := h.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: h.ref(), AssociateId: "EMP-1042", ScheduledShiftId: h.shifts["mon"], IntendedPath: "PICK"})
	must(h.t, err)
	_, err = h.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: h.ref(), AssociateId: "EMP-2001", ScheduledShiftId: h.shifts["tue"], IntendedPath: "PACK"})
	must(h.t, err)
	_, err = h.schedules.PublishSchedule(ctx, h.ref())
	must(h.t, err)
	return h
}

// vet opens an offer of one head on Monday's PICK gap and returns its id.
func (h *harness) vet() string {
	h.t.Helper()
	v, err := h.flex.OpenFlexOffer(context.Background(), usecases.OpenFlexOfferCmd{
		Site: "WH1", ScheduledShiftId: h.shifts["mon"], Path: "PICK", Kind: "VET", Heads: 1,
		OpensAt: "2026-12-21T08:00:00Z", ClosesAt: "2026-12-27T08:00:00Z", Reason: "UNDERSTAFFED",
	})
	must(h.t, err)
	return v.Id
}

// away requests time off of EMP-2001 over three days in January and returns its id.
func (h *harness) away() string {
	h.t.Helper()
	v, err := h.timeOff.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{
		Site: "WH1", AssociateId: "EMP-2001", Reason: "ANNUAL_LEAVE", Zone: "UTC", FromDate: "2027-01-05", ToDate: "2027-01-07",
	})
	must(h.t, err)
	return v.Id
}

// ---- the wire: JSON-RPC over HTTP, driven by the SDK's own client ----

type wire struct{ client *a2aclient.Client }

func newWire(t *testing.T, deps inbounda2a.Deps) *wire {
	t.Helper()
	srv := httptest.NewServer(inbounda2a.Handler(inbounda2a.NewExecutor(deps)))
	t.Cleanup(srv.Close)
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: srv.URL + "/", Version: "test"})
	client, err := a2aclient.NewFromCard(context.Background(), card)
	if err != nil {
		t.Fatalf("NewFromCard: %v", err)
	}
	return &wire{client: client}
}

// answer is the TEST-LOCAL copy of the envelope contract: if the adapter's envelope drifts, this suite fails instead of
// silently following it.
type answer struct {
	Skill   string         `json:"skill"`
	Data    map[string]any `json:"data"`
	Problem *struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Status int    `json:"status"`
	} `json:"problem"`
	text  string
	reply *a2a.Message
}

const problemBase = "https://errors.workforce-scheduling.warehouse-systems.dev/"

// send sends one message and returns the raw reply message.
func (w *wire) send(t *testing.T, msg *a2a.Message) *a2a.Message {
	t.Helper()
	resp, err := w.client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	reply, ok := resp.(*a2a.Message)
	if !ok || len(reply.Parts) < 2 {
		t.Fatalf("reply = %T, want a message with a data and a text part", resp)
	}
	return reply
}

func (w *wire) call(t *testing.T, part *a2a.Part) answer {
	t.Helper()
	reply := w.send(t, a2a.NewMessage(a2a.MessageRoleUser, part))
	data, ok := reply.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first reply part is %T, want data", reply.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var out answer
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("reply is not the skill envelope: %v (%s)", err, raw)
	}
	text, _ := reply.Parts[1].Content.(a2a.Text)
	out.text, out.reply = string(text), reply
	return out
}

func (w *wire) skill(t *testing.T, skill string, args map[string]any) answer {
	t.Helper()
	return w.call(t, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
}

func (a answer) wantProblem(t *testing.T, status int, slug string) {
	t.Helper()
	if a.Problem == nil {
		t.Fatalf("expected a %d %s problem, got data: %+v", status, slug, a.Data)
	}
	if a.Problem.Status != status || a.Problem.Type != problemBase+slug {
		t.Fatalf("problem = %+v, want %d %s", a.Problem, status, slug)
	}
}

// section is data[skillKey] as a map, failing the test when it is absent.
func (a answer) section(t *testing.T, key string) map[string]any {
	t.Helper()
	if a.Problem != nil {
		t.Fatalf("unexpected problem: %+v", a.Problem)
	}
	m, ok := a.Data[key].(map[string]any)
	if !ok {
		t.Fatalf("data has no %q object: %+v", key, a.Data)
	}
	return m
}

func list(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	l, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%q is not a list in %+v", key, m)
	}
	return l
}

func text(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}
