package http_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const proposalsURL = "/sites/WH1/schedule-proposals"

// propose sends the question with no Idempotency-Key at all: the operation takes none.
func (f *fixture) propose(body string) answer {
	f.t.Helper()
	return f.do(http.MethodPost, proposalsURL, body)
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

const mondayBody = `{"from":"2026-12-28","to":"2026-12-29"}`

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
	a := f.propose(mondayBody)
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
	if again := f.propose(mondayBody); string(again.body) != string(a.body) {
		t.Fatalf("the same question, the same bytes:\n%s\n%s", a.body, again.body)
	}
}

func TestTheRosterTakesEveryProposedAssignmentAsItIsAndThenNothingIsLeftToPropose(t *testing.T) {
	f, _ := proposalFixture(t)
	for _, p := range f.propose(mondayBody).json(t)["proposed"].([]any) {
		m := p.(map[string]any)
		if r := f.assign(m["associate_id"].(string), m["scheduled_shift_id"].(string), m["intended_path"].(string)); r.status != 201 {
			t.Fatalf("the roster refuses %v: %d %s", m, r.status, r.body)
		}
	}
	if again := f.propose(mondayBody).json(t); len(again["proposed"].([]any)) != 0 || len(again["unfilled"].([]any)) != 0 {
		t.Fatalf("applied: %v", again)
	}
}

func TestAKeyOnAProposalIsNeitherRequiredNorStored(t *testing.T) {
	f, _ := proposalFixture(t)
	before := len(f.store.Messages())
	a := f.do(http.MethodPost, proposalsURL, mondayBody, "Idempotency-Key", "same")
	b := f.do(http.MethodPost, proposalsURL, `{"from":"2026-12-28","to":"2026-12-28"}`, "Idempotency-Key", "same")
	if a.status != 200 || b.status != 200 || b.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("%d %d: a key is ignored, never a reuse", a.status, b.status)
	}
	if stored := len(f.store.Messages()) - before; stored != 0 {
		t.Fatalf("a proposal wrote %d outbox messages", stored)
	}
}

func TestAnUnfilledGapSaysWhyAndNamesTheRule(t *testing.T) {
	f, shift := proposalFixture(t)
	early := f.oneOff("EARLY", "2026-12-28", "2026-12-28T00:00:00Z", "2026-12-28T05:00:00Z")
	f.mustAssign("EMP-1042", early)
	f.mustAssign("EMP-2001", early)
	body := f.propose(mondayBody).json(t)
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
	for _, x := range f.propose(mondayBody).json(t)["unfilled"].([]any) {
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
	big := `{"from":"2026-12-28","to":"2026-12-29","paths":["` + strings.Repeat("x", 70000) + `"]}`
	manyPaths := `["` + strings.Join(strings.Fields(strings.Repeat("P ", 21)), `","`) + `"]`
	cases := []struct {
		name, body, contentType string
		status                  int
		slug                    string
	}{
		{"not json", `{`, "", 400, "malformed-request-body"},
		{"unknown member", `{"from":"2026-12-28","to":"2026-12-29","extra":1}`, "", 400, "malformed-request-body"},
		{"two documents", mondayBody + mondayBody, "", 400, "malformed-request-body"},
		{"no body", ``, "", 400, "malformed-request-body"},
		{"too large", big, "", 413, "payload-too-large"},
		{"not json media type", mondayBody, "text/plain", 415, "unsupported-media-type"},
		{"no schedule holds it", `{"from":"2027-03-01","to":"2027-03-02"}`, "", 404, "work-schedule-not-found"},
		{"too long", `{"from":"2026-12-21","to":"2027-01-04"}`, "", 422, "proposal-window-too-long"},
		{"leaves the schedule", `{"from":"2027-01-17","to":"2027-01-18"}`, "", 422, "proposal-window-spans-schedules"},
		{"end before start", `{"from":"2026-12-29","to":"2026-12-28"}`, "", 422, "invalid-range"},
		{"not a day", `{"from":"2026-02-30","to":"2026-12-28"}`, "", 422, "invalid-local-date"},
		{"missing day", `{"to":"2026-12-28"}`, "", 422, "invalid-local-date"},
		{"21 paths", `{"from":"2026-12-28","to":"2026-12-29","paths":` + manyPaths + `}`, "", 422, "proposal-too-many-paths"},
		{"an empty path", `{"from":"2026-12-28","to":"2026-12-29","paths":[""]}`, "", 422, "invalid-qualification-name"},
	}
	for _, c := range cases {
		var a answer
		switch {
		case c.contentType != "":
			a = f.do(http.MethodPost, proposalsURL, c.body, "Content-Type", c.contentType)
		case c.body == "":
			a = f.do(http.MethodPost, proposalsURL, "")
		default:
			a = f.propose(c.body)
		}
		if a.status != c.status || a.slug(t) != c.slug {
			t.Errorf("%s: %d %s, want %d %s", c.name, a.status, a.body, c.status, c.slug)
		}
	}
	if a := f.do(http.MethodPost, "/sites/%20WH1/schedule-proposals", mondayBody); a.status != 400 || a.slug(t) != "invalid-path-parameter" {
		t.Errorf("a site that is not canonical: %d %s", a.status, a.body)
	}
	if a := f.get(proposalsURL); a.status != 405 || a.header.Get("Allow") != "POST" {
		t.Errorf("GET: %d %v", a.status, a.header)
	}
}

func TestAProposalOfAPublishedScheduleSaysSoAndItsVersion(t *testing.T) {
	f, shift := proposalFixture(t)
	f.mustAssign("EMP-1042", shift)
	if a := f.publish(); a.status != 200 {
		t.Fatalf("%d %s", a.status, a.body)
	}
	body := f.propose(mondayBody).json(t)
	sched := body["schedule"].(map[string]any)
	if sched["status"] != "PUBLISHED" || fmt.Sprint(sched["version"]) != "3" || len(body["proposed"].([]any)) != 1 {
		t.Fatalf("%v", body)
	}
}
