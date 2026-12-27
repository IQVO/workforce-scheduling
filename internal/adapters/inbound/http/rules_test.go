package http_test

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const rules600 = `{"max_shift_minutes":600,"min_rest_minutes":660,"max_weekly_minutes":2880,"max_consecutive_days":6,"publish_notice_days":14}`

// rulesBody is a body with every value of rules600 except the ones replaced.
func rulesBody(shift, rest, weekly, days, notice any) string {
	return fmt.Sprintf(`{"max_shift_minutes":%v,"min_rest_minutes":%v,"max_weekly_minutes":%v,"max_consecutive_days":%v,"publish_notice_days":%v}`, shift, rest, weekly, days, notice)
}

func (f *fixture) setRules(site, body string) answer {
	f.t.Helper()
	return f.put("/sites/"+url.PathEscape(site)+"/work-rules", body)
}

func (f *fixture) mustSetRules(site string, shift int) {
	f.t.Helper()
	if a := f.setRules(site, rulesBody(shift, 660, 10080, 6, 14)); a.status != 201 && a.status != 200 {
		f.t.Fatalf("set rules = %d %s", a.status, a.body)
	}
}

func TestDefineChangeAndReadTheWorkRules(t *testing.T) {
	f := newFixture(t)
	a := f.setRules("WH1", rules600)
	if a.status != 201 || a.header.Get("Location") != "/sites/WH1/work-rules" {
		t.Fatalf("define = %d %v %s", a.status, a.header, a.body)
	}
	want := map[string]any{
		"site": "WH1", "max_shift_minutes": 600.0, "min_rest_minutes": 660.0, "max_weekly_minutes": 2880.0, "max_consecutive_days": 6.0,
		"publish_notice_days": 14.0, "regular_shift_minutes": nil, "version": 1.0, "defined_at": "2026-12-20T12:00:00Z", "updated_at": "2026-12-20T12:00:00Z",
	}
	if got := a.json(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %v\nwant   %v", got, want)
	}
	if got := f.get("/sites/WH1/work-rules"); got.status != 200 || !reflect.DeepEqual(got.json(t), want) {
		t.Fatalf("get = %d %s", got.status, got.body)
	}
	f.clock.Advance(3600e9)
	c := f.setRules("WH1", rulesBody(480, 720, 2400, 5, 7))
	if c.status != 200 || c.header.Get("Location") != "" || c.json(t)["version"] != 2.0 || c.json(t)["max_shift_minutes"] != 480.0 ||
		c.json(t)["defined_at"] != "2026-12-20T12:00:00Z" || c.json(t)["updated_at"] != "2026-12-20T13:00:00Z" {
		t.Fatalf("change = %d %v %s", c.status, c.header, c.body)
	}
	if got := f.store.EventNames(); !reflect.DeepEqual(got, []string{"WorkRulePolicyChanged", "WorkRulePolicyChanged"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestListTheWorkRulesInByteOrderAcrossPages(t *testing.T) {
	f := newFixture(t)
	if a := f.get("/work-rules"); a.status != 200 || string(a.body) != "{\"items\":[]}\n" {
		t.Fatalf("empty list = %d %q", a.status, a.body)
	}
	for _, s := range []string{"b1", "A1", "é1", "Z9", "a1"} {
		f.mustSetRules(s, 600)
	}
	var got []string
	cursor := ""
	for range 6 {
		target := "/work-rules?limit=2"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		if a.status != 200 {
			t.Fatalf("page = %d %s", a.status, a.body)
		}
		m := a.json(t)
		for _, it := range m["items"].([]any) {
			got = append(got, it.(map[string]any)["site"].(string))
		}
		next, _ := m["nextCursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if want := []string{"A1", "Z9", "a1", "b1", "é1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paged %v, want %v", got, want)
	}
	if a := f.get("/work-rules?limit=5"); a.json(t)["nextCursor"] != nil {
		t.Fatalf("the last page carries a cursor: %s", a.body)
	}
}

func TestWorkRulesListQueryRefusals(t *testing.T) {
	f := newFixture(t)
	f.mustSetRules("WH1", 600)
	for target, slug := range map[string]string{
		"/work-rules?limit=0": "invalid-list-query", "/work-rules?limit=501": "invalid-list-query", "/work-rules?limit=-1": "invalid-list-query",
		"/work-rules?limit=x": "invalid-query-parameter", "/work-rules?limit=1&limit=2": "invalid-query-parameter",
		"/work-rules?site=WH1": "unknown-query-parameter", "/work-rules?cursor=!!": "invalid-list-query", "/work-rules?cursor=e30": "invalid-list-query",
		"/work-rules?cursor=a&cursor=b": "invalid-query-parameter",
	} {
		if a := f.get(target); a.status != 400 || a.slug(t) != slug {
			t.Errorf("GET %s = %d %s, want 400 %s", target, a.status, a.body, slug)
		}
	}
	if a := f.get("/work-rules?limit=500"); a.status != 200 {
		t.Fatalf("limit 500 = %d", a.status)
	}
}

func TestEveryProblemSlugOfTheWorkRulesRoutes(t *testing.T) {
	f := newFixture(t)
	f.mustSetRules("WH1", 600)
	const put = "/sites/WH1/work-rules"
	cases := []struct {
		name, method, target, body string
		status                     int
		slug                       string
	}{
		{"same values", "PUT", put, rulesBody(600, 660, 10080, 6, 14), 409, "no-change"},
		{"malformed JSON", "PUT", put, `{`, 400, "malformed-request-body"},
		{"empty body", "PUT", put, ``, 400, "malformed-request-body"},
		{"unknown field", "PUT", put, `{"max_shift_minutes":600,"name":"x"}`, 400, "malformed-request-body"},
		{"a value as text", "PUT", put, rulesBody(`"600"`, 660, 2880, 6, 14), 400, "malformed-request-body"},
		{"a value with a fraction", "PUT", put, rulesBody(600.5, 660, 2880, 6, 14), 400, "malformed-request-body"},
		{"the site in the body", "PUT", put, `{"site":"WH1","max_shift_minutes":600}`, 400, "malformed-request-body"},
		{"shift 59", "PUT", put, rulesBody(59, 660, 2880, 6, 14), 422, "invalid-work-rules"},
		{"shift 961", "PUT", put, rulesBody(961, 660, 2880, 6, 14), 422, "invalid-work-rules"},
		{"rest -1", "PUT", put, rulesBody(600, -1, 2880, 6, 14), 422, "invalid-work-rules"},
		{"rest 2881", "PUT", put, rulesBody(600, 2881, 2880, 6, 14), 422, "invalid-work-rules"},
		{"weekly 10081", "PUT", put, rulesBody(600, 660, 10081, 6, 14), 422, "invalid-work-rules"},
		{"days 0", "PUT", put, rulesBody(600, 660, 2880, 0, 14), 422, "invalid-work-rules"},
		{"days 32", "PUT", put, rulesBody(600, 660, 2880, 32, 14), 422, "invalid-work-rules"},
		{"notice -1", "PUT", put, rulesBody(600, 660, 2880, 6, -1), 422, "invalid-work-rules"},
		{"notice 61", "PUT", put, rulesBody(600, 660, 2880, 6, 61), 422, "invalid-work-rules"},
		{"weekly below the shift", "PUT", put, rulesBody(600, 660, 599, 6, 14), 422, "invalid-work-rules"},
		{"null", "PUT", put, `null`, 422, "invalid-work-rules"},
		{"nothing said", "PUT", put, `{}`, 422, "invalid-work-rules"},
		{"get a site without rules", "GET", "/sites/NOPE/work-rules", ``, 404, "work-rules-not-found"},
		{"a site with surrounding blanks", "GET", "/sites/%20WH1/work-rules", ``, 400, "invalid-path-parameter"},
		{"a site with a trailing blank", "PUT", "/sites/WH1%20/work-rules", rules600, 400, "invalid-path-parameter"},
		{"a site of 65 bytes", "GET", "/sites/" + strings.Repeat("a", 65) + "/work-rules", ``, 400, "invalid-path-parameter"},
		{"a site with a control character", "GET", "/sites/a%09b/work-rules", ``, 400, "invalid-path-parameter"},
		{"a site with U+FFFD", "PUT", "/sites/a%EF%BF%BDb/work-rules", rules600, 400, "invalid-path-parameter"},
		{"delete the rules", "DELETE", put, ``, 405, "method-not-allowed"},
		{"post the rules", "POST", put, rules600, 405, "method-not-allowed"},
		{"delete the list", "DELETE", "/work-rules", ``, 405, "method-not-allowed"},
		{"put the list", "PUT", "/work-rules", rules600, 405, "method-not-allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.t = t
			var a answer
			switch tc.method {
			case "GET", "DELETE":
				a = f.do(tc.method, tc.target, tc.body)
			case "PUT":
				a = f.put(tc.target, tc.body)
			default:
				a = f.post(tc.target, tc.body)
			}
			if a.status != tc.status || a.slug(t) != tc.slug {
				t.Fatalf("%s %s = %d %s, want %d %s", tc.method, tc.target, a.status, a.body, tc.status, tc.slug)
			}
		})
	}
	if got := f.store.EventNames(); !reflect.DeepEqual(got, []string{"WorkRulePolicyChanged"}) {
		t.Fatalf("the refusals raised events: %v", got)
	}
	if got := f.get(put).json(t); got["version"] != 1.0 || got["max_shift_minutes"] != 600.0 {
		t.Fatalf("a refusal moved the policy: %v", got)
	}
}

func TestAMethodOfTheWorkRulesPathsNamesTheAllowedOnes(t *testing.T) {
	f := newFixture(t)
	for target, want := range map[string]string{"/sites/WH1/work-rules": "GET, PUT", "/work-rules": "GET"} {
		if a := f.do("DELETE", target, ""); a.status != 405 || a.header.Get("Allow") != want {
			t.Errorf("DELETE %s = %d Allow %q, want %q", target, a.status, a.header.Get("Allow"), want)
		}
	}
}

// The 422 names every offending field, in the order of the fields, and only those.
func TestTheDetailOfInvalidWorkRulesNamesEveryOffendingField(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		body string
		want []string
		not  []string
	}{
		{rulesBody(1, 3000, 1, 0, 99), []string{"max_shift_minutes", "min_rest_minutes", "max_weekly_minutes", "max_consecutive_days", "publish_notice_days"}, []string{"must not be below"}},
		{rulesBody(600, 660, 599, 6, 14), []string{"max_weekly_minutes must not be below max_shift_minutes"}, []string{"min_rest_minutes", "publish_notice_days", "max_consecutive_days"}},
		{rulesBody(600, 660, 599, 6, 99), []string{"max_weekly_minutes must not be below max_shift_minutes", "publish_notice_days"}, []string{"min_rest_minutes"}},
		{`{"min_rest_minutes":660}`, []string{"max_shift_minutes", "max_weekly_minutes", "max_consecutive_days", "publish_notice_days", "is required"}, []string{"min_rest_minutes"}},
	} {
		a := f.setRules("WH1", tc.body)
		detail, _ := a.json(t)["detail"].(string)
		if a.status != 422 || a.slug(t) != "invalid-work-rules" {
			t.Fatalf("%s = %d %s", tc.body, a.status, a.body)
		}
		last := -1
		for _, w := range tc.want {
			i := strings.Index(detail, w)
			if i < 0 || (!strings.Contains(w, " ") && i < last) {
				t.Errorf("%s: detail %q does not name %q in order", tc.body, detail, w)
			}
			if !strings.Contains(w, " ") {
				last = i
			}
		}
		for _, n := range tc.not {
			if strings.Contains(detail, n) {
				t.Errorf("%s: detail %q names %q", tc.body, detail, n)
			}
		}
	}
}

// The values at both ends of every range are accepted, and the weekly cap may equal the longest shift.
func TestTheBoundsOfTheWorkRulesAreAccepted(t *testing.T) {
	f := newFixture(t)
	for i, body := range []string{
		rulesBody(60, 0, 60, 1, 0), rulesBody(960, 2880, 10080, 31, 60), rulesBody(600, 660, 600, 6, 14),
	} {
		if a := f.setRules(fmt.Sprintf("S%d", i), body); a.status != 201 {
			t.Errorf("%s = %d %s", body, a.status, a.body)
		}
	}
}

func TestEveryWorkRulesCommandNeedsAKey(t *testing.T) {
	f := newFixture(t)
	const put = "/sites/WH1/work-rules"
	if a := f.do("PUT", put, rules600); a.status != 400 || a.slug(t) != "idempotency-key-required" {
		t.Fatalf("without a key = %d %s", a.status, a.body)
	}
	if a := f.do("PUT", put, rules600, "Idempotency-Key", "bad	key"); a.status != 400 || a.slug(t) != "idempotency-key-invalid" {
		t.Fatalf("with a bad key = %d %s", a.status, a.body)
	}
}

func TestAWorkRulesCommandIsIdempotent(t *testing.T) {
	f := newFixture(t)
	const put = "/sites/WH1/work-rules"
	first := f.withKey("PUT", put, rules600, "rules-1")
	replay := f.withKey("PUT", put, rules600, "rules-1")
	if first.status != 201 || replay.status != 201 || string(first.body) != string(replay.body) || replay.header.Get("Idempotency-Replayed") != "true" ||
		first.header.Get("Idempotency-Replayed") != "" || replay.header.Get("Location") != "/sites/WH1/work-rules" {
		t.Fatalf("replay: %d %v / %d %v", first.status, first.header, replay.status, replay.header)
	}
	if mismatch := f.withKey("PUT", put, rulesBody(480, 660, 2880, 6, 14), "rules-1"); mismatch.status != 409 || mismatch.slug(t) != "idempotency-key-reused" {
		t.Fatalf("the key with another body = %d %s", mismatch.status, mismatch.body)
	}
	if other := f.withKey("PUT", "/sites/WH2/work-rules", rules600, "rules-1"); other.status != 409 || other.slug(t) != "idempotency-key-reused" {
		t.Fatalf("the key on another site = %d %s", other.status, other.body)
	}
	if got := f.store.EventNames(); len(got) != 1 {
		t.Fatalf("events = %v: a replay must raise nothing", got)
	}
	if v := f.get(put).json(t)["version"]; v != 1.0 {
		t.Fatalf("version = %v, want 1", v)
	}
}

// A refusal that only a later request can change is not stored under the key; one that cannot change is.
func TestTheReplayClassesOfTheWorkRulesRefusals(t *testing.T) {
	f := newFixture(t)
	const put = "/sites/WH1/work-rules"
	// RETRYABLE: no-change, once another request moved the policy.
	f.mustSetRules("WH1", 600)
	same := rulesBody(600, 660, 10080, 6, 14)
	if a := f.withKey("PUT", put, same, "k-same"); a.status != 409 || a.slug(t) != "no-change" {
		t.Fatalf("same values = %d %s", a.status, a.body)
	}
	f.setRules("WH1", rulesBody(480, 660, 10080, 6, 14))
	if a := f.withKey("PUT", put, same, "k-same"); a.status != 200 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry after another change = %d %v %s", a.status, a.header, a.body)
	}
	// FINAL: invalid values are replayed with the same answer.
	bad := rulesBody(961, 660, 10080, 6, 14)
	first := f.withKey("PUT", put, bad, "k-bad")
	if first.status != 422 {
		t.Fatalf("bad = %d %s", first.status, first.body)
	}
	if replay := f.withKey("PUT", put, bad, "k-bad"); replay.header.Get("Idempotency-Replayed") != "true" || string(replay.body) != string(first.body) {
		t.Fatalf("the FINAL 422 is not replayed: %d %v", replay.status, replay.header)
	}
}

// RETRYABLE: a site without a policy is read as a miss, and the same GET works once it is defined.
func TestAMissingPolicyIsAMissUntilItIsDefined(t *testing.T) {
	f := newFixture(t)
	if a := f.get("/sites/WH1/work-rules"); a.status != 404 || a.json(t)["detail"] != "work rules of site WH1 were not found" {
		t.Fatalf("get = %d %s", a.status, a.body)
	}
	f.mustSetRules("WH1", 600)
	if a := f.get("/sites/WH1/work-rules"); a.status != 200 {
		t.Fatalf("get after the definition = %d %s", a.status, a.body)
	}
}

// The edge rules of every other body hold for this one: JSON only, at most 64 KiB, nothing after it.
func TestWorkRulesBodiesPassTheEdgeRules(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		headers []string
		body    string
		status  int
		slug    string
	}{
		"text/plain":      {[]string{"Content-Type", "text/plain"}, rules600, 415, "unsupported-media-type"},
		"no content type": {[]string{"Content-Type", noContentType}, rules600, 415, "unsupported-media-type"},
		"latin-1":         {[]string{"Content-Type", "application/json; charset=latin-1"}, rules600, 415, "unsupported-media-type"},
		"over 64 KiB":     {nil, `{"max_shift_minutes":600,"x":"` + strings.Repeat("a", 70000) + `"}`, 413, "payload-too-large"},
		"trailing data":   {nil, rules600 + ` {}`, 400, "malformed-request-body"},
		"an array":        {nil, `[]`, 400, "malformed-request-body"},
		"a NUL escape":    {nil, `{"max_shift_minutes":600,"x":"a\u0000b"}`, 400, "malformed-request-body"},
	} {
		headers := append([]string{"Idempotency-Key", "edge-" + name}, tc.headers...)
		if a := f.do(http.MethodPut, "/sites/WH1/work-rules", tc.body, headers...); a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s = %d %s, want %d %s", name, a.status, a.body, tc.status, tc.slug)
		}
	}
	if a := f.do(http.MethodPut, "/sites/WH1/work-rules", rules600, "Idempotency-Key", "edge-ok", "Content-Type", "application/json; charset=UTF-8"); a.status != 201 {
		t.Fatalf("a UTF-8 charset = %d %s", a.status, a.body)
	}
	for _, p := range []string{"/sites/a%00b/work-rules"} {
		if a := f.get(p); a.status != 404 || a.slug(t) != "not-found" {
			t.Errorf("GET %s = %d %s, want 404 not-found", p, a.status, a.body)
		}
	}
}

// A site is the same whatever the spelling of its escapes, and two spellings of one letter are two sites.
func TestASiteOfTheWorkRulesIsTheSameWhateverTheSpellingOfItsEscapes(t *testing.T) {
	f := newFixture(t)
	f.mustSetRules("café", 600)
	for _, p := range []string{"/sites/caf%c3%a9/work-rules", "/sites/caf%C3%A9/work-rules", "/sites/café/work-rules"} {
		if a := f.get(p); a.status != 200 || a.json(t)["site"] != "café" {
			t.Errorf("GET %s = %d %s", p, a.status, a.body)
		}
	}
	if a := f.get("/sites/cafe%CC%81/work-rules"); a.status != 404 {
		t.Errorf("the decomposed spelling = %d, want another site", a.status)
	}
	if a := f.setRules("a/b", rules600); a.status != 201 || a.header.Get("Location") != "/sites/a%2Fb/work-rules" {
		t.Errorf("a site with a slash = %d %v", a.status, a.header)
	}
	if a := f.setRules("a b", rules600); a.status != 201 || a.header.Get("Location") != "/sites/a%20b/work-rules" {
		t.Errorf("a site with a space = %d %v", a.status, a.header)
	}
	if a := f.get("/sites/a%2Fb/work-rules"); a.status != 200 || a.json(t)["site"] != "a/b" {
		t.Errorf("GET of the site with a slash = %d %s", a.status, a.body)
	}
}

// --- the policy narrows what the calendar accepts -------------------------------------------------

func TestTheSitePolicyNarrowsWhatTheCalendarAccepts(t *testing.T) {
	f := newFixture(t)
	f.definePattern() // DAY: 06:00-14:00 in Lisbon, 480 minutes
	f.mustSetRules("WH1", 480)
	oneOff := func(code, end string) answer {
		return f.post("/sites/WH1/scheduled-shifts", `{"code":"`+code+`","date":"2026-12-21","start":"2026-12-21T08:00:00Z","end":"`+end+`"}`)
	}
	if a := oneOff("AT", "2026-12-21T16:00:00Z"); a.status != 201 {
		t.Fatalf("a shift of exactly the limit = %d %s", a.status, a.body)
	}
	over := oneOff("OVER", "2026-12-21T16:01:00Z")
	if over.status != 422 || over.slug(t) != "shift-exceeds-site-maximum" || !strings.Contains(over.json(t)["detail"].(string), "480") {
		t.Fatalf("a shift one minute over = %d %s", over.status, over.body)
	}
	f.mustSetRules("WH1", 479)
	if a := f.post("/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-22"}`); a.status != 422 || a.slug(t) != "shift-exceeds-site-maximum" {
		t.Fatalf("a pattern shift over the limit = %d %s", a.status, a.body)
	}
	before := f.get("/sites/WH1/scheduled-shifts").json(t)["items"].([]any)
	if a := f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-27"}`); a.status != 422 || a.slug(t) != "shift-exceeds-site-maximum" {
		t.Fatalf("a range over the limit = %d %s", a.status, a.body)
	}
	if after := f.get("/sites/WH1/scheduled-shifts").json(t)["items"].([]any); len(after) != len(before) {
		t.Fatalf("a refused range left %d shifts behind", len(after)-len(before))
	}
	id := before[0].(map[string]any)["scheduled_shift_id"].(string)
	if a := f.post("/scheduled-shifts/"+id+"/reschedules", `{"start":"2026-12-21T08:00:00Z","end":"2026-12-21T16:01:00Z"}`); a.status != 422 || a.slug(t) != "shift-exceeds-site-maximum" {
		t.Fatalf("a reschedule over the limit = %d %s", a.status, a.body)
	}
	if a := f.post("/scheduled-shifts/"+id+"/reschedules", `{"start":"2026-12-21T08:00:00Z","end":"2026-12-21T15:59:00Z"}`); a.status != 200 {
		t.Fatalf("a reschedule within the limit = %d %s", a.status, a.body)
	}
	if got := f.get("/scheduled-shifts/" + id); got.json(t)["version"] != 2.0 {
		t.Fatalf("shift = %s", got.body)
	}
	// A site with no policy is not narrowed, and the policy of another site is not its own.
	if a := f.post("/sites/WH2/scheduled-shifts", `{"code":"LONG","date":"2026-12-21","start":"2026-12-21T08:00:00Z","end":"2026-12-21T23:00:00Z"}`); a.status != 201 {
		t.Fatalf("a site without a policy = %d %s", a.status, a.body)
	}
}

// A shift refused by the policy is retryable: once the limit is loosened, the same request under the same
// key executes; a pattern is not judged when it is defined.
func TestAShiftRefusedByThePolicyIsRetryableOnceTheLimitMoves(t *testing.T) {
	f := newFixture(t)
	f.mustSetRules("WH1", 60)
	body := `{"code":"X","date":"2026-12-21","start":"2026-12-21T08:00:00Z","end":"2026-12-21T12:00:00Z"}`
	if a := f.withKey("POST", "/sites/WH1/scheduled-shifts", body, "k-long"); a.status != 422 || a.slug(t) != "shift-exceeds-site-maximum" {
		t.Fatalf("first = %d %s", a.status, a.body)
	}
	f.mustSetRules("WH1", 480)
	if a := f.withKey("POST", "/sites/WH1/scheduled-shifts", body, "k-long"); a.status != 201 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry after the limit moved = %d %v %s", a.status, a.header, a.body)
	}
	f.mustSetRules("WH2", 60)
	if a := f.post("/sites/WH2/shift-patterns", dayPattern); a.status != 201 {
		t.Fatalf("a pattern longer than the limit is defined = %d %s", a.status, a.body)
	}
}

// The regular shift is optional: omitted or null is none (answered null), a value is stored and answered, and a body without it
// clears it, as the body is a full replace.
func TestTheRegularShiftIsOptionalAnsweredAndClearedByAReplace(t *testing.T) {
	f := newFixture(t)
	with := func(regular string) string {
		return strings.TrimSuffix(rules600, "}") + `,"regular_shift_minutes":` + regular + "}"
	}
	a := f.setRules("WH1", with("480"))
	if a.status != 201 || a.json(t)["regular_shift_minutes"] != 480.0 {
		t.Fatalf("define with a regular shift = %d %s", a.status, a.body)
	}
	if got := f.get("/sites/WH1/work-rules").json(t); got["regular_shift_minutes"] != 480.0 {
		t.Fatalf("get = %v", got)
	}
	if a := f.setRules("WH1", rules600); a.status != 200 || a.json(t)["regular_shift_minutes"] != nil || a.json(t)["version"] != 2.0 {
		t.Fatalf("a body without it clears it, and that is a change: %d %s", a.status, a.body)
	}
	if a := f.setRules("WH1", with("null")); a.status != 409 || !strings.Contains(string(a.body), "no-change") {
		t.Fatalf("null is none, the same as the stored rules, so nothing changed: %d %s", a.status, a.body)
	}
	if a := f.setRules("WH1", with("600")); a.status != 200 || a.json(t)["regular_shift_minutes"] != 600.0 {
		t.Fatalf("equal to the longest shift is the boundary and is accepted: %d %s", a.status, a.body)
	}
}

func TestARegularShiftThatIsNotOneIsRefusedWithItsFieldNamed(t *testing.T) {
	f := newFixture(t)
	for name, regular := range map[string]string{"zero": "0", "below an hour": "59", "above the longest shift": "601", "negative": "-60", "a string": `"480"`, "a fraction": "480.5"} {
		a := f.setRules("WH1", strings.TrimSuffix(rules600, "}")+`,"regular_shift_minutes":`+regular+"}")
		if a.status != 400 && a.status != 422 {
			t.Errorf("%s: %d %s, want a refusal", name, a.status, a.body)
			continue
		}
		if a.status == 422 && !strings.Contains(string(a.body), "regular_shift_minutes") {
			t.Errorf("%s: the refusal does not name the field: %s", name, a.body)
		}
	}
	if got := f.get("/sites/WH1/work-rules"); got.status != 404 {
		t.Errorf("a refused definition left a policy: %d", got.status)
	}
}
