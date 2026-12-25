package http_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

const (
	scheduleBase = "/sites/WH1/work-schedules/2026-12-21/2027-01-17"
	openPeriod   = `{"from":"2026-12-21","to":"2027-01-17"}`
)

// rosterFixture is the router with the DAY pattern defined (Lisbon, Monday to Friday, 06:00-14:00, which is UTC in
// December), the employee EMP-1042 of WH1, and the work rules of WH1 (10 hour shifts, 11 hours of rest, 40 hours a week,
// 5 days in a row, 7 days of notice).
func rosterFixture(t *testing.T) *fixture { return rosterFixtureCfg(t, adherence.DefaultConfig()) }

// rosterFixtureCfg is rosterFixture with the configuration of the adherence chosen.
func rosterFixtureCfg(t *testing.T, cfg adherence.Config) *fixture {
	t.Helper()
	f := newFixtureCfg(t, cfg, nil)
	f.definePattern()
	f.mustRegister("EMP-1042")
	f.mustRegister("EMP-2001")
	if a := f.setRules("WH1", rulesBody(600, 660, 2400, 5, 7)); a.status != 201 {
		t.Fatalf("rules = %d %s", a.status, a.body)
	}
	return f
}

func (f *fixture) openSchedule(body string) answer {
	f.t.Helper()
	return f.post("/sites/WH1/work-schedules", body)
}

func (f *fixture) mustOpen() {
	f.t.Helper()
	if a := f.openSchedule(openPeriod); a.status != 201 {
		f.t.Fatalf("open = %d %s", a.status, a.body)
	}
}

func assignBody(associate, shift, path string) string {
	if path == "" {
		return fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q}`, associate, shift)
	}
	return fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q,"intended_path":%q}`, associate, shift, path)
}

func (f *fixture) assign(associate, shift, path string) answer {
	f.t.Helper()
	return f.post(scheduleBase+"/assignments", assignBody(associate, shift, path))
}

func (f *fixture) mustAssign(associate, shift string) {
	f.t.Helper()
	if a := f.assign(associate, shift, ""); a.status != 201 {
		f.t.Fatalf("assign %s = %d %s", associate, a.status, a.body)
	}
}

func (f *fixture) unassign(associate, shift string) answer {
	f.t.Helper()
	return f.post(scheduleBase+"/unassignments", fmt.Sprintf(`{"associate_id":%q,"scheduled_shift_id":%q}`, associate, shift))
}

func (f *fixture) publish() answer {
	f.t.Helper()
	return f.do("POST", scheduleBase+"/publications", "", "Idempotency-Key", "pub-"+itoa(nextKey()))
}

func nextKey() int { keySeq++; return keySeq }

// oneOff declares a one-off shift of WH1 on the date between the two instants and returns its id.
func (f *fixture) oneOff(code, date, start, end string) string {
	f.t.Helper()
	a := f.post("/sites/WH1/scheduled-shifts", fmt.Sprintf(`{"code":%q,"date":%q,"start":%q,"end":%q}`, code, date, start, end))
	if a.status != 201 {
		f.t.Fatalf("declare %s = %d %s", code, a.status, a.body)
	}
	return a.json(f.t)["scheduled_shift_id"].(string)
}

func (f *fixture) cancelShift(id string) {
	f.t.Helper()
	if a := f.post("/scheduled-shifts/"+url.PathEscape(id)+"/cancellations", `{"reason":"SITE_CLOSED"}`); a.status != 200 {
		f.t.Fatalf("cancel = %d %s", a.status, a.body)
	}
}
