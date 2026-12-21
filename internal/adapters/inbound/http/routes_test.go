package http_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestDefineAndReadPatterns(t *testing.T) {
	f := newFixture(t)
	a := f.post("/sites/WH1/shift-patterns", dayPattern)
	if a.status != 201 || a.header.Get("Location") != "/sites/WH1/shift-patterns/DAY" {
		t.Fatalf("define = %d %v %s", a.status, a.header, a.body)
	}
	m := a.json(t)
	if m["site"] != "WH1" || m["code"] != "DAY" || m["status"] != "ACTIVE" || m["version"] != float64(1) || m["start"] != "06:00" {
		t.Fatalf("pattern body = %v", m)
	}
	if got := f.get("/sites/WH1/shift-patterns/DAY"); got.status != 200 || got.json(t)["name"] != "Day" {
		t.Fatalf("get = %d %s", got.status, got.body)
	}
	list := f.get("/sites/WH1/shift-patterns")
	if items := list.json(t)["items"].([]any); list.status != 200 || len(items) != 1 {
		t.Fatalf("list = %d %s", list.status, list.body)
	}
	if empty := f.get("/sites/OTHER/shift-patterns"); empty.status != 200 || string(empty.body) != "{\"items\":[]}\n" {
		t.Fatalf("empty list = %d %q", empty.status, empty.body)
	}
}

func TestRedefineReplacesAndRetireHidesFromTheDefaultList(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	body := `{"name":"Early","zone":"Europe/Lisbon","weekdays":["monday"],"start":"05:00","end":"13:00"}`
	a := f.put("/sites/WH1/shift-patterns/DAY", body)
	if a.status != 200 || a.json(t)["name"] != "Early" || a.json(t)["version"] != float64(2) {
		t.Fatalf("redefine = %d %s", a.status, a.body)
	}
	r := f.post("/sites/WH1/shift-patterns/DAY/retirements", "")
	if r.status != 200 || r.json(t)["status"] != "RETIRED" {
		t.Fatalf("retire = %d %s", r.status, r.body)
	}
	if got := f.get("/sites/WH1/shift-patterns").json(t)["items"].([]any); len(got) != 0 {
		t.Fatalf("a retired pattern is listed by default: %v", got)
	}
	if got := f.get("/sites/WH1/shift-patterns?include_retired=true").json(t)["items"].([]any); len(got) != 1 {
		t.Fatalf("include_retired list = %v", got)
	}
	if again := f.put("/sites/WH1/shift-patterns/DAY", body); again.status != 409 || again.slug(t) != "pattern-retired" {
		t.Fatalf("redefine of a retired pattern = %d %s", again.status, again.body)
	}
}

func TestCreateShiftFromAPatternAndAsAOneOff(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	a := f.post("/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`)
	m := a.json(t)
	if a.status != 201 || a.header.Get("Location") != "/scheduled-shifts/"+m["scheduled_shift_id"].(string) {
		t.Fatalf("schedule = %d %v %s", a.status, a.header, a.body)
	}
	if m["status"] != "SCHEDULED" || m["date"] != "2026-12-21" || m["code"] != "DAY" || m["pattern_version"] != float64(1) || m["start"] != "2026-12-21T06:00:00Z" {
		t.Fatalf("shift body = %v", m)
	}
	if _, has := m["cancel_reason"]; has {
		t.Fatalf("a scheduled shift carries cancel_reason: %v", m)
	}
	one := f.post("/sites/WH1/scheduled-shifts", `{"code":"EXTRA","date":"2026-12-21","start":"2026-12-21T18:00:00+00:00","end":"2026-12-21T22:00:00+00:00"}`)
	if one.status != 201 || one.json(t)["code"] != "EXTRA" {
		t.Fatalf("one-off = %d %s", one.status, one.body)
	}
	if _, has := one.json(t)["pattern_version"]; has {
		t.Fatalf("a one-off carries pattern_version: %s", one.body)
	}
	if got := f.get("/scheduled-shifts/" + m["scheduled_shift_id"].(string)); got.status != 200 || got.json(t)["scheduled_shift_id"] != m["scheduled_shift_id"] {
		t.Fatalf("get = %d %s", got.status, got.body)
	}
}

func TestScheduleRangeIsAllOrNothingAndSkipsTakenDates(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	f.scheduleOne("2026-12-22")
	a := f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-27"}`)
	m := a.json(t)
	if a.status != 201 || len(m["created"].([]any)) != 4 || len(m["skipped"].([]any)) != 1 || m["skipped"].([]any)[0] != "2026-12-22" {
		t.Fatalf("range = %d %s", a.status, a.body)
	}
	bad := f.post("/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2027-01-01","to":"2026-12-01"}`)
	if bad.status != 422 || bad.slug(t) != "invalid-range" {
		t.Fatalf("inverted range = %d %s", bad.status, bad.body)
	}
	if page := f.get("/sites/WH1/scheduled-shifts").json(t)["items"].([]any); len(page) != 5 {
		t.Fatalf("a refused range left shifts behind: %d", len(page))
	}
}

func TestRescheduleAndCancel(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	id := f.scheduleOne("2026-12-21")
	a := f.post("/scheduled-shifts/"+id+"/reschedules", `{"start":"2026-12-21T07:00:00Z","end":"2026-12-21T15:00:00Z"}`)
	if a.status != 200 || a.json(t)["start"] != "2026-12-21T07:00:00Z" || a.json(t)["version"] != float64(2) {
		t.Fatalf("reschedule = %d %s", a.status, a.body)
	}
	c := f.post("/scheduled-shifts/"+id+"/cancellations", `{"reason":"SITE_CLOSED"}`)
	if c.status != 200 || c.json(t)["status"] != "CANCELLED" || c.json(t)["cancel_reason"] != "SITE_CLOSED" {
		t.Fatalf("cancel = %d %s", c.status, c.body)
	}
}

func TestProbes(t *testing.T) {
	f := newFixture(t)
	if a := f.get("/healthz"); a.status != 200 || strings.TrimSpace(string(a.body)) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %s", a.status, a.body)
	}
	if a := f.get("/readyz"); a.status != 200 || strings.TrimSpace(string(a.body)) != `{"status":"ready"}` {
		t.Fatalf("readyz = %d %s", a.status, a.body)
	}
	if a := f.do(http.MethodGet, "/metrics", ""); a.status != 404 {
		t.Fatalf("metrics without a handler = %d", a.status)
	}
}
