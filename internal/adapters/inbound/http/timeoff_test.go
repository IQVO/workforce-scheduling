package http_test

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
)

const timeOffBase = "/sites/WH1/time-off-requests"

// leave is the body of a request for the days from..to (both included) in Lisbon, in the reason code given.
func leave(associate, reason, from, to string) string {
	return fmt.Sprintf(`{"associate_id":%q,"reason_code":%q,"from_date":%q,"to_date":%q,"zone":"Europe/Lisbon"}`, associate, reason, from, to)
}

// mustRequestTimeOff makes a request and returns its id.
func (f *fixture) mustRequestTimeOff(associate, from, to string) string {
	f.t.Helper()
	a := f.post(timeOffBase, leave(associate, "ANNUAL_LEAVE", from, to))
	if a.status != 201 {
		f.t.Fatalf("request = %d %s", a.status, a.body)
	}
	return a.json(f.t)["id"].(string)
}

func (f *fixture) decideTimeOff(id, decision string) answer {
	f.t.Helper()
	return f.post("/time-off-requests/"+url.PathEscape(id)+"/"+decision, "")
}

func TestRequestingTimeOffAnswers201WithTheWindowInUTCAndRaisesNothing(t *testing.T) {
	f := rosterFixture(t)
	since := len(f.store.EventNames())
	a := f.post(timeOffBase, leave("EMP-1042", "FAMILY", "2026-12-28", "2026-12-29"))
	if a.status != 201 {
		t.Fatalf("request = %d %s", a.status, a.body)
	}
	m := a.json(t)
	id, _ := m["id"].(string)
	if a.header.Get("Location") != "/time-off-requests/"+id || id == "" {
		t.Fatalf("Location = %q for %q", a.header.Get("Location"), id)
	}
	want := map[string]any{
		"site": "WH1", "associate_id": "EMP-1042", "from": "2026-12-28T00:00:00Z", "to": "2026-12-30T00:00:00Z", "reason_code": "FAMILY",
		"state": "REQUESTED", "version": 1.0, "requested_at": "2026-12-20T12:00:00Z", "updated_at": "2026-12-20T12:00:00Z",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	for _, k := range []string{"approved_at", "declined_at", "cancelled_at"} {
		if _, ok := m[k]; ok {
			t.Errorf("a request not decided carries %s", k)
		}
	}
	if len(f.store.EventNames()) != since {
		t.Fatalf("a request raised %v", f.store.EventNames()[since:])
	}
	if g := f.get("/time-off-requests/" + id); g.status != 200 || g.json(t)["id"] != id {
		t.Fatalf("get = %d %s", g.status, g.body)
	}
}

func TestAWindowWrittenAsInstantsIsTheSameWindow(t *testing.T) {
	f := rosterFixture(t)
	a := f.post(timeOffBase, `{"associate_id":"EMP-1042","reason_code":"STUDY","from":"2026-12-28T09:00:00+01:00","to":"2026-12-28T17:30:00Z"}`)
	if a.status != 201 {
		t.Fatalf("request = %d %s", a.status, a.body)
	}
	if m := a.json(t); m["from"] != "2026-12-28T08:00:00Z" || m["to"] != "2026-12-28T17:30:00Z" {
		t.Fatalf("window = %v..%v", m["from"], m["to"])
	}
}

func TestARequestTheDomainRefusesIs422WithItsSlug(t *testing.T) {
	f := rosterFixture(t)
	for name, tc := range map[string]struct{ body, slug string }{
		"a reason that is not a code":     {leave("EMP-1042", "HOLIDAY", "2026-12-28", "2026-12-28"), "invalid-time-off-reason"},
		"free text in the reason":         {leave("EMP-1042", "flu, doctor said so", "2026-12-28", "2026-12-28"), "invalid-time-off-reason"},
		"a window that ends first":        {leave("EMP-1042", "FAMILY", "2026-12-29", "2026-12-28"), "invalid-time-off-window"},
		"a window of 367 days":            {leave("EMP-1042", "FAMILY", "2026-01-01", "2027-01-02"), "invalid-time-off-window"},
		"two ways to write the window":    {`{"associate_id":"EMP-1042","reason_code":"FAMILY","from_date":"2026-12-28","to_date":"2026-12-28","zone":"Europe/Lisbon","from":"2026-12-28T00:00:00Z","to":"2026-12-29T00:00:00Z"}`, "invalid-time-off-window"},
		"no way to write the window":      {`{"associate_id":"EMP-1042","reason_code":"FAMILY"}`, "invalid-time-off-window"},
		"an instant that is not a minute": {`{"associate_id":"EMP-1042","reason_code":"FAMILY","from":"2026-12-28T00:00:30Z","to":"2026-12-29T00:00:00Z"}`, "invalid-time-off-window"},
		"a zone that does not exist":      {`{"associate_id":"EMP-1042","reason_code":"FAMILY","from_date":"2026-12-28","to_date":"2026-12-28","zone":"Mars/Olympus"}`, "invalid-zone"},
	} {
		a := f.post(timeOffBase, tc.body)
		if a.status != 422 || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want 422 %s", name, a.status, a.body, tc.slug)
		}
	}
	for name, body := range map[string]string{
		"an unknown field":                `{"associate_id":"EMP-1042","reason_code":"FAMILY","from_date":"2026-12-28","to_date":"2026-12-28","zone":"Europe/Lisbon","note":"x"}`,
		"a body that is not JSON":         `{`,
		"an associate with spaces around": leave(" EMP-1042", "FAMILY", "2026-12-28", "2026-12-28"),
		"no associate":                    leave("", "FAMILY", "2026-12-28", "2026-12-28"),
	} {
		if a := f.post(timeOffBase, body); a.status != 400 && a.status != 422 {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
}

func TestTheDecisionsMoveARequestAlongTheLegalTransitionsOnly(t *testing.T) {
	f := rosterFixture(t)
	approved, declined, cancelled := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-28"), f.mustRequestTimeOff("EMP-1042", "2026-12-29", "2026-12-29"), f.mustRequestTimeOff("EMP-1042", "2026-12-30", "2026-12-30")
	since := len(f.store.EventNames())
	if a := f.decideTimeOff(approved, "approvals"); a.status != 200 || a.json(t)["state"] != "APPROVED" || a.json(t)["version"] != 2.0 || a.json(t)["approved_at"] != "2026-12-20T12:00:00Z" {
		t.Fatalf("approve = %d %s", a.status, a.body)
	}
	if got := f.store.EventNames()[since:]; !slices.Equal(got, []string{"TimeOffApproved"}) {
		t.Fatalf("an approval raised %v", got)
	}
	since = len(f.store.EventNames())
	f.wantDecision(t, declined, "declinations", "DECLINED", 2.0, "declined_at")
	f.wantDecision(t, cancelled, "cancellations", "CANCELLED", 2.0, "cancelled_at")
	f.wantDecision(t, approved, "cancellations", "CANCELLED", 3.0, "approved_at") // a cancelled approval keeps its stamp
	if len(f.store.EventNames()) != since {
		t.Fatalf("a decline or a cancellation raised %v", f.store.EventNames()[since:])
	}
	f.refuseEveryDecision(t, []string{approved, declined, cancelled}, "approvals", "declinations", "cancellations") // all three states are final
}

// wantDecision sends the decision and wants 200 with the state and version, and the stamp present.
func (f *fixture) wantDecision(t *testing.T, id, decision, state string, version float64, stamp string) {
	t.Helper()
	a := f.decideTimeOff(id, decision)
	if m := a.json(t); a.status != 200 || m["state"] != state || m["version"] != version || m[stamp] == nil {
		t.Fatalf("%s = %d %s", decision, a.status, a.body)
	}
}

func TestAnApprovedRequestCanOnlyBeCancelled(t *testing.T) {
	f := rosterFixture(t)
	live := f.mustRequestTimeOff("EMP-1042", "2027-01-04", "2027-01-04")
	f.decideTimeOff(live, "approvals")
	f.refuseEveryDecision(t, []string{live}, "approvals", "declinations")
}

// refuseEveryDecision sends each decision on each request and wants 409 illegal-time-off-transition.
func (f *fixture) refuseEveryDecision(t *testing.T, ids []string, decisions ...string) {
	t.Helper()
	for _, id := range ids {
		for _, d := range decisions {
			if a := f.decideTimeOff(id, d); a.status != 409 || a.slug(t) != "illegal-time-off-transition" {
				t.Errorf("%s %s = %d %s", id, d, a.status, a.body)
			}
		}
	}
}

func TestADecisionOnARequestThatIsNotThereIs404AndOnABadIdIs400(t *testing.T) {
	f := rosterFixture(t)
	const missing = "0194f3c2-7b1a-7c3e-8a5e-0000000000ff"
	for _, d := range []string{"approvals", "declinations", "cancellations"} {
		if a := f.decideTimeOff(missing, d); a.status != 404 || a.slug(t) != "time-off-not-found" {
			t.Errorf("%s = %d %s", d, a.status, a.body)
		}
		if a := f.decideTimeOff("nope", d); a.status != 400 {
			t.Errorf("%s of a bad id = %d %s", d, a.status, a.body)
		}
	}
	if a := f.get("/time-off-requests/" + missing); a.status != 404 || a.slug(t) != "time-off-not-found" {
		t.Fatalf("get = %d %s", a.status, a.body)
	}
	if a := f.get("/time-off-requests/" + strings.ToUpper(missing)); a.status != 400 {
		t.Fatalf("an upper case id = %d %s", a.status, a.body)
	}
}

func TestApprovedTimeOffKeepsTheAssociateOffTheRosterInItsWindow(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	id := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-28")
	f.mustAssign("EMP-1042", mon) // a request that is not approved blocks nobody
	f.unassign("EMP-1042", mon)
	f.decideTimeOff(id, "approvals")
	if a := f.assign("EMP-1042", mon, ""); a.status != 422 || a.slug(t) != "assignment-inside-time-off" {
		t.Fatalf("assign inside = %d %s", a.status, a.body)
	}
	f.mustAssign("EMP-1042", tue) // the day after the window
	f.mustAssign("EMP-2001", mon) // another associate
	f.decideTimeOff(id, "cancellations")
	f.mustAssign("EMP-1042", mon) // the window is free once cancelled
}

// publishedRoster is a roster with EMP-1042 published on the shifts of 2026-12-28 and 2026-12-29.
func publishedRoster(t *testing.T) (f *fixture, mon, tue string) {
	t.Helper()
	f = rosterFixture(t)
	f.mustOpen()
	mon, tue = f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-1042", mon)
	f.mustAssign("EMP-1042", tue)
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	return f, mon, tue
}

func TestApprovingOverPublishedAssignmentsIsRefusedWholeNamingThem(t *testing.T) {
	f, mon, _ := publishedRoster(t)
	id := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-29")
	since := len(f.store.EventNames())
	a := f.decideTimeOff(id, "approvals")
	if a.status != 409 || a.slug(t) != "time-off-overlaps-schedule" {
		t.Fatalf("approve = %d %s", a.status, a.body)
	}
	m := a.json(t)
	as := m["assignments"].([]any)
	first := as[0].(map[string]any)
	if m["assignment_count"] != 2.0 || len(as) != 2 || first["scheduled_shift_id"] != mon || first["site"] != "WH1" || first["from"] != "2026-12-21" || first["to"] != "2027-01-17" {
		t.Fatalf("problem = %v", m)
	}
	if len(f.store.EventNames()) != since {
		t.Fatal("a refused approval raised events")
	}
	if g := f.get("/time-off-requests/" + id); g.json(t)["state"] != "REQUESTED" {
		t.Fatalf("the refused request is %v", g.json(t)["state"])
	}
}

// The planner removes the assignments first, through an amendment of the published schedule; then the approval goes through.
func TestTheApprovalGoesThroughOnceThePlannerTookTheAssignmentsOff(t *testing.T) {
	f, mon, tue := publishedRoster(t)
	id := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-29")
	for _, s := range []string{mon, tue} {
		if u := f.unassign("EMP-1042", s); u.status != 200 && u.status != 204 {
			t.Fatalf("unassign = %d %s", u.status, u.body)
		}
	}
	if b := f.decideTimeOff(id, "approvals"); b.status != 200 {
		t.Fatalf("approve after = %d %s", b.status, b.body)
	}
}

func TestApprovedTimeOffRefusesThePublicationOfADraftThatHoldsAnAssignmentInsideIt(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon := f.scheduleOne("2026-12-28")
	f.mustAssign("EMP-1042", mon)
	f.decideTimeOff(f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-28"), "approvals") // a draft stands in nobody's way
	a := f.publish()
	if a.status != 422 || a.slug(t) != "schedule-not-publishable" {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	v := a.json(t)["violations"].([]any)[0].(map[string]any)
	if v["code"] != "assignment-inside-time-off" || v["associate_id"] != "EMP-1042" || v["scheduled_shift_id"] != mon {
		t.Fatalf("violation = %v", v)
	}
}

// walkTimeOff reads every page of the listing with the query and returns the ids in the order they came.
func (f *fixture) walkTimeOff(t *testing.T, q string) []string {
	t.Helper()
	var got []string
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		u := "/time-off-requests?" + q
		if cursor != "" {
			u += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(u)
		if a.status != 200 {
			t.Fatalf("list %s = %d %s", u, a.status, a.body)
		}
		m := a.json(t)
		for _, it := range m["items"].([]any) {
			got = append(got, it.(map[string]any)["id"].(string))
		}
		if cursor, _ = m["nextCursor"].(string); cursor == "" {
			return got
		}
	}
	t.Fatalf("%s: no end to the paging", q)
	return nil
}

func TestListingTimeOffFiltersAndPagesInByteOrder(t *testing.T) {
	f := rosterFixture(t)
	ids := []string{
		f.mustRequestTimeOff("EMP-2001", "2026-12-28", "2026-12-28"), f.mustRequestTimeOff("EMP-1042", "2026-12-29", "2026-12-29"),
		f.mustRequestTimeOff("EMP-1042", "2027-01-04", "2027-01-04"),
	}
	f.decideTimeOff(ids[1], "approvals")
	for name, tc := range map[string]struct {
		query string
		want  []string
	}{
		"every page, EMP-1042 before EMP-2001 and then by id": {"limit=1", []string{ids[1], ids[2], ids[0]}},
		"a state":      {"state=APPROVED", []string{ids[1]}},
		"an associate": {"associate_id=EMP-2001&site=WH1", []string{ids[0]}},
		"a span":       {"from=2026-12-29T00:00:00Z&to=2026-12-30T00:00:00Z", []string{ids[1]}},
		"another site": {"site=WH9", nil},
	} {
		if got := f.walkTimeOff(t, tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if a := f.get("/time-off-requests?site=WH9"); a.status != 200 || !strings.Contains(string(a.body), `"items":[]`) {
		t.Fatalf("an empty listing = %d %s", a.status, a.body)
	}
}

func TestListingTimeOffRefusesABadQuery(t *testing.T) {
	f := rosterFixture(t)
	for _, q := range []string{"state=PENDING", "limit=0", "limit=501", "from=yesterday", "from=2026-12-29T00:00:00Z&to=2026-12-29T00:00:00Z", "cursor=nope", "colour=red", "state=APPROVED&state=DECLINED"} {
		if a := f.get("/time-off-requests?" + q); a.status != 400 && a.status != 422 {
			t.Errorf("%s = %d %s", q, a.status, a.body)
		}
	}
}

func TestADecisionReplayedUnderTheSameKeyIsTheSameAnswer(t *testing.T) {
	f := rosterFixture(t)
	id := f.mustRequestTimeOff("EMP-1042", "2026-12-28", "2026-12-28")
	first := f.withKey("POST", "/time-off-requests/"+id+"/approvals", "", "approve-1")
	second := f.withKey("POST", "/time-off-requests/"+id+"/approvals", "", "approve-1")
	if first.status != 200 || second.status != 200 || second.header.Get("Idempotency-Replayed") != "true" || string(first.body) != string(second.body) {
		t.Fatalf("first %d %s, second %d %s", first.status, first.body, second.status, second.body)
	}
	if n := countEvents(f.store.EventNames(), "TimeOffApproved"); n != 1 {
		t.Fatalf("%d approvals raised", n)
	}
}

func countEvents(names []string, want string) int {
	n := 0
	for _, s := range names {
		if s == want {
			n++
		}
	}
	return n
}
