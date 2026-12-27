//go:build integration

package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

// flexRoute is one request of the table of the routes of the flex offers and what the booted api answers: the status, the slug of
// the problem (empty when the answer is not one) and, for a success, the media type.
type flexRoute struct {
	name, method, path, key, body string
	headers                       map[string]string
	status                        int
	slug                          string
}

// do sends the request of the table as it is (a content type of the table's own, none of the helper's) and returns the answer.
func (b *booted) doFlexRoute(t *testing.T, rt flexRoute) (http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(rt.method, b.base+rt.path, strings.NewReader(rt.body))
	if err != nil {
		t.Fatalf("%s: %v", rt.name, err)
	}
	if rt.key != "" {
		req.Header.Set("Idempotency-Key", rt.key)
	}
	if rt.body != "" || rt.method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range rt.headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", rt.name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	slug := ""
	if resp.StatusCode >= 400 {
		slug = strings.TrimPrefix(asMap(t, raw)["type"].(string), problemBase)
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Errorf("%s: a refusal is %q, want application/problem+json", rt.name, ct)
		}
	}
	if resp.StatusCode != rt.status || slug != rt.slug {
		t.Errorf("%s: %s %s = %d %q, want %d %q: %s", rt.name, rt.method, rt.path, resp.StatusCode, slug, rt.status, rt.slug, truncated(raw, 200))
	}
	return resp.Header, raw
}

func truncated(raw []byte, n int) string {
	if len(raw) > n {
		return string(raw[:n])
	}
	return string(raw)
}

// The status and the slug of every route of the flex offers on a booted api over real Postgres and Kafka: one success for each
// route, one refusal for each class of problem the routes answer, and the idempotency replay. The plan of the shift comes from the
// producer's own message through the consumer, as in production.
func TestEveryRouteOfTheFlexOffersAnswersItsStatusAndSlugOnABootedAPI(t *testing.T) {
	kafkatest.EnsureTopic(t, planTopic)
	kafkatest.EnsureTopic(t, planDLQTopic)
	kafkatest.BootstrapGroupCoordinator(t)
	run := fmt.Sprintf("h%d", time.Now().UnixNano())
	group := "flex-http-" + run
	r := newRoster(t, map[string]string{"LABOUR_PLAN_CONSUMER_GROUP": group})
	for _, id := range []string{"EMP-1", "EMP-2"} {
		r.call2(t, "POST", "/work-profiles/"+id+"/qualifications", "q-"+id, `{"name":"PICK","valid_from":"2026-01-01"}`, 201)
	}
	end := kafkatest.EndOffset(t, planTopic)
	eventually(t, "the consumer to catch up with the topic", 90*time.Second, func() bool { return end == 0 || kafkatest.CommittedOffset(t, group, planTopic) >= end })
	applied := r.counter("applied")
	r.open(t)
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-1", "AM-"+run, r.a, "PICK", 5, 1))
	r.waitFor("applied", applied, 1)
	r.waitCoverage(r.a, "PICK", 5, 1)
	r.call2(t, "POST", r.schedulePath+"/assignments", "a-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q,"intended_path":"PICK"}`, r.a), 201)
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)
	r.waitCoverage(r.a, "PICK", 4, 3)

	now := time.Now().UTC().Truncate(time.Minute)
	opens, closes := now.Add(-time.Hour).Format(time.RFC3339), now.Add(24*time.Hour).Format(time.RFC3339)
	offer := func(edit ...[2]string) string {
		body := fmt.Sprintf(`{"scheduled_shift_id":%q,"path":"PICK","kind":"VET","heads_offered":2,"opens_at":%q,"closes_at":%q,"reason_code":"UNDERSTAFFED"}`, r.a, opens, closes)
		for _, e := range edit {
			body = strings.Replace(body, e[0], e[1], 1)
		}
		return body
	}
	route := func(name, method, path, key, body string, status int, slug string) flexRoute {
		return flexRoute{name: name, method: method, path: path, key: key, body: body, status: status, slug: slug}
	}

	// --- open: the success, its replay under the key, and the refusals of the key
	hdr, first := r.doFlexRoute(t, route("open", "POST", "/sites/WH1/flex-offers", "k-1", offer(), 201, ""))
	id := asMap(t, first)["id"].(string)
	if loc := hdr.Get("Location"); loc != "/flex-offers/"+id {
		t.Fatalf("Location = %q for %q", loc, id)
	}
	if _, again := r.doFlexRoute(t, route("open, the same key and body replays", "POST", "/sites/WH1/flex-offers", "k-1", offer(), 201, "")); string(again) != string(first) {
		t.Errorf("the replay answered %s, want the stored %s", again, first)
	}
	for _, rt := range []flexRoute{
		route("open, the same key and another body", "POST", "/sites/WH1/flex-offers", "k-1", offer([2]string{`"heads_offered":2`, `"heads_offered":3`}), 409, "idempotency-key-reused"),
		route("the same key on another route", "POST", "/flex-offers/"+id+"/closures", "k-1", "", 409, "idempotency-key-reused"),
		route("open without a key", "POST", "/sites/WH1/flex-offers", "", offer(), 400, "idempotency-key-required"),
		route("open with a key of 300 characters", "POST", "/sites/WH1/flex-offers", strings.Repeat("k", 300), offer(), 400, "idempotency-key-invalid"),
		route("open over an offer that stands", "POST", "/sites/WH1/flex-offers", "k-2", offer(), 409, "flex-offer-exists"),
		// a request that can never be valid is refused as such whatever the state of the key
		route("open with no heads while an offer stands", "POST", "/sites/WH1/flex-offers", "k-3", offer([2]string{`"heads_offered":2`, `"heads_offered":0`}), 422, "invalid-flex-heads"),
		route("open with a hundred and one heads", "POST", "/sites/WH1/flex-offers", "k-4", offer([2]string{`"heads_offered":2`, `"heads_offered":101`}), 422, "invalid-flex-heads"),
		route("open at another site", "POST", "/sites/WH9/flex-offers", "k-5", offer(), 422, "flex-site-mismatch"),
		route("open with a window in seconds", "POST", "/sites/WH1/flex-offers", "k-6", offer([2]string{closes, now.Add(24*time.Hour + time.Second).Format(time.RFC3339)}), 422, "invalid-flex-window"),
		route("open with a window past the start of the shift", "POST", "/sites/WH1/flex-offers", "k-7", offer([2]string{closes, now.AddDate(0, 0, 11).Format(time.RFC3339)}), 422, "flex-window-after-shift"),
		route("open with a kind in lower case", "POST", "/sites/WH1/flex-offers", "k-8", offer([2]string{`"VET"`, `"vet"`}), 422, "invalid-flex-kind"),
		route("open with the reason of the other kind", "POST", "/sites/WH1/flex-offers", "k-9", offer([2]string{`"UNDERSTAFFED"`, `"OVERSTAFFED"`}), 422, "invalid-flex-reason"),
		route("open with a shift id in upper case", "POST", "/sites/WH1/flex-offers", "k-10", offer([2]string{r.a, strings.ToUpper(r.a)}), 422, "invalid-scheduled-shift-id"),
		route("open on a shift that does not exist", "POST", "/sites/WH1/flex-offers", "k-11", offer([2]string{r.a, "0194f3c2-7b1a-7c3e-8a5d-ffffffffffff"}), 404, "not-found"),
		route("open on a shift that no plan names", "POST", "/sites/WH1/flex-offers", "k-12", offer([2]string{r.a, r.bb}), 409, "no-coverage-gap"),
		route("open with a field the body does not have", "POST", "/sites/WH1/flex-offers", "k-13", offer([2]string{`"kind"`, `"wage":10,"kind"`}), 400, "malformed-request-body"),
		route("open with the heads as text", "POST", "/sites/WH1/flex-offers", "k-14", offer([2]string{`"heads_offered":2`, `"heads_offered":"2"`}), 400, "malformed-request-body"),
		route("open with no body", "POST", "/sites/WH1/flex-offers", "k-15", "", 400, "malformed-request-body"),
		route("open with a body of two megabytes", "POST", "/sites/WH1/flex-offers", "k-16", strings.Repeat(" ", 2<<20)+offer(), 413, "payload-too-large"),
		{name: "open as text", method: "POST", path: "/sites/WH1/flex-offers", key: "k-17", body: offer(), headers: map[string]string{"Content-Type": "text/plain"}, status: 415, slug: "unsupported-media-type"},
		route("a verb the route does not have", "PUT", "/sites/WH1/flex-offers", "k-18", offer(), 405, "method-not-allowed"),
		route("a delete of an offer", "DELETE", "/flex-offers/"+id, "", "", 405, "method-not-allowed"),
		route("a read of the acceptances", "GET", "/flex-offers/"+id+"/acceptances", "", "", 405, "method-not-allowed"),
		route("a read of the closures", "GET", "/flex-offers/"+id+"/closures", "", "", 405, "method-not-allowed"),
	} {
		r.doFlexRoute(t, rt)
	}

	// --- reads
	_, one := r.doFlexRoute(t, route("get an offer", "GET", "/flex-offers/"+id, "", "", 200, ""))
	flexHas(t, "the offer", asMap(t, one), map[string]any{"state": "OPEN", "heads_offered": 2.0, "heads_accepted": 0.0, "version": 1.0, "expired": false})
	_, page := r.doFlexRoute(t, route("list the open offers of the shift", "GET", "/flex-offers?state=OPEN&scheduled_shift_id="+r.a+"&limit=1", "", "", 200, ""))
	if items, _ := asMap(t, page)["items"].([]any); len(items) != 1 {
		t.Errorf("the list holds %d items, want 1: %s", len(items), page)
	}
	for _, rt := range []flexRoute{
		route("get an offer that does not exist", "GET", "/flex-offers/0194f3c2-7b1a-7c3e-8a5f-ffffffffffff", "", "", 404, "flex-offer-not-found"),
		route("get an offer by an id in upper case", "GET", "/flex-offers/"+strings.ToUpper(id), "", "", 400, "invalid-path-parameter"),
		route("list with a limit of zero", "GET", "/flex-offers?limit=0", "", "", 400, "invalid-list-query"),
		route("list with a state in lower case", "GET", "/flex-offers?state=open", "", "", 400, "invalid-list-query"),
		route("list with a parameter it does not have", "GET", "/flex-offers?from=2026-01-01", "", "", 400, "unknown-query-parameter"),
		route("list with a cursor that is not one", "GET", "/flex-offers?cursor=garbage", "", "", 400, "invalid-list-query"),
		route("list the offers of another site", "GET", "/flex-offers?site=WH2", "", "", 200, ""),
	} {
		r.doFlexRoute(t, rt)
	}

	// --- accept: the refusals of the roster keep their own slug, the success, the replays, the associate who is on the shift
	taken := `{"associate_id":"EMP-2"}`
	for _, rt := range []flexRoute{
		route("accept as an associate with no profile", "POST", "/flex-offers/"+id+"/acceptances", "ac-1", `{"associate_id":"NOBODY"}`, 422, "no-work-profile"),
		route("accept with no associate", "POST", "/flex-offers/"+id+"/acceptances", "ac-2", `{"associate_id":""}`, 422, "invalid-associate-id"),
		route("accept with a field the body does not have", "POST", "/flex-offers/"+id+"/acceptances", "ac-3", `{"associate_id":"EMP-2","wage":1}`, 400, "malformed-request-body"),
		route("accept without a key", "POST", "/flex-offers/"+id+"/acceptances", "", taken, 400, "idempotency-key-required"),
		route("accept as an associate who is on the shift", "POST", "/flex-offers/"+id+"/acceptances", "ac-4", `{"associate_id":"EMP-1"}`, 409, "already-assigned"),
		route("accept on an offer that does not exist", "POST", "/flex-offers/0194f3c2-7b1a-7c3e-8a5f-ffffffffffff/acceptances", "ac-5", taken, 404, "flex-offer-not-found"),
	} {
		r.doFlexRoute(t, rt)
	}
	_, got := r.doFlexRoute(t, route("accept", "POST", "/flex-offers/"+id+"/acceptances", "ac-6", taken, 201, ""))
	flexHas(t, "the head", asMap(t, got), map[string]any{"heads_accepted": 1.0, "version": 2.0, "replayed": false})
	if _, again := r.doFlexRoute(t, route("accept, the same key replays", "POST", "/flex-offers/"+id+"/acceptances", "ac-6", taken, 201, "")); string(again) != string(got) {
		t.Errorf("the replay under the key answered %s, want the stored %s", again, got)
	}
	_, rep := r.doFlexRoute(t, route("accept again under another key is a replay of the head", "POST", "/flex-offers/"+id+"/acceptances", "ac-7", taken, 200, ""))
	flexHas(t, "the replay", asMap(t, rep), map[string]any{"replayed": true, "heads_accepted": 1.0, "version": 2.0})

	// --- close: the body is not read, a second closing and an acceptance of a closed offer are refused, a replay of a head is not
	_, closed := r.doFlexRoute(t, route("close", "POST", "/flex-offers/"+id+"/closures", "cl-1", "not json at all", 200, ""))
	flexHas(t, "the closed offer", asMap(t, closed), map[string]any{"state": "CLOSED", "close_reason": "WITHDRAWN", "version": 3.0})
	for _, rt := range []flexRoute{
		route("close an offer that is closed", "POST", "/flex-offers/"+id+"/closures", "cl-2", "", 409, "flex-offer-not-open"),
		route("close an offer that does not exist", "POST", "/flex-offers/0194f3c2-7b1a-7c3e-8a5f-ffffffffffff/closures", "cl-3", "", 404, "flex-offer-not-found"),
		route("accept a closed offer as another associate", "POST", "/flex-offers/"+id+"/acceptances", "ac-8", `{"associate_id":"EMP-1"}`, 409, "flex-offer-not-open"),
		route("accept a closed offer as the one who holds a head", "POST", "/flex-offers/"+id+"/acceptances", "ac-9", taken, 200, ""),
	} {
		r.doFlexRoute(t, rt)
	}
	// the key that closed it replays its answer
	if _, again := r.doFlexRoute(t, route("close, the same key replays", "POST", "/flex-offers/"+id+"/closures", "cl-1", "not json at all", 200, "")); string(again) != string(closed) {
		t.Errorf("the replay of the closing answered %s, want the stored %s", again, closed)
	}
}
