package http_test

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const employee = `{"associate_id":"EMP-1042","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`

func (f *fixture) register(id string) answer {
	f.t.Helper()
	return f.post("/work-profiles", fmt.Sprintf(`{"associate_id":%q,"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`, id))
}

func (f *fixture) mustRegister(id string) {
	f.t.Helper()
	if a := f.register(id); a.status != 201 {
		f.t.Fatalf("register %q = %d %s", id, a.status, a.body)
	}
}

// grantURL is the qualifications resource of an associate, the id escaped as a path segment.
func grantURL(id string) string { return "/work-profiles/" + url.PathEscape(id) + "/qualifications" }

func (f *fixture) grant(id, name, from, until string) answer {
	f.t.Helper()
	body := fmt.Sprintf(`{"name":%q,"valid_from":%q`, name, from)
	if until != "" {
		body += fmt.Sprintf(`,"valid_until":%q`, until)
	}
	return f.post(grantURL(id), body+"}")
}

func (f *fixture) revoke(id, name string) answer {
	f.t.Helper()
	return f.post("/work-profiles/"+url.PathEscape(id)+"/qualification-revocations", fmt.Sprintf(`{"name":%q}`, name))
}

func qualificationNames(t *testing.T, a answer) []string {
	t.Helper()
	var out []string
	for _, q := range a.json(t)["qualifications"].([]any) {
		out = append(out, q.(map[string]any)["name"].(string))
	}
	return out
}

func TestRegisterAndReadAProfile(t *testing.T) {
	f := newFixture(t)
	a := f.post("/work-profiles", employee)
	if a.status != 201 || a.header.Get("Location") != "/work-profiles/EMP-1042" {
		t.Fatalf("register = %d %v %s", a.status, a.header, a.body)
	}
	assertRegisteredBody(t, a)
	if got := f.get("/work-profiles/EMP-1042"); got.status != 200 || string(got.body) != string(a.body) {
		t.Fatalf("get = %d %s, want the registered body %s", got.status, got.body, a.body)
	}
	if names := f.store.EventNames(); len(names) != 0 {
		t.Fatalf("registering raised %v", names)
	}
}

func TestRegisterAnAgencyWorker(t *testing.T) {
	f := newFixture(t)
	agency := f.post("/work-profiles", `{"associate_id":"AGY-77","home_site":"WH2","employment":"AGENCY","contracted_weekly_minutes":0,"engagement_ends_on":"2027-03-31"}`)
	if agency.status != 201 || agency.json(t)["engagement_ends_on"] != "2027-03-31" || agency.json(t)["contracted_weekly_minutes"] != float64(0) {
		t.Fatalf("agency = %d %s", agency.status, agency.body)
	}
}

func assertRegisteredBody(t *testing.T, a answer) {
	t.Helper()
	m := a.json(t)
	if m["associate_id"] != "EMP-1042" || m["home_site"] != "WH1" || m["employment"] != "EMPLOYEE" || m["contracted_weekly_minutes"] != float64(2400) ||
		m["version"] != float64(1) || m["registered_at"] != "2026-12-20T12:00:00Z" || m["updated_at"] != "2026-12-20T12:00:00Z" {
		t.Fatalf("profile body = %v", m)
	}
	if q, ok := m["qualifications"].([]any); !ok || len(q) != 0 {
		t.Fatalf("qualifications = %#v, want an empty list and not null", m["qualifications"])
	}
	if _, has := m["engagement_ends_on"]; has {
		t.Fatalf("an employee carries engagement_ends_on: %s", a.body)
	}
}

func TestChangeTheContract(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	f.clock.Set(t0.Add(time.Hour))
	a := f.put("/work-profiles/EMP-1042/contract", `{"home_site":"WH2","employment":"AGENCY","contracted_weekly_minutes":1200,"engagement_ends_on":"2027-06-30"}`)
	m := a.json(t)
	if a.status != 200 || m["home_site"] != "WH2" || m["employment"] != "AGENCY" || m["engagement_ends_on"] != "2027-06-30" || m["version"] != float64(2) ||
		m["registered_at"] != "2026-12-20T12:00:00Z" || m["updated_at"] != "2026-12-20T13:00:00Z" {
		t.Fatalf("change = %d %s", a.status, a.body)
	}
	if again := f.put("/work-profiles/EMP-1042/contract", `{"home_site":"WH2","employment":"AGENCY","contracted_weekly_minutes":1200,"engagement_ends_on":"2027-06-30"}`); again.status != 409 || again.slug(t) != "no-change" {
		t.Fatalf("the same contract = %d %s", again.status, again.body)
	}
	back := f.put("/work-profiles/EMP-1042/contract", `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`)
	if back.status != 200 || back.json(t)["version"] != float64(3) {
		t.Fatalf("back to an employee = %d %s", back.status, back.body)
	}
	if _, has := back.json(t)["engagement_ends_on"]; has {
		t.Fatalf("an employee carries engagement_ends_on: %s", back.body)
	}
	if names := f.store.EventNames(); len(names) != 0 {
		t.Fatalf("a contract change raised %v", names)
	}
}

// Grant, renew and revoke answer the whole profile, raise one event each and nothing for a refusal.
func TestGrantRenewAndRevokeAQualification(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	g := f.grant("EMP-1042", "forklift", "2026-12-01", "2027-11-30")
	if g.status != 201 || g.header.Get("Location") != "/work-profiles/EMP-1042" || g.json(t)["version"] != float64(2) {
		t.Fatalf("grant = %d %v %s", g.status, g.header, g.body)
	}
	q := g.json(t)["qualifications"].([]any)[0].(map[string]any)
	if q["name"] != "forklift" || q["valid_from"] != "2026-12-01" || q["valid_until"] != "2027-11-30" {
		t.Fatalf("qualification = %v", q)
	}
	renewAndRevoke(t, f)
}

func renewAndRevoke(t *testing.T, f *fixture) {
	t.Helper()
	r := f.grant("EMP-1042", "forklift", "2026-12-01", "2028-11-30")
	if r.status != 200 || r.header.Get("Location") != "" || r.json(t)["version"] != float64(3) {
		t.Fatalf("renewal = %d %v %s", r.status, r.header, r.body)
	}
	if same := f.grant("EMP-1042", "forklift", "2026-12-01", "2028-11-30"); same.status != 409 || same.slug(t) != "no-change" {
		t.Fatalf("the window already held = %d %s", same.status, same.body)
	}
	open := f.grant("EMP-1042", "pick", "2026-12-01", "")
	if _, has := open.json(t)["qualifications"].([]any)[1].(map[string]any)["valid_until"]; open.status != 201 || has {
		t.Fatalf("a qualification that never expires = %d %s", open.status, open.body)
	}
	revokeAndRefuse(t, f)
}

func revokeAndRefuse(t *testing.T, f *fixture) {
	t.Helper()
	v := f.revoke("EMP-1042", "forklift")
	if v.status != 200 || v.json(t)["version"] != float64(5) || !reflect.DeepEqual(qualificationNames(t, v), []string{"pick"}) {
		t.Fatalf("revoke = %d %s", v.status, v.body)
	}
	if again := f.revoke("EMP-1042", "forklift"); again.status != 409 || again.slug(t) != "qualification-not-held" {
		t.Fatalf("revoke again = %d %s", again.status, again.body)
	}
	assertQualificationEvents(t, f)
}

func assertQualificationEvents(t *testing.T, f *fixture) {
	t.Helper()
	want := []string{"QualificationGranted", "QualificationGranted", "QualificationGranted", "QualificationRevoked"}
	if got := f.store.EventNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v (the refusals raise none)", got, want)
	}
	var types []string
	for _, m := range f.store.Messages() {
		types = append(types, m.EventType[strings.LastIndex(m.EventType, ".")+1:])
		if string(m.Key) != "EMP-1042" {
			t.Fatalf("message key %q, want the associate", m.Key)
		}
	}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("message types = %v", types)
	}
}

// Expired qualifications stay on the profile and count against the limit; the refusal of the 65th says how many
// are expired, and revoking one makes room.
func TestTheSixtyFifthQualificationNamesTheExpiredOnes(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	for i := range 64 {
		until := ""
		if i < 3 {
			until = "2026-12-21"
		}
		if a := f.grant("EMP-1042", fmt.Sprintf("q%02d", i), "2026-12-01", until); a.status != 201 {
			t.Fatalf("grant %d = %d %s", i, a.status, a.body)
		}
	}
	f.clock.Set(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)) // the three windows ended on the 21st
	a := f.grant("EMP-1042", "one-too-many", "2026-12-01", "")
	if a.status != 409 || a.slug(t) != "too-many-qualifications" || !strings.Contains(a.json(t)["detail"].(string), "3 of the 64 held have expired by 2026-12-25") {
		t.Fatalf("65th = %d %s", a.status, a.body)
	}
	if renew := f.grant("EMP-1042", "q10", "2026-12-01", "2030-01-01"); renew.status != 200 {
		t.Fatalf("a renewal at the limit = %d %s", renew.status, renew.body)
	}
	if r := f.revoke("EMP-1042", "q00"); r.status != 200 {
		t.Fatalf("revoke an expired one = %d %s", r.status, r.body)
	}
	if ok := f.grant("EMP-1042", "one-too-many", "2026-12-01", ""); ok.status != 201 {
		t.Fatalf("the grant after a revoke = %d %s", ok.status, ok.body)
	}
}

// A grant whose window ended before today (the UTC day of the clock) is refused, one that ends today is not.
func TestAWindowThatHasEndedIsRefused(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	if a := f.grant("EMP-1042", "pick", "2026-11-01", "2026-12-19"); a.status != 422 || a.slug(t) != "qualification-expired" {
		t.Fatalf("expired = %d %s", a.status, a.body)
	}
	if a := f.grant("EMP-1042", "pick", "2026-11-01", "2026-12-20"); a.status != 201 {
		t.Fatalf("ending today = %d %s", a.status, a.body)
	}
	if a := f.grant("EMP-1042", "pack", "2026-12-02", "2026-12-01"); a.status != 422 || a.slug(t) != "invalid-qualification-window" {
		t.Fatalf("inverted = %d %s", a.status, a.body)
	}
}

// Every refusal of the profile routes, one row each.
func TestEveryProblemSlugOfTheProfileRoutes(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	f.grant("EMP-1042", "pick", "2026-12-01", "")
	const g = "/work-profiles/EMP-1042/qualifications"
	const rv = "/work-profiles/EMP-1042/qualification-revocations"
	const ct = "/work-profiles/EMP-1042/contract"
	cases := []struct {
		name, method, target, body string
		status                     int
		slug                       string
	}{
		{"register twice", "POST", "/work-profiles", employee, 409, "profile-exists"},
		{"register malformed JSON", "POST", "/work-profiles", `{`, 400, "malformed-request-body"},
		{"register unknown field", "POST", "/work-profiles", `{"associate_id":"X","name":"Ada"}`, 400, "malformed-request-body"},
		{"register empty body", "POST", "/work-profiles", ``, 400, "malformed-request-body"},
		{"register minutes as text", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":"2400"}`, 400, "malformed-request-body"},
		{"register minutes with a fraction", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":24.5}`, 400, "malformed-request-body"},
		{"register without minutes", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE"}`, 422, "invalid-contracted-minutes"},
		{"register minutes over the limit", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":4201}`, 422, "invalid-contracted-minutes"},
		{"register negative minutes", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":-1}`, 422, "invalid-contracted-minutes"},
		{"register without an id", "POST", "/work-profiles", `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-associate-id"},
		{"register an id with surrounding blanks", "POST", "/work-profiles", `{"associate_id":" X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-associate-id"},
		{"register an id of 65 bytes", "POST", "/work-profiles", `{"associate_id":"` + strings.Repeat("a", 65) + `","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-associate-id"},
		{"register an id with a control character", "POST", "/work-profiles", `{"associate_id":"a\tb","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-associate-id"},
		{"register without a site", "POST", "/work-profiles", `{"associate_id":"X","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-site-code"},
		{"register a site with surrounding blanks", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1 ","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-site-code"},
		{"register an unknown employment", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"CONTRACTOR","contracted_weekly_minutes":1}`, 422, "invalid-employment-type"},
		{"register an agency worker without an end", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"AGENCY","contracted_weekly_minutes":1}`, 422, "engagement-end-required"},
		{"register an employee with an end", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1,"engagement_ends_on":"2027-01-01"}`, 422, "engagement-end-forbidden"},
		{"register an end that is no date", "POST", "/work-profiles", `{"associate_id":"X","home_site":"WH1","employment":"AGENCY","contracted_weekly_minutes":1,"engagement_ends_on":"2027-02-30"}`, 422, "invalid-local-date"},
		{"get a missing profile", "GET", "/work-profiles/NOPE", ``, 404, "profile-not-found"},
		{"get an id with surrounding blanks", "GET", "/work-profiles/%20EMP-1042", ``, 400, "invalid-path-parameter"},
		{"get an id of 65 bytes", "GET", "/work-profiles/" + strings.Repeat("a", 65), ``, 400, "invalid-path-parameter"},
		{"get an id with a control character", "GET", "/work-profiles/a%09b", ``, 400, "invalid-path-parameter"},
		{"change the contract of a missing profile", "PUT", "/work-profiles/NOPE/contract", `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 404, "profile-not-found"},
		{"change to the same contract", "PUT", ct, `{"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`, 409, "no-change"},
		{"change without minutes", "PUT", ct, `{"home_site":"WH1","employment":"EMPLOYEE"}`, 422, "invalid-contracted-minutes"},
		{"change to an agency contract without an end", "PUT", ct, `{"home_site":"WH1","employment":"AGENCY","contracted_weekly_minutes":1}`, 422, "engagement-end-required"},
		{"change the contract bad site", "PUT", ct, `{"home_site":"","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 422, "invalid-site-code"},
		{"change the contract with an id in the body", "PUT", ct, `{"associate_id":"EMP-1042","home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":1}`, 400, "malformed-request-body"},
		{"grant to a missing profile", "POST", "/work-profiles/NOPE/qualifications", `{"name":"pick","valid_from":"2026-12-01"}`, 404, "profile-not-found"},
		{"grant the window already held", "POST", g, `{"name":"pick","valid_from":"2026-12-01"}`, 409, "no-change"},
		{"grant an empty name", "POST", g, `{"name":"","valid_from":"2026-12-01"}`, 422, "invalid-qualification-name"},
		{"grant a name with surrounding blanks", "POST", g, `{"name":" pick","valid_from":"2026-12-01"}`, 422, "invalid-qualification-name"},
		{"grant a name of 65 bytes", "POST", g, `{"name":"` + strings.Repeat("n", 65) + `","valid_from":"2026-12-01"}`, 422, "invalid-qualification-name"},
		{"grant a name with a control character", "POST", g, `{"name":"a\u0007b","valid_from":"2026-12-01"}`, 422, "invalid-qualification-name"},
		{"grant without a start", "POST", g, `{"name":"pack"}`, 422, "invalid-local-date"},
		{"grant a start that is no date", "POST", g, `{"name":"pack","valid_from":"2026-13-01"}`, 422, "invalid-local-date"},
		{"grant an end that is no date", "POST", g, `{"name":"pack","valid_from":"2026-12-01","valid_until":"soon"}`, 422, "invalid-local-date"},
		{"grant an inverted window", "POST", g, `{"name":"pack","valid_from":"2026-12-05","valid_until":"2026-12-04"}`, 422, "invalid-qualification-window"},
		{"grant a window that has ended", "POST", g, `{"name":"pack","valid_from":"2026-01-01","valid_until":"2026-12-19"}`, 422, "qualification-expired"},
		{"grant with an unknown field", "POST", g, `{"name":"pack","valid_from":"2026-12-01","note":"x"}`, 400, "malformed-request-body"},
		{"grant to an id with surrounding blanks", "POST", "/work-profiles/%20EMP-1042/qualifications", `{"name":"pack","valid_from":"2026-12-01"}`, 400, "invalid-path-parameter"},
		{"revoke a missing profile", "POST", "/work-profiles/NOPE/qualification-revocations", `{"name":"pick"}`, 404, "profile-not-found"},
		{"revoke a name not held", "POST", rv, `{"name":"Pick"}`, 409, "qualification-not-held"},
		{"revoke an empty name", "POST", rv, `{"name":""}`, 422, "invalid-qualification-name"},
		{"revoke without a name", "POST", rv, `{}`, 422, "invalid-qualification-name"},
		{"revoke with an unknown field", "POST", rv, `{"name":"pick","reason":"x"}`, 400, "malformed-request-body"},
		{"delete a profile", "DELETE", "/work-profiles/EMP-1042", ``, 405, "method-not-allowed"},
		{"post to a profile", "POST", "/work-profiles/EMP-1042", `{}`, 405, "method-not-allowed"},
		{"put the qualifications", "PUT", g, `{}`, 405, "method-not-allowed"},
		{"get the revocations", "GET", rv, ``, 405, "method-not-allowed"},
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
	if got := f.store.EventNames(); !reflect.DeepEqual(got, []string{"QualificationGranted"}) {
		t.Fatalf("the refusals raised events: %v", got)
	}
	if got := f.get("/work-profiles/EMP-1042"); got.json(t)["version"] != float64(2) {
		t.Fatalf("a refusal moved the profile: %s", got.body)
	}
}

func TestAMethodOfTheProfilePathsNamesTheAllowedOnes(t *testing.T) {
	f := newFixture(t)
	for target, want := range map[string]string{
		"/work-profiles": "GET, POST", "/work-profiles/A": "GET", "/work-profiles/A/contract": "PUT",
		"/work-profiles/A/qualifications": "POST", "/work-profiles/A/qualification-revocations": "POST",
	} {
		if a := f.do("DELETE", target, ""); a.status != 405 || a.header.Get("Allow") != want {
			t.Errorf("DELETE %s = %d Allow %q, want %q", target, a.status, a.header.Get("Allow"), want)
		}
	}
}
