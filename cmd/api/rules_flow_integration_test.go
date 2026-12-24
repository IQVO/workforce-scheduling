//go:build integration

package main

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const ruleChangedType = "com.warehouse.wms.workforce-scheduling.work-rule-policy.WorkRulePolicyChanged"

func ruleDoc(shift, notice int) string {
	return fmt.Sprintf(`{"max_shift_minutes":%d,"min_rest_minutes":660,"max_weekly_minutes":2880,"max_consecutive_days":6,"publish_notice_days":%d}`, shift, notice)
}

// A flow through HTTP over real Postgres and Kafka: the policy is defined, replaced and refused as the same
// values; the shift of 480 minutes is accepted at a limit of 480 and refused at 479 (singly, in a range and as
// a declaration); and the topic carries exactly one WorkRulePolicyChanged per effective command, keyed by the
// site, at versions 1, 2, 3 and 4, in order, between the events of the shifts that were accepted.
func TestTheWorkRulesFlowNarrowsTheCalendarAndIsPublishedOnceInOrder(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil)
	pool := b.outboxPool()
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	b.definePattern() // DAY: 06:00-14:00 in Lisbon, Monday to Friday, 480 minutes: raises no event

	set := func(key, doc string, want int) []byte {
		t.Helper()
		code, hdr, body := b.call("PUT", "/sites/WH1/work-rules", key, doc)
		if code != want {
			t.Fatalf("PUT %s = %d %s, want %d", doc, code, body, want)
		}
		if want == 201 && hdr.Get("Location") != "/sites/WH1/work-rules" {
			t.Fatalf("Location = %q", hdr.Get("Location"))
		}
		return body
	}
	post := func(path, key, doc string, want int) []byte {
		t.Helper()
		code, _, body := b.call("POST", path, key, doc)
		if code != want {
			t.Fatalf("POST %s %s = %d %s, want %d", path, doc, code, body, want)
		}
		return body
	}
	if v := asMap(t, set("r-1", ruleDoc(600, 14), 201))["version"]; v != 1.0 {
		t.Fatalf("defined at version %v", v)
	}
	set("r-same", ruleDoc(600, 14), 409) // nothing to change: raises nothing
	if code, hdr, _ := b.call("PUT", "/sites/WH1/work-rules", "r-1", ruleDoc(600, 14)); code != 201 || hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay = %d %v", code, hdr)
	}
	set("r-bad", ruleDoc(961, 14), 422) // refused: raises nothing

	// at the limit: accepted
	if v := asMap(t, set("r-2", ruleDoc(480, 14), 200))["version"]; v != 2.0 {
		t.Fatalf("replaced at version %v", v)
	}
	post("/sites/WH1/scheduled-shifts", "s-at", `{"pattern_code":"DAY","date":"2027-03-01"}`, 201)
	post("/sites/WH1/scheduled-shifts", "s-one-off-at", `{"code":"OFF","date":"2027-03-01","start":"2027-03-01T08:00:00Z","end":"2027-03-01T16:00:00Z"}`, 201)

	// one minute under the need: refused, singly, over a range (whole) and as a declaration
	set("r-3", ruleDoc(479, 14), 200)
	assertRefusedUnderTheTighterLimit(t, b, pool)

	// loosened again: the range goes through whole
	set("r-4", ruleDoc(480, 14), 200)
	post("/sites/WH1/shift-patterns/DAY/schedulings", "s-range-ok", `{"from":"2027-03-02","to":"2027-03-05"}`, 201)

	// the listing and the read
	code, _, listed := b.call("GET", "/work-rules", "", "")
	if items := asMap(t, listed)["items"].([]any); code != 200 || len(items) != 1 || items[0].(map[string]any)["version"] != 4.0 {
		t.Fatalf("list = %d %s", code, listed)
	}
	if code, _, body := b.call("GET", "/sites/NOPE/work-rules", "", ""); code != 404 {
		t.Fatalf("a site without rules = %d %s", code, body)
	}

	// topic: rules v1, v2, [shift, shift], v3, v4, [4 shifts]; 4 + 2 + 4 messages, nothing for the refusals
	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 10, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+10 {
		t.Fatalf("the topic grew by %d messages, want exactly 10", end-mark)
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE '%WorkRulePolicyChanged'`); n != 4 {
		t.Fatalf("%d policy rows in the outbox, want 4", n)
	}
	assertPolicyEvents(t, got)
}

// assertPolicyEvents checks the policy messages among the ones read: versions 1 to 4 in order, the envelope and the
// values of each, and that no event id was published twice.
func assertPolicyEvents(t *testing.T, got []wireEvent) {
	t.Helper()
	var versions []float64
	seen := map[string]bool{}
	var policy []wireEvent
	for i, e := range got {
		if seen[e.ID] {
			t.Errorf("event id %s was published twice", e.ID)
		}
		seen[e.ID] = true
		if e.Type != ruleChangedType {
			continue
		}
		policy = append(policy, e)
		versions = append(versions, e.Data["version"].(float64))
		if !policyEnvelopeOK(e) {
			t.Errorf("message %d = %+v", i, e)
		}
	}
	if fmt.Sprint(versions) != "[1 2 3 4]" {
		t.Fatalf("policy versions on the topic = %v, want [1 2 3 4] in order", versions)
	}
	var shifts []float64
	for _, e := range policy {
		shifts = append(shifts, e.Data["max_shift_minutes"].(float64))
	}
	if fmt.Sprint(shifts) != "[600 480 479 480]" || policy[1].Data["min_rest_minutes"] != 660.0 {
		t.Fatalf("payloads of the policy events = %v", policy)
	}
}

// assertRefusedUnderTheTighterLimit sends the three kinds of request a limit of 479 minutes refuses (a pattern shift, a
// whole range and a one-off declaration) and checks that nothing but the two shifts accepted earlier is stored.
func assertRefusedUnderTheTighterLimit(t *testing.T, b *booted, pool *pgxpool.Pool) {
	t.Helper()
	for _, tc := range []struct{ path, key, doc string }{
		{"/sites/WH1/scheduled-shifts", "s-over", `{"pattern_code":"DAY","date":"2027-03-02"}`},
		{"/sites/WH1/shift-patterns/DAY/schedulings", "s-range", `{"from":"2027-03-02","to":"2027-03-05"}`},
		{"/sites/WH1/scheduled-shifts", "s-one-off-over", `{"code":"OFF2","date":"2027-03-02","start":"2027-03-02T08:00:00Z","end":"2027-03-02T16:00:00Z"}`},
	} {
		code, _, body := b.call("POST", tc.path, tc.key, tc.doc)
		if got := asMap(t, body); code != 422 || got["type"] != "https://errors.workforce-scheduling.warehouse-systems.dev/shift-exceeds-site-maximum" {
			t.Fatalf("POST %s = %d %s, want 422 shift-exceeds-site-maximum", tc.path, code, body)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM scheduled_shifts`); n != 2 {
		t.Fatalf("%d shifts stored, want the 2 accepted at the limit: the refusals, a whole range included, leave nothing; a tighter policy leaves those two alone", n)
	}
}

// policyEnvelopeOK is true when a policy message carries the attributes, key and subject of the contract.
func policyEnvelopeOK(e wireEvent) bool {
	return e.Key == "WH1" && e.Subject == "WH1" && e.Data["site"] == "WH1" && e.SpecVersion == "1.0" && e.Source == "/warehouse/workforce-scheduling" &&
		e.DataSchema == "urn:warehouse:workforce-scheduling:events:WorkRulePolicyChanged:v1" && e.DataContentType == "application/json" &&
		e.Headers["content-type"] == "application/cloudevents+json; charset=UTF-8" && e.Data["occurred_at"] == e.Time
}

// The event row exists if and only if the commit does: a refusal, a no-change and a replayed request, failed
// or succeeded, write no row, and the parallel racers of one first definition write one row per commit.
func TestAPolicyEventIsWrittenIfAndOnlyIfTheCommitHappens(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"}) // nothing publishes: the rows stay as written
	pool := b.outboxPool()
	rows := func() int { return count(t, pool, `SELECT count(*) FROM outbox_events`) }
	put := func(key, doc string) int {
		code, _, _ := b.call("PUT", "/sites/WH1/work-rules", key, doc)
		return code
	}
	if c := put("k-bad", ruleDoc(0, 1)); c != 422 || rows() != 0 {
		t.Fatalf("a refused definition = %d with %d rows", c, rows())
	}
	if c := put("k-bad", ruleDoc(0, 1)); c != 422 || rows() != 0 { // a FINAL refusal replayed
		t.Fatalf("its replay = %d with %d rows", c, rows())
	}
	if c := put("k-1", ruleDoc(600, 14)); c != 201 || rows() != 1 {
		t.Fatalf("the definition = %d with %d rows", c, rows())
	}
	if c := put("k-1", ruleDoc(600, 14)); c != 201 || rows() != 1 { // a replay of a success
		t.Fatalf("its replay = %d with %d rows", c, rows())
	}
	if c := put("k-same", ruleDoc(600, 14)); c != 409 || rows() != 1 {
		t.Fatalf("no change = %d with %d rows", c, rows())
	}
	if c := put("k-2", ruleDoc(480, 14)); c != 200 || rows() != 2 {
		t.Fatalf("the change = %d with %d rows", c, rows())
	}
	if n := count(t, pool, `SELECT count(DISTINCT event_id) FROM outbox_events`); n != 2 {
		t.Fatalf("distinct event ids = %d, want 2", n)
	}
}

// racePuts sends n PUTs of the work rules of site WH1 at once, request i with the key keyOf(i) and the body bodyOf(i), and
// returns the status of each.
func (b *booted) racePuts(n int, keyOf func(i int) string, bodyOf func(i int) string) []int {
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = b.call("PUT", "/sites/WH1/work-rules", keyOf(i), bodyOf(i))
		}()
	}
	wg.Wait()
	return codes
}

func tally(codes []int) map[int]int {
	out := map[int]int{}
	for _, c := range codes {
		out[c]++
	}
	return out
}

const racers = 8

// Parallel first definitions of one site with distinct keys and values: exactly one is 201 and every other ran after it
// as a change (200), never a concurrent update; the rows are as many as the versions and the answers.
func TestParallelFirstDefinitionsOfOneSiteAreOneCreationAndTheRestChanges(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	codes := b.racePuts(racers, func(i int) string { return fmt.Sprintf("race-%d", i) }, func(i int) string { return ruleDoc(60+i, 14) })
	if got := tally(codes); got[http.StatusCreated] != 1 || got[http.StatusOK] != racers-1 {
		t.Fatalf("answers %v, want one 201 and %d 200", got, racers-1)
	}
	var version int
	if err := b.outboxPool().QueryRow(t.Context(), `SELECT version FROM work_rule_policies WHERE site = 'WH1'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if rows := count(t, b.outboxPool(), `SELECT count(*) FROM outbox_events`); rows != racers || version != racers {
		t.Fatalf("outbox rows %d, policy version %d, successful answers %d: one row per commit", rows, version, racers)
	}
}

// With the very same values under distinct keys the others have nothing to change: one 201, the rest 409 no-change, and
// only the creation raises an event.
func TestParallelFirstDefinitionsWithTheSameValuesAreOneCreationAndNoChanges(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	codes := b.racePuts(racers, func(i int) string { return fmt.Sprintf("same-%d", i) }, func(int) string { return ruleDoc(480, 14) })
	if got := tally(codes); got[http.StatusCreated] != 1 || got[http.StatusConflict] != racers-1 {
		t.Fatalf("answers %v, want one 201 and %d 409", got, racers-1)
	}
	if n := count(t, b.outboxPool(), `SELECT count(*) FROM outbox_events`); n != 1 {
		t.Fatalf("outbox rows = %d, want one", n)
	}
	if code, _, body := b.call("PUT", "/sites/WH1/work-rules", "same-again", ruleDoc(480, 14)); code != 409 || asMap(t, body)["type"] !=
		"https://errors.workforce-scheduling.warehouse-systems.dev/no-change" {
		t.Fatalf("the same values again = %d %s, want 409 no-change", code, body)
	}
}

// One key, many copies: one run, the rest replays.
func TestParallelCopiesOfOneWorkRulesRequestAreOneRunAndReplays(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	codes := b.racePuts(racers, func(int) string { return "one-key" }, func(int) string { return ruleDoc(480, 14) })
	if got := tally(codes); got[http.StatusCreated] != racers {
		t.Fatalf("answers %v, want %d 201 (the run or a replay)", got, racers)
	}
	if n := count(t, b.outboxPool(), `SELECT count(*) FROM outbox_events`); n != 1 {
		t.Fatalf("outbox rows = %d, want one", n)
	}
}
