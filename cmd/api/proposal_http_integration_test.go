//go:build integration

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

// get asks the booted api for a proposal (or anything else by GET) and returns the status, the slug of the problem when the answer
// is one, and the body.
func (b *booted) getProposal(t *testing.T, query string) (int, string, []byte) {
	t.Helper()
	code, hdr, body := b.call("GET", "/sites/WH1/schedule-proposals?"+query, "", "")
	slug := ""
	if code >= 400 {
		slug = strings.TrimPrefix(asMap(t, body)["type"].(string), problemBase)
		if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Errorf("%s: a refusal is %q, want application/problem+json", query, ct)
		}
	}
	return code, slug, body
}

// seedQualified adds n associates based at WH1 who hold PICK, with ids that sort after EMP-1 and EMP-2, straight into the tables:
// the proposal reads them as it reads any profile.
func (b *booted) seedQualified(t *testing.T, from, to int) {
	t.Helper()
	pool := b.outboxPool()
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, version, registered_at, updated_at)
			SELECT 'Z' || lpad(g::text, 6, '0'), 'WH1', 'EMPLOYEE', 2400, 1, now(), now() FROM generate_series(%d, %d) g`, from, to),
		fmt.Sprintf(`INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until)
			SELECT 'Z' || lpad(g::text, 6, '0'), 'PICK', date '2026-01-01', NULL FROM generate_series(%d, %d) g`, from, to),
	} {
		if _, err := pool.Exec(t.Context(), stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
}

func proposed(t *testing.T, body []byte) (ids []string, doc map[string]any) {
	t.Helper()
	doc = asMap(t, body)
	items, _ := doc["proposed"].([]any)
	for _, it := range items {
		ids = append(ids, it.(map[string]any)["associate_id"].(string))
	}
	return ids, doc
}

func unfilledOf(doc map[string]any) []map[string]any {
	var out []map[string]any
	items, _ := doc["unfilled"].([]any)
	for _, it := range items {
		out = append(out, it.(map[string]any))
	}
	return out
}

// proposalProbe is a booted api with two employees who hold PICK, a schedule of day 2 to day 40, shift A (day 10, 08:00 to 16:00)
// planned for five heads and shift B (the same day, 12:00 to 20:00, which overlaps A) for one, the plans having come through the
// consumer.
type proposalProbe struct {
	t      *testing.T
	r      *roster
	pool   *pgxpool.Pool
	window string
}

func (p proposalProbe) body(query string) []byte { return mustBody(p.t, p.r, query) }

// answer: five heads on A and two qualified, so both are proposed and three are missing; B overlaps A, so the assignments the
// proposal itself adds make both of them booked for B. Nothing is stored or announced, and the same question is the same bytes.
func (p proposalProbe) answer() (ids []string) {
	t := p.t
	assignmentsBefore := count(t, p.pool, `SELECT count(*) FROM work_schedule_assignments`)
	outboxBefore := count(t, p.pool, `SELECT count(*) FROM outbox_events`)
	body := p.body(p.window)
	ids = p.check(body)
	if again := p.body(p.window); string(again) != string(body) {
		t.Fatalf("the same question gave two answers:\n%s\n%s", body, again)
	}
	p.storedNothing(assignmentsBefore, outboxBefore)
	// a path nobody planned has no gap
	if only := asMap(t, p.body(p.window+"&path=PACK")); len(unfilledOf(only)) != 0 || len(only["proposed"].([]any)) != 0 {
		t.Fatalf("a path with no gap: %v", only)
	}
	return ids
}

// check reads the answer: who is proposed, and the gaps left with their reasons and the schedule it was read from.
func (p proposalProbe) check(body []byte) []string {
	ids, doc := proposed(p.t, body)
	gaps := unfilledOf(doc)
	if fmt.Sprint(ids) != "[EMP-1 EMP-2]" || doc["truncated"] != false || len(gaps) != 2 {
		p.t.Fatalf("the proposal = %s", body)
	}
	if gaps[0]["scheduled_shift_id"] != p.r.a || gaps[0]["missing"] != 3.0 || gaps[0]["reason"] != "NOT_ENOUGH_QUALIFIED" ||
		gaps[1]["scheduled_shift_id"] != p.r.bb || gaps[1]["missing"] != 1.0 || gaps[1]["reason"] != "ALL_QUALIFIED_BOOKED" {
		p.t.Fatalf("the gaps left = %v", gaps)
	}
	if sched, _ := doc["schedule"].(map[string]any); sched["status"] != "DRAFT" || sched["from"] != day(2) || sched["to"] != day(40) || sched["version"] != 1.0 {
		p.t.Fatalf("the schedule = %v", doc["schedule"])
	}
	return ids
}

// storedNothing: the assignments and the outbox are as they were.
func (p proposalProbe) storedNothing(assignments, outbox int) {
	if n := count(p.t, p.pool, `SELECT count(*) FROM work_schedule_assignments`); n != assignments {
		p.t.Fatalf("a proposal stored %d assignments", n-assignments)
	}
	if n := count(p.t, p.pool, `SELECT count(*) FROM outbox_events`); n != outbox {
		p.t.Fatalf("a proposal raised %d events", n-outbox)
	}
}

// apply: every entry is accepted by the roster's own route, in the order given, and a second question finds nothing to add.
func (p proposalProbe) apply(ids []string) {
	for i, id := range ids {
		p.r.call2(p.t, "POST", p.r.schedulePath+"/assignments", fmt.Sprintf("apply-%d", i), fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q,"intended_path":"PICK"}`, id, p.r.a), 201)
	}
	if left, doc := proposed(p.t, p.body(p.window)); len(left) != 0 || doc["schedule"].(map[string]any)["version"] != 3.0 {
		p.t.Fatalf("after applying: %v %v (the version moves with each assignment)", left, doc["schedule"])
	}
}

// refusals: each, with its status and its slug.
func (p proposalProbe) refusals() {
	t, r := p.t, p.r
	manyPaths := p.window
	for i := 0; i < 21; i++ {
		manyPaths += fmt.Sprintf("&path=P%02d", i)
	}
	span := func(from, to int) string { return fmt.Sprintf("from=%s&to=%s", day(from), day(to)) }
	for _, c := range []struct {
		name, query string
		status      int
		slug        string
	}{
		{"fifteen days", span(10, 24), 422, "proposal-window-too-long"},
		{"sixteen days", span(10, 25), 422, "proposal-window-too-long"},
		{"fourteen days are the most", span(10, 23), 200, ""},
		{"twenty-one paths", manyPaths, 422, "proposal-too-many-paths"},
		{"a window no schedule holds", span(100, 101), 404, "work-schedule-not-found"},
		{"a window that leaves the schedule", span(1, 3), 422, "proposal-window-spans-schedules"},
		{"the end before the start", span(11, 10), 422, "invalid-range"},
		{"a day that is not one", "from=2026-02-30&to=" + day(10), 422, "invalid-local-date"},
		{"no days", "", 422, "invalid-local-date"},
		{"a parameter that is none", p.window + "&limit=3", 400, "unknown-query-parameter"},
		{"a day twice", p.window + "&from=" + day(10), 400, "invalid-query-parameter"},
		{"an empty path", p.window + "&path=", 422, "invalid-qualification-name"},
	} {
		if code, slug, body := r.getProposal(t, c.query); code != c.status || slug != c.slug {
			t.Errorf("%s: %d %q, want %d %q: %s", c.name, code, slug, c.status, c.slug, truncated(body, 200))
		}
	}
	if code, _, body := r.call("GET", "/sites/WH9/schedule-proposals?"+p.window, "", ""); code != 404 || !strings.Contains(string(body), "work-schedule-not-found") {
		t.Errorf("a site that has no schedule: %d %s", code, truncated(body, 200))
	}
	for _, verb := range []string{"POST", "PUT", "DELETE"} {
		if code, _, body := r.call(verb, "/sites/WH1/schedule-proposals?"+p.window, "k-"+verb, ""); code != http.StatusMethodNotAllowed || !strings.Contains(string(body), "method-not-allowed") {
			t.Errorf("%s: %d %s", verb, code, truncated(body, 200))
		}
	}
}

// cut: more qualified associates than a proposal tries (1000) and no more than it reads (5000). The cut keeps the ones with the
// fewest minutes, the answer is the uncut one and nothing says truncated; where every one of them works a shift of the window
// the ones tried are at the floor, which is not nothing, and the proposal says the cut may have changed the answer.
func (p proposalProbe) cut() (wide string) {
	t, r := p.t, p.r
	r.seedQualified(t, 1, 1500)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "free-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.a), 200)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "free-2", fmt.Sprintf(`{"associate_id":"EMP-2","scheduled_shift_id":%q}`, r.a), 200)
	ids, doc := proposed(t, p.body(p.window+"&path=PICK"))
	if fmt.Sprint(ids[:4]) != "[EMP-1 EMP-2 Z000001 Z000002]" || len(ids) != 6 || doc["truncated"] != false {
		t.Fatalf("1502 qualified, every gap filled from the top of the ranking: %v truncated=%v", ids, doc["truncated"])
	}
	if _, err := p.pool.Exec(t.Context(), fmt.Sprintf(`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT 'WH1', date '%s', date '%s', 'Z' || lpad(g::text, 6, '0'), '%s', 'PICK', date '%s', timestamptz '%sT00:00:00Z', timestamptz '%sT05:00:00Z' FROM generate_series(1, 1500) g
		ON CONFLICT DO NOTHING`, day(2), day(40), r.c, day(11), day(11), day(11))); err != nil {
		t.Fatal(err)
	}
	wide = fmt.Sprintf("from=%s&to=%s&path=PICK", day(10), day(11)) // the minutes of the day of C count only when the window holds it
	if _, doc = proposed(t, p.body(wide)); doc["truncated"] != true {
		t.Fatalf("every associate left out works a shift of the window and the ones tried are at the floor: %v", doc["truncated"])
	}
	return wide
}

// tooLarge: more qualified than a proposal reads is a refusal that names the bound, never a cut.
func (p proposalProbe) tooLarge(wide string) {
	p.r.seedQualified(p.t, 1501, 5001)
	code, slug, body := p.r.getProposal(p.t, wide)
	if code != 422 || slug != "proposal-too-large" || !strings.Contains(string(body), "5000") {
		p.t.Fatalf("5003 qualified: %d %q %s", code, slug, truncated(body, 300))
	}
	if code, _, _ := p.r.getProposal(p.t, p.window+"&path=PACK"); code != 200 {
		p.t.Fatalf("a path nobody holds is no cause for a refusal: %d", code)
	}
}

// Every outcome of GET /sites/{site}/schedule-proposals on a booted api over real Postgres and Kafka: the answer to a plan that
// came through the consumer, the gaps it could not fill and why, what it stores (nothing), the proposal applied through the
// roster's own route, each refusal with its status and slug, a cut that does not change the answer, a cut that may, and a site
// with more qualified associates than a proposal reads.
func TestEveryOutcomeOfAScheduleProposalIsAnsweredOnABootedAPI(t *testing.T) {
	kafkatest.EnsureTopic(t, planTopic)
	kafkatest.EnsureTopic(t, planDLQTopic)
	kafkatest.BootstrapGroupCoordinator(t)
	run := fmt.Sprintf("p%d", time.Now().UnixNano())
	group := "proposal-http-" + run
	r := newRoster(t, map[string]string{"LABOUR_PLAN_CONSUMER_GROUP": group})
	for _, id := range []string{"EMP-1", "EMP-2"} {
		r.call2(t, "POST", "/work-profiles/"+id+"/qualifications", "q-"+id, `{"name":"PICK","valid_from":"2026-01-01"}`, 201)
	}
	end := kafkatest.EndOffset(t, planTopic)
	eventually(t, "the consumer to catch up with the topic", 90*time.Second, func() bool { return end == 0 || kafkatest.CommittedOffset(t, group, planTopic) >= end })
	applied := r.counter("applied")
	r.open(t)
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-1", "AM-"+run, r.a, "PICK", 5, 1))
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-2", "BM-"+run, r.bb, "PICK", 1, 1))
	r.waitFor("applied", applied, 2)
	r.waitCoverage(r.a, "PICK", 5, 1)
	r.waitCoverage(r.bb, "PICK", 1, 1)
	p := proposalProbe{t: t, r: r, pool: r.outboxPool(), window: fmt.Sprintf("from=%s&to=%s", day(10), day(10))}

	p.apply(p.answer())
	p.refusals()
	p.tooLarge(p.cut())
}

func mustBody(t *testing.T, r *roster, query string) []byte {
	t.Helper()
	code, slug, body := r.getProposal(t, query)
	if code != 200 {
		t.Fatalf("%s: %d %q %s", query, code, slug, truncated(body, 300))
	}
	return body
}
