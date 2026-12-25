package http_test

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var attendanceSeq int

// attend applies one attendance fact through the use case the consumer drives, onto the twin of the fixture. A site of ""
// is a legacy fact that names none. The clock is set past the fact first, so the fact is not ahead of it.
func (f *fixture) attend(associate, site string, kind adherence.Kind, at time.Time) {
	f.t.Helper()
	attendanceSeq++
	if at.After(f.clock.Now()) {
		f.clock.Set(at.Add(time.Second))
	}
	rec := &usecases.RecordAttendance{
		Attendance: f.store.AttendanceCopy(), Consumed: f.store.ConsumedEvents(), Adherence: usecases.NewAdherenceProjector(f.store.Adherence(), f.store, adherence.DefaultConfig()),
		UoW: f.store, Clock: f.clock,
	}
	r := adherence.Record{ID: "att-" + strconv.Itoa(attendanceSeq), Associate: shared.AssociateId(associate), Site: shared.SiteCode(site), Kind: kind, At: at}
	if _, err := rec.Execute(context.Background(), r); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) adherenceRow(t *testing.T, shift, associate string) map[string]any {
	t.Helper()
	a := f.get("/adherence/" + shift + "/" + associate)
	if a.status != 200 {
		t.Fatalf("get adherence = %d %s", a.status, a.body)
	}
	return a.json(t)
}

func adherenceKeys(rows []map[string]any) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r["scheduled_shift_id"].(string)+"/"+r["associate_id"].(string))
	}
	return out
}

// publishedAdherence builds a published roster of two associates on Monday and one on Tuesday.
func publishedAdherence(t *testing.T) (f *fixture, mon, tue string) {
	t.Helper()
	f = rosterFixture(t)
	f.mustOpen()
	mon, tue = f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-1042", mon)
	f.mustAssign("EMP-2001", mon)
	f.mustAssign("EMP-1042", tue)
	return f, mon, tue
}

// A draft has no adherence; publishing opens the rows as pending; a late start and an end are read back with their minutes.
func TestTheAdherenceFollowsThePublicationAndTheFloor(t *testing.T) {
	f, mon, _ := publishedAdherence(t)
	if a := f.get("/adherence"); a.status != 200 || string(a.body) != "{\"items\":[]}\n" {
		t.Fatalf("a draft has adherence: %d %q", a.status, a.body)
	}
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	row := f.adherenceRow(t, mon, "EMP-1042")
	if row["status"] != "pending" || row["site"] != "WH1" || row["shift_date"] != "2026-12-28" || row["scheduled_start"] != "2026-12-28T06:00:00Z" || row["version"] != 1.0 {
		t.Fatalf("a published row = %v", row)
	}
	if _, has := row["started_at"]; has {
		t.Fatalf("a pending row has a start: %v", row)
	}
	checkTheFloorMovesTheRow(t, f, mon)
}

func checkTheFloorMovesTheRow(t *testing.T, f *fixture, mon string) {
	t.Helper()
	start := time.Date(2026, 12, 28, 6, 25, 0, 0, time.UTC)
	f.attend("EMP-1042", "WH1", adherence.Started, start)
	row := f.adherenceRow(t, mon, "EMP-1042")
	if row["status"] != "late" || row["minutes_late"] != 25.0 || row["started_at"] != "2026-12-28T06:25:00Z" || row["version"] != 2.0 {
		t.Fatalf("a late row = %v", row)
	}
	f.attend("EMP-1042", "WH1", adherence.Ended, time.Date(2026, 12, 28, 14, 0, 0, 0, time.UTC))
	if row = f.adherenceRow(t, mon, "EMP-1042"); row["ended_at"] != "2026-12-28T14:00:00Z" || row["status"] != "late" {
		t.Fatalf("an ended row = %v", row)
	}
	if other := f.adherenceRow(t, mon, "EMP-2001"); other["status"] != "pending" {
		t.Fatalf("another associate moved: %v", other)
	}
}

func TestTheAdherenceFiltersKeepAndDropTheRow(t *testing.T) {
	f, mon, tue := publishedAdherence(t)
	f.publish()
	f.attend("EMP-1042", "WH1", adherence.Started, time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC))
	for target, want := range map[string]int{
		"/adherence": 3, "/adherence?site=WH1": 3, "/adherence?site=WH2": 0, "/adherence?associate_id=EMP-1042": 2, "/adherence?associate_id=emp-1042": 0,
		"/adherence?scheduled_shift_id=" + mon: 2, "/adherence?scheduled_shift_id=" + tue: 1, "/adherence?status=on_time": 1, "/adherence?status=pending": 2,
		"/adherence?status=late": 0, "/adherence?from=2026-12-29": 1, "/adherence?to=2026-12-28": 2, "/adherence?from=2026-12-28&to=2026-12-28": 2,
		"/adherence?site=WH1&associate_id=EMP-1042&status=pending&from=2026-12-29&to=2026-12-29": 1,
	} {
		if got := len(rowsOf(t, f.get(target))); got != want {
			t.Errorf("%s: %d rows, want %d", target, got, want)
		}
	}
}

// The listing is in the byte order of (site, scheduled shift, associate) across pages, and every row is seen once.
func TestTheAdherenceListingPagesInKeyOrder(t *testing.T) {
	f, mon, tue := publishedAdherence(t)
	f.publish()
	want := []string{mon + "/EMP-1042", mon + "/EMP-2001", tue + "/EMP-1042"}
	if tue < mon {
		want = []string{tue + "/EMP-1042", mon + "/EMP-1042", mon + "/EMP-2001"}
	}
	var got []string
	cursor := ""
	for range 6 {
		target := "/adherence?limit=2"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		got = append(got, adherenceKeys(rowsOf(t, a))...)
		if cursor, _ = a.json(t)["nextCursor"].(string); cursor == "" {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listing = %v, want %v", got, want)
	}
}

func TestAnAdherenceThatIsNotThereIsAProblem(t *testing.T) {
	f, mon, _ := publishedAdherence(t)
	if a := f.get("/adherence/" + mon + "/EMP-1042"); a.status != 404 || a.slug(t) != "adherence-not-found" {
		t.Fatalf("a draft's row = %d %s", a.status, a.body)
	}
}

func TestTheAdherenceReadsRefuseWhatIsNotWrittenExactly(t *testing.T) {
	f, mon, _ := publishedAdherence(t)
	for _, tc := range []struct{ name, target, slug string }{
		{"an unknown parameter", "/adherence?color=red", "unknown-query-parameter"},
		{"a repeated site", "/adherence?site=WH1&site=WH2", "invalid-query-parameter"},
		{"a blank site", "/adherence?site=%20", "invalid-query-parameter"},
		{"a replacement character in the site", "/adherence?site=WH%EF%BF%BD", "invalid-query-parameter"},
		{"an empty associate", "/adherence?associate_id=", "invalid-query-parameter"},
		{"an associate with whitespace around it", "/adherence?associate_id=EMP-1042%20", "invalid-query-parameter"},
		{"a shift that is not an id", "/adherence?scheduled_shift_id=nope", "invalid-query-parameter"},
		{"an upper case shift", "/adherence?scheduled_shift_id=" + url.QueryEscape("0194F3C2-7B1A-7C3E-8A5D-1234567890AB"), "invalid-query-parameter"},
		{"a status that is none", "/adherence?status=absent", "invalid-list-query"},
		{"an upper case status", "/adherence?status=LATE", "invalid-list-query"},
		{"a date that is not one", "/adherence?from=2026-13-01", "invalid-query-parameter"},
		{"a to before the from", "/adherence?from=2026-12-29&to=2026-12-28", "invalid-list-query"},
		{"a limit of zero", "/adherence?limit=0", "invalid-list-query"},
		{"a limit over the maximum", "/adherence?limit=501", "invalid-list-query"},
		{"a limit that is not a number", "/adherence?limit=ten", "invalid-query-parameter"},
		{"a cursor that is not one", "/adherence?cursor=!!", "invalid-list-query"},
		{"an unmatched listing with a filter", "/adherence/unmatched?site=WH1", "unknown-query-parameter"},
		{"an unmatched listing with a limit of zero", "/adherence/unmatched?limit=0", "invalid-list-query"},
		{"an unmatched listing with a bad cursor", "/adherence/unmatched?cursor=!!", "invalid-list-query"},
		{"a shift that is not an id in the path", "/adherence/nope/EMP-1042", "invalid-path-parameter"},
		{"an associate with whitespace in the path", "/adherence/" + mon + "/%20EMP-1042", "invalid-path-parameter"},
		{"a replacement character in the path", "/adherence/" + mon + "/EM%EF%BF%BD", "invalid-path-parameter"},
	} {
		if a := f.get(tc.target); a.status != 400 || a.slug(t) != tc.slug {
			t.Errorf("%s: %s = %d %s, want 400 %s", tc.name, tc.target, a.status, a.body, tc.slug)
		}
	}
	for _, tc := range []struct{ method, target string }{{"POST", "/adherence"}, {"DELETE", "/adherence/" + mon + "/EMP-1042"}, {"PUT", "/adherence/unmatched"}} {
		if a := f.do(tc.method, tc.target, ""); a.status != 405 {
			t.Errorf("%s %s = %d, want 405", tc.method, tc.target, a.status)
		}
	}
}

// A fact without a site is listed, counted whole whatever the page, and moves no row.
func TestAFactThatNamesNoSiteIsListedAsUnmatched(t *testing.T) {
	f, mon, _ := publishedAdherence(t)
	f.publish()
	if a := f.get("/adherence/unmatched"); a.status != 200 || string(a.body) != "{\"count\":0,\"items\":[]}\n" {
		t.Fatalf("an empty listing = %d %q", a.status, a.body)
	}
	for i := range 3 {
		f.attend("EMP-1042", "", adherence.Started, time.Date(2026, 12, 28, 6, i, 0, 0, time.UTC))
	}
	if row := f.adherenceRow(t, mon, "EMP-1042"); row["status"] != "pending" {
		t.Fatalf("a fact without a site moved a row: %v", row)
	}
	var got []string
	cursor := ""
	for range 5 {
		target := "/adherence/unmatched?limit=2"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		a := f.get(target)
		body := a.json(t)
		if body["count"] != 3.0 {
			t.Fatalf("count = %v on %s", body["count"], target)
		}
		for _, it := range body["items"].([]any) {
			m := it.(map[string]any)
			if m["associate_id"] != "EMP-1042" || m["kind"] != "started" {
				t.Fatalf("item = %v", m)
			}
			got = append(got, m["event_id"].(string))
		}
		if cursor, _ = body["nextCursor"].(string); cursor == "" {
			break
		}
	}
	if len(got) != 3 || !slices.IsSorted(got) {
		t.Fatalf("the unmatched facts are not in the byte order of their id: %v", got)
	}
}

// A shift the calendar cancels is flagged on its rows, read at the time of the request.
func TestACancelledShiftIsFlaggedOnItsAdherence(t *testing.T) {
	f, mon, _ := publishedAdherence(t)
	f.publish()
	f.cancelShift(mon)
	if row := f.adherenceRow(t, mon, "EMP-1042"); row["shift_cancelled"] != true {
		t.Fatalf("row = %v", row)
	}
}

func floorCollected() adherence.Config {
	c := adherence.DefaultConfig()
	c.FactsCollected = true
	return c
}

// missedEvents are the ScheduleAdherenceMissed the twin has been given.
func (f *fixture) missedEvents() int {
	n := 0
	for _, name := range f.store.EventNames() {
		if name == "ScheduleAdherenceMissed" {
			n++
		}
	}
	return n
}

// A publication through REST creates the rows; with no attendance collected, nothing a planner does to the roster afterwards
// judges an absence, however late the clock is: the same amendment on a deployment that collects the floor is a no show.
func TestAnAmendmentThroughRESTJudgesNoAbsenceWhenTheFloorIsNotCollected(t *testing.T) {
	for name, c := range map[string]struct {
		cfg    adherence.Config
		status string
		events int
	}{"nothing collected": {adherence.DefaultConfig(), "pending", 0}, "the floor collected": {floorCollected(), "no_show", 1}} {
		t.Run(name, func(t *testing.T) {
			f := rosterFixtureCfg(t, c.cfg)
			f.mustOpen()
			mon := f.scheduleOne("2026-12-28")
			f.mustAssign("EMP-1042", mon)
			f.mustAssign("EMP-2001", mon)
			if a := f.publish(); a.status != 200 {
				t.Fatalf("publish = %d %s", a.status, a.body)
			}
			f.clock.Set(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)) // three hours into the shift
			if a := f.unassign("EMP-2001", mon); a.status != 200 {
				t.Fatalf("unassign = %d %s", a.status, a.body)
			}
			row := f.adherenceRow(t, mon, "EMP-1042")
			if row["status"] != c.status || f.missedEvents() != c.events {
				t.Fatalf("row %v, %d events; want %s and %d", row, f.missedEvents(), c.status, c.events)
			}
		})
	}
}

// A roster published after its windows started gets no row for them, whatever the configuration.
func TestARosterPublishedAfterItsWindowsStartedHasNoAdherence(t *testing.T) {
	f := rosterFixtureCfg(t, floorCollected())
	f.mustOpen()
	mon := f.scheduleOne("2026-12-28")
	f.mustAssign("EMP-1042", mon)
	f.clock.Set(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	if a := f.get("/adherence/" + mon + "/EMP-1042"); a.status != 404 || a.slug(t) != "adherence-not-found" {
		t.Fatalf("a retroactive row: %d %s", a.status, a.body)
	}
	if f.missedEvents() != 0 {
		t.Fatal("a retroactive publication announced a miss")
	}
}
