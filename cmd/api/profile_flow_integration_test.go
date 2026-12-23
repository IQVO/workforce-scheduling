//go:build integration

package main

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const (
	grantedType = "com.warehouse.wms.workforce-scheduling.associate.QualificationGranted"
	revokedType = "com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked"
	employeeDoc = `{"associate_id":"EMP-1042","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`
)

// listedProfiles lists the associate ids of a page of the profile listing.
func (b *booted) listedProfiles(query string) []string {
	b.t.Helper()
	code, _, body := b.call("GET", "/work-profiles"+query, "", "")
	if code != 200 {
		b.t.Fatalf("GET /work-profiles%s = %d %s", query, code, body)
	}
	var ids []string
	for _, it := range asMap(b.t, body)["items"].([]any) {
		ids = append(ids, it.(map[string]any)["associate_id"].(string))
	}
	return ids
}

// A flow through HTTP over real Postgres and Kafka: register, grant, renew and revoke answer the whole
// profile, the listing by qualification and day follows the windows, and the topic carries exactly one
// CloudEvent per effective command, in order, at the versions 2, 3 and 4, keyed by the associate.
func TestTheQualificationFlowIsPublishedOnceInOrderWithItsEnvelope(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil)
	pool := b.outboxPool()
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	b.runQualificationFlow(map[string]string{"traceparent": traceparent})
	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 3, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+3 {
		t.Fatalf("the topic grew by %d messages, want exactly 3 (nothing for the registration, the contract change, the replay and the refusal)", end-mark)
	}
	assertQualificationEnvelopes(t, got)
	if tp := got[0].Headers["traceparent"]; !strings.HasPrefix(tp, "00-"+traceID+"-") {
		t.Fatalf("traceparent of the first event = %q, want the trace %s of the request", tp, traceID)
	}
}

// runQualificationFlow registers EMP-1042, grants, renews and revokes forklift (versions 2, 3 and 4), changes the
// contract (5), and sends a replay and a refusal, checking each answer and the listing by qualification and day.
func (b *booted) runQualificationFlow(tp map[string]string) {
	b.t.Helper()
	t := b.t
	expect := func(what string, code int, body []byte, wantCode int, wantVersion float64) {
		t.Helper()
		if code != wantCode || (wantVersion != 0 && asMap(t, body)["version"] != wantVersion) {
			t.Fatalf("%s = %d %s, want %d at version %v", what, code, body, wantCode, wantVersion)
		}
	}
	qualified := func(on string, want ...string) {
		t.Helper()
		got := b.listedProfiles("?qualified_for=forklift&on=" + on)
		if len(got) != len(want) || (len(want) == 1 && got[0] != want[0]) {
			t.Fatalf("qualified on %s = %v, want %v", on, got, want)
		}
	}
	code, hdr, body := b.withHeaders("POST", "/work-profiles", "reg-1", employeeDoc, tp)
	expect("register", code, body, 201, 1)
	if hdr.Get("Location") != "/work-profiles/EMP-1042" {
		t.Fatalf("Location = %q", hdr.Get("Location"))
	}
	grant := func(key, until string) (int, []byte) {
		code, _, raw := b.withHeaders("POST", "/work-profiles/EMP-1042/qualifications", key, `{"name":"forklift","valid_from":"2026-12-01"`+until+`}`, tp)
		return code, raw
	}
	code, body = grant("grant-1", `,"valid_until":"2099-01-31"`)
	expect("grant", code, body, 201, 2)
	qualified("2099-01-31", "EMP-1042") // the last day of the window is inside it
	qualified("2099-02-01")
	code, body = grant("renew-1", "")
	expect("renewal", code, body, 200, 3)
	qualified("2099-02-01", "EMP-1042")
	code, _, body = b.withHeaders("POST", "/work-profiles/EMP-1042/qualification-revocations", "revoke-1", `{"name":"forklift"}`, tp)
	expect("revoke", code, body, 200, 4)
	qualified("2099-02-01")
	// a contract change moves the version and raises nothing; a replay and a refusal raise nothing either
	code, _, body = b.call("PUT", "/work-profiles/EMP-1042/contract", "contract-1", `{"home_site":"WH2","employment":"EMPLOYEE","contracted_weekly_minutes":1200}`)
	expect("contract", code, body, 200, 5)
	code, hdr, body = b.call("POST", "/work-profiles/EMP-1042/qualifications", "renew-1", `{"name":"forklift","valid_from":"2026-12-01"}`)
	expect("replay", code, body, 200, 3)
	if hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("not a replay: %v", hdr)
	}
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualification-revocations", "revoke-2", `{"name":"forklift"}`)
	expect("revoke of a name not held", code, body, 409, 0)
}

// assertQualificationEnvelopes checks the three messages of the flow: the attributes of each, then what
// is particular to the grant, the renewal without an end and the revoke.
func assertQualificationEnvelopes(t *testing.T, got []wireEvent) {
	t.Helper()
	wantTypes := []string{grantedType, grantedType, revokedType}
	seen := map[string]bool{}
	for i, e := range got {
		assertEnvelope(t, i, e)
		if e.Type != wantTypes[i] || e.Data["version"] != float64(i+2) {
			t.Errorf("message %d: type %q version %v, want %q version %d", i, e.Type, e.Data["version"], wantTypes[i], i+2)
		}
		if seen[e.ID] {
			t.Errorf("event id %s was published twice", e.ID)
		}
		seen[e.ID] = true
	}
	if got[0].Data["valid_from"] != "2026-12-01" || got[0].Data["valid_until"] != "2099-01-31" {
		t.Errorf("the grant carries window %v..%v", got[0].Data["valid_from"], got[0].Data["valid_until"])
	}
	if _, has := got[1].Data["valid_until"]; has || got[1].Data["valid_from"] != "2026-12-01" {
		t.Errorf("the renewal without an end carries %v", got[1].Data)
	}
	if _, has := got[2].Data["valid_from"]; has {
		t.Errorf("the revoke carries a window: %v", got[2].Data)
	}
}

// assertEnvelope checks what every qualification message shares: the CloudEvents attributes, the key, the
// subject and the associate being one id, the content type and the occurrence time.
func assertEnvelope(t *testing.T, i int, e wireEvent) {
	t.Helper()
	name := e.Type[strings.LastIndex(e.Type, ".")+1:]
	if e.SpecVersion != "1.0" || e.Source != "/warehouse/workforce-scheduling" || e.DataContentType != "application/json" || e.ID == "" || e.Time == "" ||
		e.DataSchema != "urn:warehouse:workforce-scheduling:events:"+name+":v1" {
		t.Errorf("message %d attributes = %+v", i, e)
	}
	if e.Key != "EMP-1042" || e.Subject != "EMP-1042" || e.Data["associate_id"] != "EMP-1042" || e.Data["qualification"] != "forklift" {
		t.Errorf("message %d key %q subject %q data %v: key, subject and associate_id are the associate", i, e.Key, e.Subject, e.Data)
	}
	if e.Headers["content-type"] != "application/cloudevents+json; charset=UTF-8" {
		t.Errorf("message %d content-type = %q", i, e.Headers["content-type"])
	}
	if e.Data["occurred_at"] != e.Time {
		t.Errorf("message %d occurred_at %v is not the envelope time %v", i, e.Data["occurred_at"], e.Time)
	}
}

// An event row exists if and only if its unit of work commits, read from the rows of a database no relay
// publishes from: register, grant, renew and revoke add what they raise, a replay, a refusal and the losers of
// a race add nothing.
func TestAnEventRowExistsIfAndOnlyIfItsUnitOfWorkCommits(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := b.outboxPool()
	rows := func() int { return count(t, pool, `SELECT count(*) FROM outbox_events`) }
	step := func(what string, wantRows, got int, body []byte, wantCode int) {
		t.Helper()
		if got != wantCode || rows() != wantRows {
			t.Fatalf("%s: %d %s, outbox rows %d; want %d and %d rows", what, got, body, rows(), wantCode, wantRows)
		}
	}
	code, _, body := b.call("POST", "/work-profiles", "reg-1", employeeDoc)
	step("register", 0, code, body, 201)
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualifications", "g-1", `{"name":"pick","valid_from":"2026-12-01"}`)
	step("grant", 1, code, body, 201)
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualifications", "g-2", `{"name":"pick","valid_from":"2026-12-01","valid_until":"2099-12-31"}`)
	step("renew", 2, code, body, 200)
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualification-revocations", "r-1", `{"name":"pick"}`)
	step("revoke", 3, code, body, 200)
	code, hdr, body := b.call("POST", "/work-profiles/EMP-1042/qualification-revocations", "r-1", `{"name":"pick"}`)
	step("a replay of the revoke", 3, code, body, 200)
	if hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("not replayed: %v", hdr)
	}
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualification-revocations", "r-2", `{"name":"pick"}`)
	step("a revoke that is refused", 3, code, body, 409)
	code, hdr, body = b.call("POST", "/work-profiles/EMP-1042/qualification-revocations", "r-2", `{"name":"pick"}`)
	step("the same refusal again (RETRYABLE: executed again, not replayed)", 3, code, body, 409)
	if hdr.Get("Idempotency-Replayed") != "" {
		t.Fatalf("a RETRYABLE refusal was replayed: %v", hdr)
	}
	expired := `{"name":"x","valid_from":"2026-01-01","valid_until":"2026-01-02"}`
	code, _, body = b.call("POST", "/work-profiles/EMP-1042/qualifications", "g-3", expired)
	step("a grant that has expired", 3, code, body, 422)
	code, hdr, body = b.call("POST", "/work-profiles/EMP-1042/qualifications", "g-3", expired)
	step("a replay of that FINAL refusal", 3, code, body, 422)
	if hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("the FINAL refusal is not replayed: %v", hdr)
	}
	code, _, body = b.call("PUT", "/work-profiles/EMP-1042/contract", "c-1", `{"home_site":"WH2","employment":"EMPLOYEE","contracted_weekly_minutes":1}`)
	step("a contract change", 3, code, body, 200)
}

// Writers that race on one profile: the losers of a registration are 409 and raise nothing; of the grants of
// one name and one window exactly one is new and the rest are 409 no-change; renewals all commit, one version
// and one event each.
func TestRacingWritersLeaveOneEventPerCommit(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	pool := b.outboxPool()
	race := func(n int, do func(i int) (int, []byte)) (codes []int) {
		codes = make([]int, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i], _ = do(i)
			}()
		}
		close(start)
		wg.Wait()
		return codes
	}
	tally := func(codes []int) map[int]int {
		out := map[int]int{}
		for _, c := range codes {
			out[c]++
		}
		return out
	}
	regs := race(8, func(i int) (int, []byte) {
		c, _, body := b.call("POST", "/work-profiles", fmt.Sprintf("race-reg-%d", i), employeeDoc)
		return c, body
	})
	if got := tally(regs); got[201] != 1 || got[409] != 7 {
		t.Fatalf("racing registrations = %v, want one 201 and seven 409", got)
	}
	same := race(8, func(i int) (int, []byte) {
		c, _, body := b.call("POST", "/work-profiles/EMP-1042/qualifications", fmt.Sprintf("race-same-%d", i), `{"name":"pick","valid_from":"2026-12-01"}`)
		return c, body
	})
	if got := tally(same); got[201] != 1 || got[409] != 7 {
		t.Fatalf("racing grants of one window = %v, want one 201 and seven 409", got)
	}
	if n := count(t, pool, `SELECT count(*) FROM outbox_events`); n != 1 {
		t.Fatalf("outbox rows = %d after the losers, want the winner's one", n)
	}
	renew := race(6, func(i int) (int, []byte) {
		c, _, body := b.call("POST", "/work-profiles/EMP-1042/qualifications", fmt.Sprintf("race-renew-%d", i), fmt.Sprintf(`{"name":"pick","valid_from":"2026-12-01","valid_until":"2099-12-%02d"}`, i+1))
		return c, body
	})
	if got := tally(renew); got[200] != 6 {
		t.Fatalf("racing renewals = %v, want six 200", got)
	}
	var versions, events int
	if err := pool.QueryRow(t.Context(), `SELECT version FROM work_profiles WHERE associate_id = 'EMP-1042'`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	events = count(t, pool, `SELECT count(*) FROM outbox_events`)
	if versions != 8 || events != 7 {
		t.Fatalf("version %d with %d events, want 8 and 7: one version and one event per committed command", versions, events)
	}
	if n := count(t, pool, `SELECT count(DISTINCT event_id) FROM outbox_events`); n != 7 {
		t.Fatalf("%d distinct event ids among 7 rows", n)
	}
	// the profile reads back with the window of the last committed renewal
	if code, _, body := b.call("GET", "/work-profiles/EMP-1042", "", ""); code != http.StatusOK || asMap(t, body)["version"] != float64(8) {
		t.Fatalf("get = %d %s", code, body)
	}
}
