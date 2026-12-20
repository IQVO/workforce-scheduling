package http_test

import (
	"net/http"
	"testing"
	"time"
)

// Every route's refusals, one row each: the request, then the status and the problem slug.
func TestEveryProblemSlugOfTheRoutes(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	id := f.scheduleOne("2026-12-21")
	cancelled := f.scheduleOne("2026-12-22")
	if a := f.post("/scheduled-shifts/"+cancelled+"/cancellations", `{"reason":"SITE_CLOSED"}`); a.status != 200 {
		t.Fatal(a.body)
	}
	started := f.scheduleOne("2026-12-23")
	ended := f.scheduleOne("2026-12-24")
	afterStart := t0.AddDate(0, 0, 3) // 2026-12-23 12:00 UTC: the shift of the 23rd has started
	afterEnd := t0.AddDate(0, 0, 5)   // 2026-12-25 12:00 UTC: the shift of the 24th has ended
	missing := "0194f3c2-7b1a-7c3e-8a5d-000000000fff"
	retired := `{"name":"x","zone":"Europe/Lisbon","weekdays":["monday"],"start":"05:00","end":"13:00"}`
	clockAt := map[string]time.Time{"reschedule a started shift": afterStart, "cancel an ended shift": afterEnd}
	cases := []struct {
		name, method, target, body string
		status                     int
		slug                       string
	}{
		{"define twice", "POST", "/sites/WH1/shift-patterns", dayPattern, 409, "pattern-already-defined"},
		{"define malformed JSON", "POST", "/sites/WH1/shift-patterns", `{`, 400, "malformed-request-body"},
		{"define unknown field", "POST", "/sites/WH1/shift-patterns", `{"code":"X","bogus":1}`, 400, "malformed-request-body"},
		{"define empty body", "POST", "/sites/WH1/shift-patterns", ``, 400, "malformed-request-body"},
		{"define bad code", "POST", "/sites/WH1/shift-patterns", `{"code":"-x","name":"n","zone":"UTC","weekdays":["monday"],"start":"06:00","end":"14:00"}`, 422, "invalid-shift-code"},
		{"define bad zone", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"n","zone":"Mars/Base","weekdays":["monday"],"start":"06:00","end":"14:00"}`, 422, "invalid-zone"},
		{"define bad weekday", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"n","zone":"UTC","weekdays":["noday"],"start":"06:00","end":"14:00"}`, 422, "invalid-weekdays"},
		{"define bad time", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"n","zone":"UTC","weekdays":["monday"],"start":"6am","end":"14:00"}`, 422, "invalid-time-of-day"},
		{"define bad name", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"","zone":"UTC","weekdays":["monday"],"start":"06:00","end":"14:00"}`, 422, "invalid-name"},
		{"define bad breaks", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"n","zone":"UTC","weekdays":["monday"],"start":"06:00","end":"14:00","breaks":[{"offset_minutes":1,"minutes":1,"paid":true}]}`, 422, "invalid-breaks"},
		{"define bad window", "POST", "/sites/WH1/shift-patterns", `{"code":"Z","name":"n","zone":"UTC","weekdays":["monday"],"start":"14:00","end":"06:00"}`, 422, "invalid-window"},
		{"get missing pattern", "GET", "/sites/WH1/shift-patterns/NOPE", ``, 404, "not-found"},
		{"get bad code", "GET", "/sites/WH1/shift-patterns/-bad", ``, 400, "invalid-path-parameter"},
		{"list unknown parameter", "GET", "/sites/WH1/shift-patterns?page=2", ``, 400, "unknown-query-parameter"},
		{"list bad boolean", "GET", "/sites/WH1/shift-patterns?include_retired=maybe", ``, 400, "invalid-query-parameter"},
		{"redefine missing", "PUT", "/sites/WH1/shift-patterns/NOPE", retired, 404, "not-found"},
		{"retire missing", "POST", "/sites/WH1/shift-patterns/NOPE/retirements", ``, 404, "not-found"},
		{"schedule from a missing pattern", "POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"NOPE","date":"2026-12-21"}`, 404, "not-found"},
		{"schedule twice", "POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, 409, "shift-already-scheduled"},
		{"schedule on a weekday the pattern skips", "POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-26"}`, 422, "pattern-does-not-run"},
		{"schedule a bad date", "POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-02-30"}`, 422, "invalid-local-date"},
		{"mixed shapes", "POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","code":"X","date":"2026-12-28"}`, 422, "invalid-shift-request"},
		{"neither shape", "POST", "/sites/WH1/scheduled-shifts", `{"date":"2026-12-28"}`, 422, "invalid-shift-request"},
		{"one-off bad window", "POST", "/sites/WH1/scheduled-shifts", `{"code":"E","date":"2026-12-28","start":"nope","end":"nope"}`, 422, "invalid-window"},
		{"range from a missing pattern", "POST", "/sites/WH1/shift-patterns/NOPE/schedulings", `{"from":"2026-12-28","to":"2026-12-29"}`, 404, "not-found"},
		{"range too long", "POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2027-01-01","to":"2027-12-31"}`, 422, "invalid-range"},
		{"range bad date", "POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"x","to":"2027-01-02"}`, 422, "invalid-local-date"},
		{"get missing shift", "GET", "/scheduled-shifts/" + missing, ``, 404, "not-found"},
		{"get bad id", "GET", "/scheduled-shifts/not-an-id", ``, 400, "invalid-path-parameter"},
		{"reschedule missing", "POST", "/scheduled-shifts/" + missing + "/reschedules", `{"start":"2026-12-21T07:00:00Z","end":"2026-12-21T15:00:00Z"}`, 404, "not-found"},
		{"reschedule to another day", "POST", "/scheduled-shifts/" + id + "/reschedules", `{"start":"2026-12-22T07:00:00Z","end":"2026-12-22T15:00:00Z"}`, 409, "shift-date-changed"},
		{"reschedule to the same window", "POST", "/scheduled-shifts/" + id + "/reschedules", `{"start":"2026-12-21T06:00:00Z","end":"2026-12-21T14:00:00Z","breaks":[{"offset_minutes":240,"minutes":30,"paid":false}]}`, 409, "no-change"},
		{"reschedule a cancelled shift", "POST", "/scheduled-shifts/" + cancelled + "/reschedules", `{"start":"2026-12-22T07:00:00Z","end":"2026-12-22T15:00:00Z"}`, 409, "shift-cancelled"},
		{"reschedule a started shift", "POST", "/scheduled-shifts/" + started + "/reschedules", `{"start":"2026-12-23T07:00:00Z","end":"2026-12-23T15:00:00Z"}`, 409, "shift-started"},
		{"reschedule bad window", "POST", "/scheduled-shifts/" + id + "/reschedules", `{"start":"x","end":"y"}`, 422, "invalid-window"},
		{"cancel twice", "POST", "/scheduled-shifts/" + cancelled + "/cancellations", `{"reason":"SITE_CLOSED"}`, 409, "shift-already-cancelled"},
		{"cancel an ended shift", "POST", "/scheduled-shifts/" + ended + "/cancellations", `{"reason":"SITE_CLOSED"}`, 409, "shift-ended"},
		{"cancel bad reason", "POST", "/scheduled-shifts/" + id + "/cancellations", `{"reason":"free text"}`, 422, "invalid-reason-code"},
		{"cancel missing", "POST", "/scheduled-shifts/" + missing + "/cancellations", `{"reason":"SITE_CLOSED"}`, 404, "not-found"},
		{"unknown path", "GET", "/nowhere", ``, 404, "not-found"},
		{"wrong method", "DELETE", "/scheduled-shifts/" + id, ``, 405, "method-not-allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.t = t
			f.clock.Set(t0)
			if at, ok := clockAt[tc.name]; ok {
				f.clock.Set(at)
			}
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
}

func TestMethodNotAllowedNamesTheAllowedMethods(t *testing.T) {
	f := newFixture(t)
	a := f.do(http.MethodDelete, "/sites/WH1/shift-patterns/DAY", "")
	if a.status != 405 || a.header.Get("Allow") != "GET, PUT" {
		t.Fatalf("405 = %d Allow %q", a.status, a.header.Get("Allow"))
	}
}
