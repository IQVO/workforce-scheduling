package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
)

const proposalsURL = "/sites/WH1/schedule-proposals"

// propose asks the question: a GET with the window and the paths in the query, no body and no Idempotency-Key.
func (f *fixture) propose(query string) answer {
	f.t.Helper()
	return f.get(proposalsURL + "?" + query)
}

// proposalFixture is the roster with the schedule open, the shift of Monday 2026-12-28 (06:00 to 14:00 UTC) planned for two
// heads of PICK, and both associates holding PICK.
func proposalFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := rosterFixture(t)
	f.mustOpen()
	shift := f.scheduleOne("2026-12-28")
	f.plan("WH1", "K-"+shift, shift, "PICK", 2, 1)
	for _, who := range []string{"EMP-1042", "EMP-2001"} {
		if a := f.grant(who, "PICK", "2026-01-01", ""); a.status != 201 {
			t.Fatalf("grant = %d %s", a.status, a.body)
		}
	}
	return f, shift
}

const mondayQuery = "from=2026-12-28&to=2026-12-29"

// wantMembers fails for each member of want that the object does not hold with that value.
func wantMembers(t *testing.T, what string, got map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s is %v, want %v (%v)", what, k, got[k], v, got)
		}
	}
}

func TestAProposalAnswersTheAssignmentsAndTheScheduleItWasReadFrom(t *testing.T) {
	f, shift := proposalFixture(t)
	a := f.propose(mondayQuery)
	if a.status != 200 || a.header.Get("Content-Type") != "application/json" || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("%d %v %s", a.status, a.header, a.body)
	}
	body := a.json(t)
	wantMembers(t, "the proposal", body, map[string]any{"site": "WH1", "from": "2026-12-28", "to": "2026-12-29", "truncated": false})
	wantMembers(t, "the schedule", body["schedule"].(map[string]any), map[string]any{"from": "2026-12-21", "to": "2027-01-17", "status": "DRAFT", "version": float64(1)})
	proposed := body["proposed"].([]any)
	if len(proposed) != 2 || len(body["unfilled"].([]any)) != 0 {
		t.Fatalf("%v", body)
	}
	wantMembers(t, "the first assignment", proposed[0].(map[string]any), map[string]any{
		"associate_id": "EMP-1042", "scheduled_shift_id": shift, "intended_path": "PICK", "shift_date": "2026-12-28",
		"shift_start": "2026-12-28T06:00:00Z", "shift_end": "2026-12-28T14:00:00Z",
	})
	if again := f.propose(mondayQuery); string(again.body) != string(a.body) {
		t.Fatalf("the same question, the same bytes:\n%s\n%s", a.body, again.body)
	}
}

func TestTheRosterTakesEveryProposedAssignmentAsItIsAndThenNothingIsLeftToPropose(t *testing.T) {
	f, _ := proposalFixture(t)
	for _, p := range f.propose(mondayQuery).json(t)["proposed"].([]any) {
		m := p.(map[string]any)
		if r := f.assign(m["associate_id"].(string), m["scheduled_shift_id"].(string), m["intended_path"].(string)); r.status != 201 {
			t.Fatalf("the roster refuses %v: %d %s", m, r.status, r.body)
		}
	}
	if again := f.propose(mondayQuery).json(t); len(again["proposed"].([]any)) != 0 || len(again["unfilled"].([]any)) != 0 {
		t.Fatalf("applied: %v", again)
	}
}

func TestAProposalIsASafeGETThatStoresAndRepeatsNothing(t *testing.T) {
	f, _ := proposalFixture(t)
	before := len(f.store.Messages())
	a := f.do(http.MethodGet, proposalsURL+"?"+mondayQuery, "", "Idempotency-Key", "same")
	b := f.do(http.MethodGet, proposalsURL+"?from=2026-12-28&to=2026-12-28", "", "Idempotency-Key", "same")
	if a.status != 200 || b.status != 200 || b.header.Get("Idempotency-Replayed") != "" || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("%d %d: a key is ignored, never a reuse", a.status, b.status)
	}
	if string(a.body) == string(b.body) {
		t.Fatalf("two different questions, one answer: a key must not make the second a replay of the first")
	}
	if stored := len(f.store.Messages()) - before; stored != 0 {
		t.Fatalf("a proposal wrote %d outbox messages", stored)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if r := f.do(method, proposalsURL, mondayQuery); r.status != 405 || r.header.Get("Allow") != "GET, HEAD" && r.header.Get("Allow") != "GET" {
			t.Errorf("%s: %d %v", method, r.status, r.header)
		}
	}
}

func TestAnUnfilledGapSaysWhyAndNamesTheRule(t *testing.T) {
	f, shift := proposalFixture(t)
	early := f.oneOff("EARLY", "2026-12-28", "2026-12-28T00:00:00Z", "2026-12-28T05:00:00Z")
	f.mustAssign("EMP-1042", early)
	f.mustAssign("EMP-2001", early)
	body := f.propose(mondayQuery).json(t)
	un := body["unfilled"].([]any)
	if len(un) != 1 {
		t.Fatalf("%v", body)
	}
	u := un[0].(map[string]any)
	if u["scheduled_shift_id"] != shift || u["path_id"] != "PICK" || u["missing"] != float64(2) || u["reason"] != "ALL_QUALIFIED_BREAK_A_WORK_RULE" || u["rule"] != "rest-rule-broken" {
		t.Fatalf("%v", u)
	}
	f.plan("WH1", "K2", shift, "PACK", 1, 2)
	var withoutRule map[string]any
	for _, x := range f.propose(mondayQuery).json(t)["unfilled"].([]any) {
		if x.(map[string]any)["path_id"] == "PACK" {
			withoutRule = x.(map[string]any)
		}
	}
	if _, has := withoutRule["rule"]; withoutRule["reason"] != "NO_QUALIFIED_ASSOCIATE" || has {
		t.Fatalf("a reason with no rule has no rule member: %v", withoutRule)
	}
}

func TestEveryRefusalOfAProposalIsItsOwnProblem(t *testing.T) {
	f, _ := proposalFixture(t)
	days := "from=2026-12-28&to=2026-12-29"
	paths := func(n int) string {
		var q []string
		for i := 0; i < n; i++ {
			q = append(q, fmt.Sprintf("path=P%02d", i))
		}
		return days + "&" + strings.Join(q, "&")
	}
	cases := []struct {
		name, query string
		status      int
		slug        string
	}{
		{"no schedule holds it", "from=2027-03-01&to=2027-03-02", 404, "work-schedule-not-found"},
		{"too long", "from=2026-12-21&to=2027-01-04", 422, "proposal-window-too-long"},
		{"leaves the schedule", "from=2027-01-17&to=2027-01-18", 422, "proposal-window-spans-schedules"},
		{"end before start", "from=2026-12-29&to=2026-12-28", 422, "invalid-range"},
		{"not a day", "from=2026-02-30&to=2026-12-28", 422, "invalid-local-date"},
		{"missing day", "to=2026-12-28", 422, "invalid-local-date"},
		{"missing both days", "", 422, "invalid-local-date"},
		{"20 paths are the most", paths(20), 200, ""},
		{"21 paths", paths(21), 422, "proposal-too-many-paths"},
		{"an empty path", days + "&path=", 422, "invalid-qualification-name"},
		{"a path with spaces around it", days + "&path=%20PICK", 422, "invalid-qualification-name"},
		{"a day twice", "from=2026-12-28&from=2026-12-28&to=2026-12-29", 400, "invalid-query-parameter"},
		{"a parameter that is none", days + "&limit=5", 400, "unknown-query-parameter"},
		{"a paths list is not the parameter", days + "&paths=PICK", 400, "unknown-query-parameter"},
	}
	for _, c := range cases {
		a := f.propose(c.query)
		if a.status != c.status || (c.slug != "" && a.slug(t) != c.slug) {
			t.Errorf("%s: %d %s, want %d %s", c.name, a.status, a.body, c.status, c.slug)
		}
	}
	if a := f.get("/sites/%20WH1/schedule-proposals?" + days); a.status != 400 || a.slug(t) != "invalid-path-parameter" {
		t.Errorf("a site that is not canonical: %d %s", a.status, a.body)
	}
}

func TestAProposalOfAPublishedScheduleSaysSoAndItsVersion(t *testing.T) {
	f, shift := proposalFixture(t)
	f.mustAssign("EMP-1042", shift)
	if a := f.publish(); a.status != 200 {
		t.Fatalf("%d %s", a.status, a.body)
	}
	body := f.propose(mondayQuery).json(t)
	sched := body["schedule"].(map[string]any)
	if sched["status"] != "PUBLISHED" || fmt.Sprint(sched["version"]) != "3" || len(body["proposed"].([]any)) != 1 {
		t.Fatalf("%v", body)
	}
}

// withProposals replaces the proposal service of the fixture, with the limits and the strategy a test wants.
func (f *fixture) withProposals(adjust func(*usecases.ProposalDeps)) {
	f.t.Helper()
	s := f.store
	d := usecases.ProposalDeps{
		Snapshot: s, Reader: s.ProposalReader(), Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(),
		Availability: availability.NoTimeOff{}, Strategy: usecases.GreedyStrategy{}, Clock: f.clock,
	}
	adjust(&d)
	f.srv.Proposals = usecases.NewProposalService(d)
}

// `truncated` is on the wire, true when the cut of the candidates may matter and false when it does not: the one signal of a cut.
func TestTruncatedIsOnTheWireWhenTheCutOfTheCandidatesMatters(t *testing.T) {
	f, _ := proposalFixture(t)
	f.withProposals(func(d *usecases.ProposalDeps) { d.Limits.Candidates = 1 })
	body := f.propose(mondayQuery).json(t)
	if body["truncated"] != true || len(body["proposed"].([]any)) != 1 || len(body["unfilled"].([]any)) != 1 {
		t.Fatalf("a gap of two heads, one associate tried and one left out: %v", body)
	}
	f.withProposals(func(d *usecases.ProposalDeps) { d.Limits.Candidates = 2 })
	if body = f.propose(mondayQuery).json(t); body["truncated"] != false || len(body["proposed"].([]any)) != 2 {
		t.Fatalf("nobody was left out: %v", body)
	}
}

func TestMoreQualifiedAssociatesThanAProposalReadsIsATooLargeProblemThatNamesTheLimit(t *testing.T) {
	f, _ := proposalFixture(t)
	f.withProposals(func(d *usecases.ProposalDeps) { d.Limits.Qualified = 1 })
	a := f.propose(mondayQuery)
	if a.status != 422 || a.slug(t) != "proposal-too-large" || !strings.Contains(string(a.body), "the limit is 1 associates") {
		t.Fatalf("%d %s", a.status, a.body)
	}
}

// A request that runs out of time is the same retryable 503 the rest of the service answers; a refusal the proposal was not
// taught is a 500 that tells nothing of the cause; a hang-up stops the computation (nobody reads the answer).
func TestWhatFailsInsideAProposalIsAnsweredAsTheRestOfTheServiceAnswers(t *testing.T) {
	f, _ := proposalFixture(t)
	for name, c := range map[string]struct {
		err    error
		status int
		slug   string
	}{
		"a deadline":    {context.DeadlineExceeded, 503, "temporarily-unavailable"},
		"unclassified":  {fmt.Errorf("%w: schedule.ErrFake", proposal.ErrUnclassifiedRefusal), 500, "internal-error"},
		"anything else": {errors.New("boom"), 500, "internal-error"},
	} {
		f.withProposals(func(d *usecases.ProposalDeps) { d.Strategy = failingStrategy{c.err} })
		a := f.propose(mondayQuery)
		if a.status != c.status || a.slug(t) != c.slug || strings.Contains(string(a.body), "schedule.ErrFake") || strings.Contains(string(a.body), "boom") {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
}

type failingStrategy struct{ err error }

func (s failingStrategy) Propose(context.Context, proposal.Input) (proposal.Output, error) {
	return proposal.Output{}, s.err
}

// The largest answer the bounds allow: 5000 proposed assignments (the cap of a schedule) and 500 unfilled gaps, every field at its
// longest. The description of the operation says "under 2 MB" (1.74 MB when this was measured).
func TestTheLargestProposalIsUnderTheSizeTheDescriptionStates(t *testing.T) {
	v := views.ProposalView{Site: strings.Repeat("S", 64), From: "2026-12-28", To: "2027-01-10", ScheduleFrom: "2026-12-21", ScheduleTo: "2027-01-31", ScheduleStatus: "PUBLISHED", ScheduleVersion: 1 << 40, Truncated: true}
	for i := 0; i < 5000; i++ {
		v.Proposed = append(v.Proposed, views.ProposedView{
			AssociateId: strings.Repeat("A", 64), ScheduledShiftId: "0194f3c2-7b1a-7c3e-8a5d-123456789abc", IntendedPath: strings.Repeat("P", 64),
			ShiftDate: "2026-12-28", ShiftStart: "2026-12-28T06:00:00Z", ShiftEnd: "2026-12-28T14:00:00Z",
		})
	}
	for i := 0; i < 500; i++ {
		v.Unfilled = append(v.Unfilled, views.UnfilledView{ScheduledShiftId: "0194f3c2-7b1a-7c3e-8a5d-123456789abc", PathId: strings.Repeat("P", 64), Missing: 9999, Reason: "ALL_QUALIFIED_BREAK_A_WORK_RULE", Rule: "consecutive-days-exceeded"})
	}
	n := len(inboundhttp.EncodeProposal(v))
	t.Logf("the largest proposal is %d bytes", n)
	if n >= 2*1024*1024 {
		t.Fatalf("%d bytes: the description says under 2 MB", n)
	}
}
