//go:build integration

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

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
	pool := r.outboxPool()
	window := fmt.Sprintf("from=%s&to=%s", day(10), day(10))

	// --- the answer: five heads on A, two qualified, so both are proposed and three are missing; B overlaps A, so the proposal's own
	// assignments make both of them booked for B
	assignmentsBefore := count(t, pool, `SELECT count(*) FROM work_schedule_assignments`)
	outboxBefore := count(t, pool, `SELECT count(*) FROM outbox_events`)
	code, _, body := r.getProposal(t, window)
	ids, doc := proposed(t, body)
	gaps := unfilledOf(doc)
	if code != 200 || fmt.Sprint(ids) != "[EMP-1 EMP-2]" || doc["truncated"] != false || len(gaps) != 2 {
		t.Fatalf("the proposal = %d %s", code, body)
	}
	if gaps[0]["scheduled_shift_id"] != r.a || gaps[0]["missing"] != 3.0 || gaps[0]["reason"] != "NOT_ENOUGH_QUALIFIED" ||
		gaps[1]["scheduled_shift_id"] != r.bb || gaps[1]["missing"] != 1.0 || gaps[1]["reason"] != "ALL_QUALIFIED_BOOKED" {
		t.Fatalf("the gaps left = %v", gaps)
	}
	if sched, _ := doc["schedule"].(map[string]any); sched["status"] != "DRAFT" || sched["from"] != day(2) || sched["to"] != day(40) || sched["version"] != 1.0 {
		t.Fatalf("the schedule = %v", doc["schedule"])
	}
	if got, again := string(body), func() string { _, _, b2 := r.getProposal(t, window); return string(b2) }(); got != again {
		t.Fatalf("the same question gave two answers:\n%s\n%s", got, again)
	}
	// nothing was stored or announced
	if n := count(t, pool, `SELECT count(*) FROM work_schedule_assignments`); n != assignmentsBefore {
		t.Fatalf("a proposal stored %d assignments", n-assignmentsBefore)
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events`); n != outboxBefore {
		t.Fatalf("a proposal raised %d events", n-outboxBefore)
	}
	// a path nobody planned has no gap
	if code, _, body = r.getProposal(t, window+"&path=PACK"); code != 200 || len(unfilledOf(asMap(t, body))) != 0 || strings.Contains(string(body), `"proposed":[{`) {
		t.Fatalf("a path with no gap: %d %s", code, body)
	}

	// --- applying it: every entry is accepted by the roster's own route, in the order given
	for i, id := range ids {
		r.call2(t, "POST", r.schedulePath+"/assignments", fmt.Sprintf("apply-%d", i), fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q,"intended_path":"PICK"}`, id, r.a), 201)
	}
	if ids, doc = proposed(t, mustBody(t, r, window)); len(ids) != 0 || doc["schedule"].(map[string]any)["version"] != 3.0 {
		t.Fatalf("after applying: %v %v (the version moves with each assignment)", ids, doc["schedule"])
	}

	// --- every refusal, with its status and its slug
	long := fmt.Sprintf("from=%s&to=%s", day(10), day(25))
	manyPaths := window
	for i := 0; i < 21; i++ {
		manyPaths += fmt.Sprintf("&path=P%02d", i)
	}
	for _, c := range []struct {
		name, query string
		status      int
		slug        string
	}{
		{"fifteen days", fmt.Sprintf("from=%s&to=%s", day(10), day(24)), 422, "proposal-window-too-long"},
		{"sixteen days", long, 422, "proposal-window-too-long"},
		{"fourteen days are the most", fmt.Sprintf("from=%s&to=%s", day(10), day(23)), 200, ""},
		{"twenty-one paths", manyPaths, 422, "proposal-too-many-paths"},
		{"a window no schedule holds", fmt.Sprintf("from=%s&to=%s", day(100), day(101)), 404, "work-schedule-not-found"},
		{"a window that leaves the schedule", fmt.Sprintf("from=%s&to=%s", day(1), day(3)), 422, "proposal-window-spans-schedules"},
		{"the end before the start", fmt.Sprintf("from=%s&to=%s", day(11), day(10)), 422, "invalid-range"},
		{"a day that is not one", "from=2026-02-30&to=" + day(10), 422, "invalid-local-date"},
		{"no days", "", 422, "invalid-local-date"},
		{"a parameter that is none", window + "&limit=3", 400, "unknown-query-parameter"},
		{"a day twice", window + "&from=" + day(10), 400, "invalid-query-parameter"},
		{"an empty path", window + "&path=", 422, "invalid-qualification-name"},
	} {
		if code, slug, body := r.getProposal(t, c.query); code != c.status || slug != c.slug {
			t.Errorf("%s: %d %q, want %d %q: %s", c.name, code, slug, c.status, c.slug, truncated(body, 200))
		}
	}
	if code, _, body := r.call("GET", "/sites/WH9/schedule-proposals?"+window, "", ""); code != 404 || !strings.Contains(string(body), "work-schedule-not-found") {
		t.Errorf("a site that has no schedule: %d %s", code, truncated(body, 200))
	}
	for _, verb := range []string{"POST", "PUT", "DELETE"} {
		if code, _, body := r.call(verb, "/sites/WH1/schedule-proposals?"+window, "k-"+verb, ""); code != http.StatusMethodNotAllowed || !strings.Contains(string(body), "method-not-allowed") {
			t.Errorf("%s: %d %s", verb, code, truncated(body, 200))
		}
	}

	// --- more qualified associates than a proposal tries (1000) and no more than it reads (5000): the cut keeps the ones with the
	// fewest minutes, the answer is the uncut one, and nothing says truncated
	r.seedQualified(t, 1, 1500)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "free-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.a), 200)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "free-2", fmt.Sprintf(`{"associate_id":"EMP-2","scheduled_shift_id":%q}`, r.a), 200)
	ids, doc = proposed(t, mustBody(t, r, window+"&path=PICK"))
	if fmt.Sprint(ids[:4]) != "[EMP-1 EMP-2 Z000001 Z000002]" || len(ids) != 6 || doc["truncated"] != false {
		t.Fatalf("1502 qualified, every gap filled from the top of the ranking: %v truncated=%v", ids, doc["truncated"])
	}

	// --- the same site where every one of them already works a shift in the window: the ones tried are at the floor, which is not
	// nothing, so the cut may have changed the answer and the proposal says so
	if _, err := pool.Exec(t.Context(), fmt.Sprintf(`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT 'WH1', date '%s', date '%s', 'Z' || lpad(g::text, 6, '0'), '%s', 'PICK', date '%s', timestamptz '%sT00:00:00Z', timestamptz '%sT05:00:00Z' FROM generate_series(1, 1500) g
		ON CONFLICT DO NOTHING`, day(2), day(40), r.c, day(11), day(11), day(11))); err != nil {
		t.Fatal(err)
	}
	wide := fmt.Sprintf("from=%s&to=%s&path=PICK", day(10), day(11)) // the minutes of the day of C count only when the window holds it
	if _, doc = proposed(t, mustBody(t, r, wide)); doc["truncated"] != true {
		t.Fatalf("every associate left out works a shift of the window and the ones tried are at the floor: %v", doc["truncated"])
	}

	// --- more qualified than a proposal reads is a refusal that names the bound, never a cut
	r.seedQualified(t, 1501, 5001)
	code, slug, body := r.getProposal(t, wide)
	if code != 422 || slug != "proposal-too-large" || !strings.Contains(string(body), "5000") {
		t.Fatalf("5003 qualified: %d %q %s", code, slug, truncated(body, 300))
	}
	if code, _, _ := r.getProposal(t, window+"&path=PACK"); code != 200 {
		t.Fatalf("a path nobody holds is no cause for a refusal: %d", code)
	}
}

func mustBody(t *testing.T, r *roster, query string) []byte {
	t.Helper()
	code, slug, body := r.getProposal(t, query)
	if code != 200 {
		t.Fatalf("%s: %d %q %s", query, code, slug, truncated(body, 300))
	}
	return body
}
