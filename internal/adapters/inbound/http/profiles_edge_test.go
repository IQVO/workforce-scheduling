package http_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// listProfiles walks the listing from its first page and returns every associate id in the order served.
func (f *fixture) listProfiles(query string, limit int) (ids []string, pages int) {
	f.t.Helper()
	cursor := ""
	for {
		target := fmt.Sprintf("/work-profiles?limit=%d%s", limit, query)
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		if a.status != 200 {
			f.t.Fatalf("list %s = %d %s", target, a.status, a.body)
		}
		m := a.json(f.t)
		for _, it := range m["items"].([]any) {
			ids = append(ids, it.(map[string]any)["associate_id"].(string))
		}
		pages++
		next, _ := m["nextCursor"].(string)
		if next == "" {
			return ids, pages
		}
		cursor = next
	}
}

// The listing walks every profile once, in the byte order of the ids (upper case before lower case, a
// multibyte rune after the ASCII ones), whatever the page size.
func TestTheProfileListingFollowsByteOrderAcrossPages(t *testing.T) {
	f := newFixture(t)
	ids := []string{"a1", "A1", "aa", "b1", "B2", "é1", "Z9", "É2", "日本", "10", "9"}
	for _, id := range ids {
		f.mustRegister(id)
	}
	want := slices.Clone(ids)
	slices.Sort(want)
	for _, limit := range []int{1, 2, 3, 11, 500} {
		got, _ := f.listProfiles("", limit)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("limit %d walked %v, want %v", limit, got, want)
		}
	}
	if _, pages := f.listProfiles("", 4); pages != 3 {
		t.Fatalf("11 profiles at 4 a page = %d pages, want 3", pages)
	}
	if last := f.get("/work-profiles?limit=11"); last.json(t)["nextCursor"] != nil {
		t.Fatalf("a page that ends the listing carries nextCursor: %s", last.body)
	}
	if empty := f.get("/work-profiles?site=NOWHERE"); empty.status != 200 || string(empty.body) != "{\"items\":[]}\n" {
		t.Fatalf("empty list = %d %q", empty.status, empty.body)
	}
	if def := f.get("/work-profiles").json(t)["items"].([]any); len(def) != 11 {
		t.Fatalf("default page = %d", len(def))
	}
}

func TestProfileListFilters(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1")
	f.mustRegister("EMP-2")
	f.post("/work-profiles", `{"associate_id":"AGY-1","home_site":"WH2","employment":"AGENCY","contracted_weekly_minutes":600,"engagement_ends_on":"2027-03-31"}`)
	f.grant("EMP-1", "forklift", "2026-12-10", "2026-12-20")
	f.grant("EMP-1", "pick", "2026-12-01", "")
	f.grant("EMP-2", "Forklift", "2026-12-01", "2027-06-30")
	f.grant("AGY-1", "forklift", "2026-12-20", "")
	list := func(q string) []string { ids, _ := f.listProfiles(q, 10); return ids }
	for q, want := range map[string][]string{
		"": {"AGY-1", "EMP-1", "EMP-2"}, "&site=WH1": {"EMP-1", "EMP-2"}, "&site=WH2": {"AGY-1"}, "&site=wh1": nil,
		"&employment=AGENCY": {"AGY-1"}, "&employment=EMPLOYEE&site=WH2": nil,
		"&qualified_for=forklift&on=2026-12-10":                            {"EMP-1"}, // the first day of the window, inclusive
		"&qualified_for=forklift&on=2026-12-09":                            nil,
		"&qualified_for=forklift&on=2026-12-20":                            {"AGY-1", "EMP-1"}, // the last day of one window, the first of another
		"&qualified_for=forklift&on=2026-12-21":                            {"AGY-1"},
		"&qualified_for=Forklift&on=2026-12-21":                            {"EMP-2"}, // the name is compared exactly
		"&qualified_for=FORKLIFT&on=2026-12-21":                            nil,
		"&qualified_for=pick&on=2099-01-01":                                {"EMP-1"}, // never expires
		"&qualified_for=pick&on=2026-11-30":                                nil,
		"&qualified_for=forklift&on=2026-12-20&site=WH2&employment=AGENCY": {"AGY-1"},
	} {
		if got := list(q); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("filter %q = %v, want %v", q, got, want)
		}
	}
	// a listed row carries every qualification, not only the one that matched
	item := f.get("/work-profiles?qualified_for=pick&on=2026-12-15").json(t)["items"].([]any)[0].(map[string]any)
	var got []string
	for _, q := range item["qualifications"].([]any) {
		got = append(got, q.(map[string]any)["name"].(string))
	}
	if !reflect.DeepEqual(got, []string{"forklift", "pick"}) {
		t.Fatalf("the matched profile lists %v, want all of its qualifications", got)
	}
}

func TestProfileListQueryRefusals(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1")
	for _, tc := range []struct {
		query, slug string
		status      int
	}{
		{"on=2026-12-20", "invalid-list-query", 400},
		{"qualified_for=pick", "invalid-list-query", 400},
		{"qualified_for=pick&on=2026-12-32", "invalid-query-parameter", 400},
		{"qualified_for=pick&on=20-12-2026", "invalid-query-parameter", 400},
		{"qualified_for=pick&on=2026-12-20&on=2026-12-21", "invalid-query-parameter", 400},
		{"qualified_for=%20pick&on=2026-12-20", "invalid-query-parameter", 400},
		{"qualified_for=pick%00&on=2026-12-20", "malformed-request-body", 400},
		{"site=%20WH1", "invalid-query-parameter", 400},
		{"employment=CONTRACTOR", "invalid-list-query", 400},
		{"employment=employee", "invalid-list-query", 400},
		{"limit=0", "invalid-list-query", 400},
		{"limit=501", "invalid-list-query", 400},
		{"limit=-1", "invalid-list-query", 400},
		{"limit=ten", "invalid-query-parameter", 400},
		{"limit=1&limit=2", "invalid-query-parameter", 400},
		{"page=2", "unknown-query-parameter", 400},
		{"name=Ada", "unknown-query-parameter", 400},
		{"qualified_for=" + strings.Repeat("n", 65) + "&on=2026-12-20", "invalid-query-parameter", 400},
		{"site=" + strings.Repeat("S", 65), "invalid-query-parameter", 400},
		{"%zz=1", "invalid-query-parameter", 400},
	} {
		a := f.get("/work-profiles?" + tc.query)
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("GET ?%s = %d %s, want %d %s", tc.query, a.status, a.body, tc.status, tc.slug)
		}
	}
}

// A cursor is the opaque token of the last row of a page: anything else is refused, never read as a
// position.
func TestAProfileCursorThatWasTamperedWithIsRefused(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("A1")
	f.mustRegister("A2")
	f.mustRegister("A3")
	first := f.get("/work-profiles?limit=1")
	cursor := first.json(t)["nextCursor"].(string)
	if page := f.get("/work-profiles?limit=5&cursor=" + url.QueryEscape(cursor)); page.status != 200 || len(page.json(t)["items"].([]any)) != 2 {
		t.Fatalf("the honest cursor = %d %s", page.status, page.body)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, bad := range map[string]string{
		"not base64":          "%%%",
		"base64 of nothing":   "",
		"padded base64":       cursor + "==",
		"not JSON":            enc("A1"),
		"no id":               enc(`{}`),
		"an empty id":         enc(`{"a":""}`),
		"an id with a blank":  enc(`{"a":"A1 "}`),
		"an id of 65 bytes":   enc(`{"a":"` + strings.Repeat("a", 65) + `"}`),
		"a control character": enc(`{"a":"A\u0001"}`),
		"the wrong type":      enc(`{"a":1}`),
		"a shift cursor":      enc(`{"d":"2026-12-21","s":"2026-12-21T06:00:00Z","i":"0194f3c2-7b1a-7c3e-8a5d-000000000001"}`),
	} {
		if name == "base64 of nothing" {
			continue // an empty cursor is no cursor
		}
		a := f.get("/work-profiles?cursor=" + url.QueryEscape(bad))
		if a.status != 400 || a.slug(t) != "invalid-list-query" {
			t.Errorf("%s: cursor %q = %d %s, want 400 invalid-list-query", name, bad, a.status, a.body)
		}
	}
	// a cursor that is a valid token of another id is only a position: it names where the page starts
	if got, _ := f.listProfiles("", 1); !reflect.DeepEqual(got, []string{"A1", "A2", "A3"}) {
		t.Fatalf("walk = %v", got)
	}
}

func TestEveryProfileCommandIsIdempotent(t *testing.T) {
	f := newFixture(t)
	first := f.withKey("POST", "/work-profiles", employee, "reg-1")
	replay := f.withKey("POST", "/work-profiles", employee, "reg-1")
	if first.status != 201 || replay.status != 201 || string(first.body) != string(replay.body) || replay.header.Get("Idempotency-Replayed") != "true" ||
		first.header.Get("Idempotency-Replayed") != "" || replay.header.Get("Location") != "/work-profiles/EMP-1042" {
		t.Fatalf("register replay: %d %v / %d %v", first.status, first.header, replay.status, replay.header)
	}
	if mismatch := f.withKey("POST", "/work-profiles", strings.Replace(employee, "2400", "1200", 1), "reg-1"); mismatch.status != 409 || mismatch.slug(t) != "idempotency-key-reused" {
		t.Fatalf("the key with another body = %d %s", mismatch.status, mismatch.body)
	}
	if other := f.withKey("POST", "/work-profiles/EMP-1042/qualification-revocations", `{"name":"x"}`, "reg-1"); other.status != 409 || other.slug(t) != "idempotency-key-reused" {
		t.Fatalf("the key on another path = %d %s", other.status, other.body)
	}
}

// Every profile command needs a valid Idempotency-Key.
func TestEveryProfileCommandNeedsAKey(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ method, target, body string }{
		{"POST", "/work-profiles", employee}, {"PUT", "/work-profiles/EMP-1042/contract", `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`},
		{"POST", "/work-profiles/EMP-1042/qualifications", `{"name":"pick","valid_from":"2026-12-01"}`}, {"POST", "/work-profiles/EMP-1042/qualification-revocations", `{"name":"pick"}`},
	} {
		if a := f.do(c.method, c.target, c.body); a.status != 400 || a.slug(t) != "idempotency-key-required" {
			t.Errorf("%s %s without a key = %d %s", c.method, c.target, a.status, a.body)
		}
		if a := f.do(c.method, c.target, c.body, "Idempotency-Key", "bad\tkey"); a.status != 400 || a.slug(t) != "idempotency-key-invalid" {
			t.Errorf("%s %s with a bad key = %d %s", c.method, c.target, a.status, a.body)
		}
	}
}

// A replayed command answers the stored answer and does nothing: no second event, no second version.
func TestAReplayedGrantRaisesNothingMore(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	body := `{"name":"forklift","valid_from":"2026-12-01"}`
	first := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", body, "grant-1")
	replay := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", body, "grant-1")
	if first.status != 201 || replay.status != 201 || string(first.body) != string(replay.body) || replay.header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("grant replay: %d / %d %v", first.status, replay.status, replay.header)
	}
	rev := f.withKey("POST", "/work-profiles/EMP-1042/qualification-revocations", `{"name":"forklift"}`, "rev-1")
	again := f.withKey("POST", "/work-profiles/EMP-1042/qualification-revocations", `{"name":"forklift"}`, "rev-1")
	if rev.status != 200 || again.status != 200 || again.header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("revoke replay: %d / %d %v", rev.status, again.status, again.header)
	}
	if got := f.store.EventNames(); !reflect.DeepEqual(got, []string{"QualificationGranted", "QualificationRevoked"}) {
		t.Fatalf("events = %v: a replay must raise nothing", got)
	}
	if v := f.get("/work-profiles/EMP-1042").json(t)["version"]; v != float64(3) {
		t.Fatalf("version = %v, want 3", v)
	}
}

// A refusal that only a later request can change is not stored under the key: once the profile exists, the
// same request under the same key executes. A refusal that cannot change is replayed.
func TestTheReplayClassesOfTheProfileRefusals(t *testing.T) {
	f := newFixture(t)
	grant := `{"name":"pick","valid_from":"2026-12-01"}`
	if a := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", grant, "k-missing"); a.status != 404 || a.slug(t) != "profile-not-found" {
		t.Fatalf("grant before the profile = %d %s", a.status, a.body)
	}
	f.mustRegister("EMP-1042")
	if a := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", grant, "k-missing"); a.status != 201 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry once the profile exists = %d %v %s", a.status, a.header, a.body)
	}
}

func TestARevokeBeforeTheGrantIsRetryable(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	revoke := `{"name":"pack"}`
	if a := f.withKey("POST", "/work-profiles/EMP-1042/qualification-revocations", revoke, "k-held"); a.status != 409 || a.slug(t) != "qualification-not-held" {
		t.Fatalf("revoke before the grant = %d %s", a.status, a.body)
	}
	f.grant("EMP-1042", "pack", "2026-12-01", "")
	if a := f.withKey("POST", "/work-profiles/EMP-1042/qualification-revocations", revoke, "k-held"); a.status != 200 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry once it is held = %d %v %s", a.status, a.header, a.body)
	}
}

// FINAL: profile-exists and a window that has ended are replayed with the same answer.
func TestTheFinalRefusalsOfTheProfileAreReplayed(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	first := f.withKey("POST", "/work-profiles", employee, "k-exists")
	if first.status != 409 || first.slug(t) != "profile-exists" {
		t.Fatalf("register twice = %d %s", first.status, first.body)
	}
	if replay := f.withKey("POST", "/work-profiles", employee, "k-exists"); replay.status != 409 || replay.header.Get("Idempotency-Replayed") != "true" || string(replay.body) != string(first.body) {
		t.Fatalf("the FINAL refusal is not replayed: %d %v", replay.status, replay.header)
	}
	expired := `{"name":"old","valid_from":"2026-01-01","valid_until":"2026-12-19"}`
	if a := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", expired, "k-old"); a.status != 422 {
		t.Fatalf("expired = %d %s", a.status, a.body)
	}
	if replay := f.withKey("POST", "/work-profiles/EMP-1042/qualifications", expired, "k-old"); replay.header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("the FINAL 422 is not replayed: %d %v", replay.status, replay.header)
	}
}

// RETRYABLE: no-change, once another request moved the profile.
func TestNoChangeIsRetryableOnceAnotherRequestMovedTheProfile(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	same := `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`
	if a := f.do("PUT", "/work-profiles/EMP-1042/contract", same, "Idempotency-Key", "k-same"); a.status != 409 || a.slug(t) != "no-change" {
		t.Fatalf("same contract = %d %s", a.status, a.body)
	}
	f.put("/work-profiles/EMP-1042/contract", `{"home_site":"WH9","employment":"EMPLOYEE","contracted_weekly_minutes":1}`)
	if a := f.do("PUT", "/work-profiles/EMP-1042/contract", same, "Idempotency-Key", "k-same"); a.status != 200 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry after another change = %d %v %s", a.status, a.header, a.body)
	}
}

// The identifiers cross the edge the way the calendar's do: percent-escapes decode to one id whatever the
// case of their hex, an escaped slash is a character, a control character is refused in either spelling, and
// the two spellings of an accented id stay two profiles.
func TestAnAssociateIsTheSameWhateverTheSpellingOfItsEscapes(t *testing.T) {
	f := newFixture(t)
	a := f.post("/work-profiles", `{"associate_id":"Café","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`)
	if a.status != 201 || a.header.Get("Location") != "/work-profiles/Caf%C3%A9" {
		t.Fatalf("register = %d %v %s", a.status, a.header, a.body)
	}
	for _, spelling := range []string{"Caf%c3%a9", "Caf%C3%A9", "Caf%c3%A9", "Caf%C3%a9", "Café"} {
		if got := f.get("/work-profiles/" + spelling); got.status != 200 || got.json(t)["associate_id"] != "Café" {
			t.Errorf("spelling %q names another associate: %d %s", spelling, got.status, got.body)
		}
		if got := f.grant("Café", "n"+spelling, "2026-12-01", ""); got.status != 201 {
			t.Errorf("grant %q = %d %s", spelling, got.status, got.body)
		}
	}
}

func TestAnEscapedSlashIsPartOfAnAssociateId(t *testing.T) {
	f := newFixture(t)
	slash := f.register("a/b")
	if slash.status != 201 || slash.header.Get("Location") != "/work-profiles/a%2Fb" {
		t.Fatalf("an id with a slash = %d %v", slash.status, slash.header)
	}
	for _, spelling := range []string{"a%2Fb", "a%2fb"} {
		if got := f.get("/work-profiles/" + spelling); got.status != 200 || got.json(t)["associate_id"] != "a/b" {
			t.Errorf("spelling %q = %d %s", spelling, got.status, got.body)
		}
		if got := f.post("/work-profiles/"+spelling+"/qualification-revocations", `{"name":"nothing"}`); got.status != 409 || got.slug(t) != "qualification-not-held" {
			t.Errorf("revoke on %q = %d %s", spelling, got.status, got.body)
		}
	}
}

func TestAControlCharacterInAnAssociateIdIsRefusedInEitherCaseOfItsEscape(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"a%7Fb", "a%7fb", "a%0Ab", "a%0ab", "a%1f", "a%C2%85", "a%c2%85"} {
		for _, suffix := range []string{"", "/qualifications", "/qualification-revocations", "/contract"} {
			target := "/work-profiles/" + p + suffix
			var got answer
			switch suffix {
			case "":
				got = f.get(target)
			case "/contract":
				got = f.put(target, `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`)
			default:
				got = f.post(target, `{"name":"x","valid_from":"2026-12-01"}`)
			}
			if got.status != 400 || got.slug(t) != "invalid-path-parameter" {
				t.Errorf("%s = %d %s, want 400 invalid-path-parameter", target, got.status, got.body)
			}
		}
	}
}

// Precomposed and decomposed é are two associates and two names, and the largest id and name are accepted.
func TestTheTwoSpellingsOfAnAccentedIdAreTwoAssociates(t *testing.T) {
	f := newFixture(t)
	nfc, nfd := "caf\u00e9", "cafe\u0301"
	f.mustRegister(nfc)
	f.mustRegister(nfd)
	f.grant(nfc, nfc, "2026-12-01", "")
	if got := f.get("/work-profiles/" + url.PathEscape(nfd)); got.status != 200 || len(got.json(t)["qualifications"].([]any)) != 0 {
		t.Fatalf("the decomposed spelling shares the profile of the precomposed one: %s", got.body)
	}
	if g := f.grant(nfc, nfd, "2026-12-01", ""); g.status != 201 || !reflect.DeepEqual(qualificationNames(t, g), []string{nfd, nfc}) && !reflect.DeepEqual(qualificationNames(t, g), []string{nfc, nfd}) {
		t.Fatalf("the two spellings of a name are two qualifications: %d %s", g.status, g.body)
	}
}

func TestTheLargestIdAndNameAreAccepted(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("a", 64)
	f.mustRegister(long)
	if g := f.grant(long, strings.Repeat("é", 32), "2026-12-01", ""); g.status != 201 {
		t.Fatalf("a name of 32 two-byte runes = %d %s", g.status, g.body)
	}
	if got := f.get("/work-profiles/" + long); got.status != 200 {
		t.Fatalf("a 64-byte id = %d %s", got.status, got.body)
	}
}

// A name is a body field, so any character that is not a control character is safe: a slash, a question mark,
// a percent sign, a space inside, quotes.
func TestAQualificationNameWithOddCharactersNeverTravelsInAPath(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	names := []string{"a/b", "what?", "100%", "two words", `say "hi"`, "a&b=c#d", "../x", "emoji 🚜", "Forklift", "forklift", "FORKLIFT"}
	for _, name := range names {
		if g := f.grant("EMP-1042", name, "2026-12-01", ""); g.status != 201 {
			t.Fatalf("grant %q = %d %s", name, g.status, g.body)
		}
	}
	got := qualificationNames(t, f.get("/work-profiles/EMP-1042"))
	want := slices.Clone(names)
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %q, want %q (byte order, three spellings of forklift)", got, want)
	}
	if r := f.revoke("EMP-1042", "a/b"); r.status != 200 || len(qualificationNames(t, r)) != len(names)-1 {
		t.Fatalf("revoke a/b = %d %s", r.status, r.body)
	}
}

// The edge rules of the calendar routes hold for the profile ones: the body must be JSON, at most 64 KiB, with
// no NUL, no duplicate trailing data.
func TestProfileBodiesPassTheEdgeRules(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	grant := "/work-profiles/EMP-1042/qualifications"
	for name, tc := range map[string]struct {
		headers []string
		body    string
		status  int
		slug    string
	}{
		"text/plain":      {[]string{"Content-Type", "text/plain"}, `{"name":"a","valid_from":"2026-12-01"}`, 415, "unsupported-media-type"},
		"no content type": {[]string{"Content-Type", noContentType}, `{"name":"a","valid_from":"2026-12-01"}`, 415, "unsupported-media-type"},
		"latin-1":         {[]string{"Content-Type", "application/json; charset=latin-1"}, `{"name":"a","valid_from":"2026-12-01"}`, 415, "unsupported-media-type"},
		"over 64 KiB":     {nil, `{"name":"` + strings.Repeat("a", 70000) + `","valid_from":"2026-12-01"}`, 413, "payload-too-large"},
		"a NUL escape":    {nil, `{"name":"a\u0000b","valid_from":"2026-12-01"}`, 400, "malformed-request-body"},
		"trailing data":   {nil, `{"name":"a","valid_from":"2026-12-01"} {}`, 400, "malformed-request-body"},
		"an array":        {nil, `[]`, 400, "malformed-request-body"},
		"null":            {nil, `null`, 422, "invalid-qualification-name"},
	} {
		headers := append([]string{"Idempotency-Key", "edge-" + name}, tc.headers...)
		a := f.do(http.MethodPost, grant, tc.body, headers...)
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s = %d %s, want %d %s", name, a.status, a.body, tc.status, tc.slug)
		}
	}
	if a := f.do(http.MethodPost, "/work-profiles/EMP-1042/qualifications", `{"name":"x","valid_from":"2026-12-01"}`, "Idempotency-Key", "edge-ok", "Content-Type", "application/json; charset=UTF-8"); a.status != 201 {
		t.Fatalf("a UTF-8 charset = %d %s", a.status, a.body)
	}
	for _, p := range []string{"/work-profiles/a%00b", "/work-profiles/a%00b/qualifications"} {
		if a := f.get(p); a.status != 404 || a.slug(t) != "not-found" {
			t.Errorf("GET %s = %d %s, want 404 not-found", p, a.status, a.body)
		}
	}
}

// The clock of the request decides what "today" is for a grant, in UTC.
func TestTodayForAGrantIsTheUTCDayOfTheClock(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	f.clock.Set(time.Date(2026, 12, 21, 0, 0, 1, 0, time.UTC))
	if a := f.grant("EMP-1042", "pick", "2026-12-01", "2026-12-20"); a.status != 422 || a.slug(t) != "qualification-expired" {
		t.Fatalf("a window that ended yesterday (UTC) = %d %s", a.status, a.body)
	}
	if a := f.grant("EMP-1042", "pick", "2026-12-01", "2026-12-21"); a.status != 201 {
		t.Fatalf("a window that ends today (UTC) = %d %s", a.status, a.body)
	}
}

// A name is taken as written: a revoke of " pick " must not remove "pick", and a grant of it must not hold "pick".
func TestANameWithSurroundingWhitespaceNamesNothing(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	f.grant("EMP-1042", "pick", "2026-12-01", "")
	for _, name := range []string{" pick", "pick ", " pick ", "\u00a0pick", "pick\u2003"} {
		if r := f.revoke("EMP-1042", name); r.status != 422 || r.slug(t) != "invalid-qualification-name" {
			t.Errorf("revoke %q = %d %s, want 422 invalid-qualification-name", name, r.status, r.body)
		}
		if g := f.grant("EMP-1042", name, "2026-12-01", ""); g.status != 422 || g.slug(t) != "invalid-qualification-name" {
			t.Errorf("grant %q = %d %s, want 422 invalid-qualification-name", name, g.status, g.body)
		}
	}
	if got := qualificationNames(t, f.get("/work-profiles/EMP-1042")); !reflect.DeepEqual(got, []string{"pick"}) {
		t.Fatalf("qualifications = %q, want only pick, untouched", got)
	}
}

// The Location of a registration is a path: a space is %20 (not +), and what it names is the same associate.
func TestTheLocationOfARegistrationEscapesTheIdAsAPath(t *testing.T) {
	f := newFixture(t)
	a := f.register("EMP 1+2")
	if a.status != 201 || a.header.Get("Location") != "/work-profiles/EMP%201+2" {
		t.Fatalf("register = %d %v", a.status, a.header)
	}
	if got := f.get(a.header.Get("Location")); got.status != 200 || got.json(t)["associate_id"] != "EMP 1+2" {
		t.Fatalf("the Location names another associate: %d %s", got.status, got.body)
	}
}

// A lone surrogate in a JSON string is decoded by Go to U+FFFD, a valid character, so the caller's string and
// the stored one would differ with no error. No identifier or certification contains U+FFFD, so the edge
// refuses it, written as an escape or as the character itself, with the slug of the field's other refusals.
func TestAReplacementCharacterIsRefusedInEveryIdentifier(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	keys := 0
	for _, bad := range []string{`a\ud800b`, `a\udfffb`, "a\ufffdb", `a\ufffdb`, `\ud800`, `\ufffd`} {
		for _, tc := range []struct {
			what, method, target, body, slug string
		}{
			{"associate id", "POST", "/work-profiles", `{"associate_id":"` + bad + `","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, "invalid-associate-id"},
			{"site", "POST", "/work-profiles", `{"associate_id":"Z-1","home_site":"` + bad + `","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, "invalid-site-code"},
			{"contract site", "PUT", "/work-profiles/EMP-1042/contract", `{"home_site":"` + bad + `","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, "invalid-site-code"},
			{"granted name", "POST", "/work-profiles/EMP-1042/qualifications", `{"name":"` + bad + `","valid_from":"2026-12-01"}`, "invalid-qualification-name"},
			{"revoked name", "POST", "/work-profiles/EMP-1042/qualification-revocations", `{"name":"` + bad + `"}`, "invalid-qualification-name"},
		} {
			keys++
			a := f.do(tc.method, tc.target, tc.body, "Idempotency-Key", fmt.Sprintf("fffd-%d", keys), "Content-Type", "application/json")
			if a.status != 422 || a.slug(t) != tc.slug {
				t.Errorf("%s %q = %d %s, want 422 %s", tc.what, bad, a.status, a.body, tc.slug)
			}
		}
	}
	if got := f.get("/work-profiles?limit=500").json(t)["items"].([]any); len(got) != 1 {
		t.Fatalf("%d profiles after the refusals, want only EMP-1042", len(got))
	}
	for _, p := range []string{"/work-profiles/a%EF%BF%BDb", "/work-profiles/a%EF%BF%BDb/qualifications"} {
		a := f.get(p)
		if p != "/work-profiles/a%EF%BF%BDb" {
			a = f.post(p, `{"name":"x","valid_from":"2026-12-01"}`)
		}
		if a.status != 400 || a.slug(t) != "invalid-path-parameter" {
			t.Errorf("%s = %d %s, want 400 invalid-path-parameter", p, a.status, a.body)
		}
	}
	for _, q := range []string{"site=a%EF%BF%BDb", "qualified_for=a%EF%BF%BDb&on=2026-12-20"} {
		if a := f.get("/work-profiles?" + q); a.status != 400 || a.slug(t) != "invalid-query-parameter" {
			t.Errorf("?%s = %d %s, want 400 invalid-query-parameter", q, a.status, a.body)
		}
	}
}

// The 404 detail names the profile and never an internal package.
func TestTheDetailOfAMissingProfileNamesNoInternals(t *testing.T) {
	f := newFixture(t)
	for _, a := range []answer{
		f.get("/work-profiles/NOPE"),
		f.post("/work-profiles/NOPE/qualifications", `{"name":"x","valid_from":"2026-12-01"}`),
		f.post("/work-profiles/NOPE/qualification-revocations", `{"name":"x"}`),
		f.put("/work-profiles/NOPE/contract", `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`),
	} {
		if a.status != 404 || a.slug(t) != "profile-not-found" || a.json(t)["detail"] != "work profile NOPE was not found" {
			t.Errorf("answer = %d %s, want 404 profile-not-found with the detail \"work profile NOPE was not found\"", a.status, a.body)
		}
	}
}
