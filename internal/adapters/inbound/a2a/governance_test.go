package a2a_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// spyReads wraps the real reads and records which method each skill called.
type spyReads struct {
	inner inbounda2a.Reads
	mu    sync.Mutex
	calls []string
}

func (s *spyReads) note(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, name)
}

func (s *spyReads) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string(nil), s.calls...)
	sort.Strings(out)
	return out
}

func (s *spyReads) GetSchedule(ctx context.Context, r usecases.ScheduleRef) (views.ScheduleDetailView, error) {
	s.note("GetSchedule")
	return s.inner.GetSchedule(ctx, r)
}

func (s *spyReads) ListCoverage(ctx context.Context, q usecases.CoverageQuery) (views.CoveragePage, error) {
	s.note("ListCoverage")
	return s.inner.ListCoverage(ctx, q)
}

func (s *spyReads) ListAdherence(ctx context.Context, q usecases.AdherenceQuery) (views.AdherencePage, error) {
	s.note("ListAdherence")
	return s.inner.ListAdherence(ctx, q)
}

func (s *spyReads) GetTimeOff(ctx context.Context, id string) (views.TimeOffView, error) {
	s.note("GetTimeOff")
	return s.inner.GetTimeOff(ctx, id)
}

func (s *spyReads) ListTimeOff(ctx context.Context, q usecases.TimeOffQuery) (views.TimeOffPage, error) {
	s.note("ListTimeOff")
	return s.inner.ListTimeOff(ctx, q)
}

func (s *spyReads) GetFlexOffer(ctx context.Context, id string) (views.FlexOfferDetailView, error) {
	s.note("GetFlexOffer")
	return s.inner.GetFlexOffer(ctx, id)
}

func (s *spyReads) ListFlexOffers(ctx context.Context, q usecases.FlexQuery) (views.FlexOfferPage, error) {
	s.note("ListFlexOffers")
	return s.inner.ListFlexOffers(ctx, q)
}

// Every skill goes through the use cases of the reads: the spy sees exactly the read method each one promises, and only
// those, however the skill is called.
func TestEverySkillReadsThroughTheUseCasesAndOnlyThroughThem(t *testing.T) {
	h := newHarness(t).seed().roster()
	offer, away := h.vet(), h.away()
	for name, c := range map[string]struct {
		skill string
		args  map[string]any
		want  []string
	}{
		"roster, gaps and offers": {"coverage_status", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo}, []string{"GetSchedule", "ListCoverage", "ListFlexOffers"}},
		"gaps and offers":         {"coverage_status", map[string]any{"site": "WH1"}, []string{"ListCoverage", "ListFlexOffers"}},
		"one offer":               {"coverage_status", map[string]any{"flexOfferId": offer}, []string{"GetFlexOffer"}},
		"adherence and time off":  {"attendance_status", map[string]any{"site": "WH1"}, []string{"ListAdherence", "ListTimeOff"}},
		"one request":             {"attendance_status", map[string]any{"timeOffId": away}, []string{"GetTimeOff"}},
	} {
		t.Run(name, func(t *testing.T) {
			spy := &spyReads{inner: h.deps().Reads}
			got := newWire(t, inbounda2a.Deps{Reads: spy}).skill(t, c.skill, c.args)
			if got.Problem != nil {
				t.Fatalf("problem: %+v", got.Problem)
			}
			if g := strings.Join(spy.called(), ","); g != strings.Join(c.want, ",") {
				t.Fatalf("read %s, want %s", g, strings.Join(c.want, ","))
			}
		})
	}
}

// No publication, assignment, decision or offer change is reachable: every name a write could go by is an unknown skill, the
// store is untouched and the outbox holds nothing new.
func TestNoWriteOrPublishCapabilityIsReachableThroughTheAgent(t *testing.T) {
	h := newHarness(t).seed().roster()
	offer, away := h.vet(), h.away()
	before := strings.Join(h.store.EventNames(), ",")
	spy := &spyReads{inner: h.deps().Reads}
	w := newWire(t, inbounda2a.Deps{Reads: spy})

	writes := []string{
		"publish_work_schedule", "publish_schedule", "publish", "assign_associate", "unassign_associate", "open_schedule", "approve_time_off",
		"decline_time_off", "cancel_time_off", "request_time_off", "open_flex_offer", "accept_flex_offer", "close_flex_offer", "define_work_rules",
		"register_work_profile", "grant_qualification", "declare_shift", "cancel_shift", "propose_schedule",
	}
	for _, skill := range writes {
		w.skill(t, skill, map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "flexOfferId": offer, "timeOffId": away}).wantProblem(t, 400, "unknown-skill")
	}
	// A write smuggled in as an argument of a read skill is refused as an unknown argument.
	for _, arg := range []string{"publish", "approve", "accept", "close", "assign", "idempotency_key", "initiated_by", "initiatedBy", "action", "state"} {
		w.skill(t, "coverage_status", map[string]any{"site": "WH1", arg: "x"}).wantProblem(t, 400, "invalid-argument")
		w.skill(t, "attendance_status", map[string]any{"site": "WH1", arg: "x"}).wantProblem(t, 400, "invalid-argument")
	}
	if got := spy.called(); len(got) != 0 {
		t.Fatalf("a refused call read %v", got)
	}
	if after := strings.Join(h.store.EventNames(), ","); after != before {
		t.Fatalf("the events of the store changed: %s -> %s", before, after)
	}
	var published int
	for _, name := range h.store.EventNames() {
		if name == "SchedulePublished" {
			published++
		}
	}
	if published != 1 {
		t.Fatalf("%d publications in the store, want the one the seed made", published)
	}
}

// A read raises no event and leaves nothing in the outbox, whether it answers or refuses.
func TestReadingRaisesNoEvent(t *testing.T) {
	h := newHarness(t).seed().roster()
	h.vet()
	away := h.away()
	before := len(h.store.EventNames())
	w := newWire(t, h.deps())
	w.skill(t, "coverage_status", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo})
	w.skill(t, "coverage_status", map[string]any{"site": "WH1", "from": "2027-02-01", "to": "2027-02-07"})
	w.skill(t, "attendance_status", map[string]any{"site": "WH1"})
	w.skill(t, "attendance_status", map[string]any{"timeOffId": away})
	if after := len(h.store.EventNames()); after != before {
		t.Fatalf("%d events after the reads, %d before", after, before)
	}
}

// ---- the answer of a message-only agent: one reply message, the caller's context, no task to track ----

func TestTheReplyIsOneAgentMessageThatCarriesTheCallersContext(t *testing.T) {
	w := newWire(t, newHarness(t).seed().roster().deps())
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": "coverage_status", "arguments": map[string]any{"site": "WH1"}}))
	msg.ContextID = "saga-7"
	reply := w.send(t, msg)
	if reply.Role != a2a.MessageRoleAgent || reply.ContextID != "saga-7" {
		t.Fatalf("reply role %q context %q, want an agent message in the caller's context", reply.Role, reply.ContextID)
	}
	if _, isText := reply.Parts[1].Content.(a2a.Text); !isText {
		t.Fatalf("the second part is %T, want the one-line summary", reply.Parts[1].Content)
	}
}

// The agent keeps no task: there is nothing in flight to fetch or cancel, and asking says so instead of inventing one.
func TestThereIsNoTaskToFetchOrCancel(t *testing.T) {
	w := newWire(t, newHarness(t).seed().deps())
	w.skill(t, "coverage_status", map[string]any{"site": "WH1"})
	if _, err := w.client.GetTask(t.Context(), &a2a.GetTaskRequest{ID: "task-1"}); err == nil {
		t.Fatal("GetTask of a message-only agent found a task")
	}
	if _, err := w.client.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: "task-1"}); err == nil {
		t.Fatal("CancelTask of a message-only agent cancelled a task")
	}
}

// An answer is exactly one of a result and a problem: a failed read is never dressed as a completed one, and a completed one
// carries no problem.
func TestAnAnswerIsEitherAResultOrAProblemNeverBoth(t *testing.T) {
	h := newHarness(t).seed().roster()
	w := newWire(t, h.deps())
	ok := w.skill(t, "coverage_status", map[string]any{"site": "WH1"})
	if ok.Problem != nil || len(ok.Data) == 0 || ok.Skill != "coverage_status" {
		t.Fatalf("a completed read = %+v", ok)
	}
	failed := w.skill(t, "coverage_status", map[string]any{"site": "WH1", "from": "2027-02-01", "to": "2027-02-07"})
	if failed.Problem == nil || len(failed.Data) != 0 {
		t.Fatalf("a failed read = %+v", failed)
	}
	if !strings.Contains(failed.text, "404") {
		t.Fatalf("the summary of a failed read says %q", failed.text)
	}
}

// An unexpected failure is answered as a 500 with nothing of the cause; a transient one is a retryable 503.
func TestAnUnexpectedFailureIsAnswered500WithoutItsCause(t *testing.T) {
	w := newWire(t, inbounda2a.Deps{Reads: failingReads{err: errors.New("pq: password authentication failed for user svc EMP-1042")}})
	got := w.skill(t, "coverage_status", map[string]any{"site": "WH1"})
	got.wantProblem(t, 500, "internal-error")
	if strings.Contains(got.Problem.Detail+got.text, "EMP-1042") || strings.Contains(got.Problem.Detail+got.text, "password") {
		t.Fatalf("the cause leaked: %+v %q", got.Problem, got.text)
	}
	w = newWire(t, inbounda2a.Deps{Reads: failingReads{err: sqlState("40001")}})
	w.skill(t, "attendance_status", map[string]any{"site": "WH1"}).wantProblem(t, 503, "temporarily-unavailable")
}

type sqlState string

func (s sqlState) Error() string    { return "could not serialize access EMP-1042" }
func (s sqlState) SQLState() string { return string(s) }

type failingReads struct{ err error }

func (f failingReads) GetSchedule(context.Context, usecases.ScheduleRef) (views.ScheduleDetailView, error) {
	return views.ScheduleDetailView{}, f.err
}

func (f failingReads) ListCoverage(context.Context, usecases.CoverageQuery) (views.CoveragePage, error) {
	return views.CoveragePage{}, f.err
}

func (f failingReads) ListAdherence(context.Context, usecases.AdherenceQuery) (views.AdherencePage, error) {
	return views.AdherencePage{}, f.err
}

func (f failingReads) GetTimeOff(context.Context, string) (views.TimeOffView, error) {
	return views.TimeOffView{}, f.err
}

func (f failingReads) ListTimeOff(context.Context, usecases.TimeOffQuery) (views.TimeOffPage, error) {
	return views.TimeOffPage{}, f.err
}

func (f failingReads) GetFlexOffer(context.Context, string) (views.FlexOfferDetailView, error) {
	return views.FlexOfferDetailView{}, f.err
}

func (f failingReads) ListFlexOffers(context.Context, usecases.FlexQuery) (views.FlexOfferPage, error) {
	return views.FlexOfferPage{}, f.err
}
