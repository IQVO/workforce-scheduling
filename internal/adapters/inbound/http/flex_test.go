package http_test

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const flexBase = "/sites/WH1/flex-offers"

// flexWorld is the roster fixture with PICK held by EMP-1042 and EMP-2001, a plan of 3 heads on the Monday, EMP-1042 on it and the
// schedule published: a gap of 2.
type flexWorld struct {
	*fixture
	mon string
}

var flexPlanSeq int

func newFlexWorld(t *testing.T) *flexWorld {
	t.Helper()
	f := rosterFixture(t)
	for _, who := range []string{"EMP-1042", "EMP-2001"} {
		if a := f.grant(who, "PICK", "2026-01-01", ""); a.status != 201 {
			t.Fatalf("grant = %d %s", a.status, a.body)
		}
	}
	f.mustOpen()
	w := &flexWorld{fixture: f, mon: f.scheduleOne("2026-12-28")}
	w.setPlan(3)
	if a := f.assign("EMP-1042", w.mon, "PICK"); a.status != 201 {
		t.Fatalf("assign = %d %s", a.status, a.body)
	}
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	return w
}

// setPlan applies a labour plan of heads for the Monday and PICK, through the consumer with the closer of the offers wired.
func (w *flexWorld) setPlan(heads int) {
	w.t.Helper()
	flexPlanSeq++
	rec := &usecases.RecordLabourRequirement{
		Requirements: w.store.Requirements(), Consumed: w.store.ConsumedEvents(), Coverage: w.store.Coverage(), UoW: w.store, Clock: w.clock, Events: w.store,
		Flex: &usecases.FlexCloser{Offers: w.store.FlexOffers(), Events: w.store},
	}
	req := coverage.Requirement{
		Key:            coverage.PlanKey{Site: "WH1", ShiftId: "MON-PICK", Path: "PICK"},
		ScheduledShift: shared.ScheduledShiftId(w.mon), PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceForecast, Version: int64(flexPlanSeq),
	}
	if _, err := rec.Execute(context.Background(), "flex-event-"+strconv.Itoa(flexPlanSeq), req); err != nil {
		w.t.Fatal(err)
	}
}

func flexBody(shift, kind string, heads int, reason string) string {
	return fmt.Sprintf(`{"scheduled_shift_id":%q,"path":"PICK","kind":%q,"heads_offered":%d,"opens_at":"2026-12-20T12:00:00Z","closes_at":"2026-12-21T12:00:00Z","reason_code":%q}`, shift, kind, heads, reason)
}

func (w *flexWorld) open(kind string, heads int, reason string) answer {
	w.t.Helper()
	return w.post(flexBase, flexBody(w.mon, kind, heads, reason))
}

func (w *flexWorld) mustOpenOffer(kind string, heads int, reason string) string {
	w.t.Helper()
	a := w.open(kind, heads, reason)
	if a.status != 201 {
		w.t.Fatalf("open = %d %s", a.status, a.body)
	}
	return a.json(w.t)["id"].(string)
}

func (w *flexWorld) accept(id, associate string) answer {
	w.t.Helper()
	return w.post("/flex-offers/"+url.PathEscape(id)+"/acceptances", fmt.Sprintf(`{"associate_id":%q}`, associate))
}

func TestOpeningAVETAnswers201WithTheOfferAndRaisesOneEvent(t *testing.T) {
	w := newFlexWorld(t)
	since := len(w.store.EventNames())
	a := w.open("VET", 2, "UNDERSTAFFED")
	if a.status != 201 {
		t.Fatalf("open = %d %s", a.status, a.body)
	}
	m := a.json(t)
	id, _ := m["id"].(string)
	if a.header.Get("Location") != "/flex-offers/"+id || id == "" {
		t.Fatalf("Location = %q for %q", a.header.Get("Location"), id)
	}
	want := map[string]any{
		"site": "WH1", "scheduled_shift_id": w.mon, "path": "PICK", "kind": "VET", "heads_offered": 2.0, "heads_accepted": 0.0, "opens_at": "2026-12-20T12:00:00Z",
		"closes_at": "2026-12-21T12:00:00Z", "reason_code": "UNDERSTAFFED", "state": "OPEN", "version": 1.0, "opened_at": "2026-12-20T12:00:00Z", "updated_at": "2026-12-20T12:00:00Z", "expired": false,
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	for _, k := range []string{"close_reason", "closed_at"} {
		if _, ok := m[k]; ok {
			t.Errorf("an open offer carries %s", k)
		}
	}
	if got := w.store.EventNames()[since:]; !slices.Equal(got, []string{"FlexOfferOpened"}) {
		t.Fatalf("events = %v", got)
	}
	if g := w.get("/flex-offers/" + id); g.status != 200 || g.json(t)["id"] != id || len(g.json(t)["acceptances"].([]any)) != 0 {
		t.Fatalf("get = %d %s", g.status, g.body)
	}
}

func TestAnOfferTheCoverageOrTheDomainRefusesAnswersItsSlug(t *testing.T) {
	w := newFlexWorld(t)
	for name, tc := range map[string]struct {
		body   string
		status int
		slug   string
	}{
		"more heads than the gap":      {flexBody(w.mon, "VET", 3, "UNDERSTAFFED"), 409, "flex-heads-above-coverage"},
		"a VTO over a gap":             {flexBody(w.mon, "VTO", 1, "OVERSTAFFED"), 409, "no-coverage-surplus"},
		"a reason of the other kind":   {flexBody(w.mon, "VET", 1, "LOW_VOLUME"), 422, "invalid-flex-reason"},
		"free text in the reason":      {flexBody(w.mon, "VET", 1, "they are all sick"), 422, "invalid-flex-reason"},
		"a kind that is not one":       {flexBody(w.mon, "vet", 1, "UNDERSTAFFED"), 422, "invalid-flex-kind"},
		"no heads":                     {flexBody(w.mon, "VET", 0, "UNDERSTAFFED"), 422, "invalid-flex-heads"},
		"101 heads":                    {flexBody(w.mon, "VET", 101, "UNDERSTAFFED"), 422, "invalid-flex-heads"},
		"a window ending after start":  {strings.Replace(flexBody(w.mon, "VET", 1, "UNDERSTAFFED"), "2026-12-21T12:00:00Z", "2026-12-28T06:01:00Z", 1), 422, "flex-window-after-shift"},
		"a window that is not seconds": {strings.Replace(flexBody(w.mon, "VET", 1, "UNDERSTAFFED"), "2026-12-21T12:00:00Z", "2026-12-21T12:00:30Z", 1), 422, "invalid-flex-window"},
		"a window that is not a time":  {strings.Replace(flexBody(w.mon, "VET", 1, "UNDERSTAFFED"), "2026-12-21T12:00:00Z", "tomorrow", 1), 422, "invalid-flex-window"},
		"a shift id that is not one":   {flexBody("x", "VET", 1, "UNDERSTAFFED"), 422, "invalid-scheduled-shift-id"},
		"a shift that is not there":    {flexBody("0194f3c2-7b1a-7c3e-8a5d-ffffffffffff", "VET", 1, "UNDERSTAFFED"), 404, "not-found"},
	} {
		a := w.post(flexBase, tc.body)
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want %d %s", name, a.status, a.body, tc.status, tc.slug)
		}
	}
	for name, body := range map[string]string{
		"an unknown field":   strings.Replace(flexBody(w.mon, "VET", 1, "UNDERSTAFFED"), `"path"`, `"note":"x","path"`, 1),
		"a body not JSON":    `{`,
		"a string for heads": strings.Replace(flexBody(w.mon, "VET", 1, "UNDERSTAFFED"), `"heads_offered":1`, `"heads_offered":"1"`, 1),
	} {
		if a := w.post(flexBase, body); a.status != 400 {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
	if a := w.post("/sites/WH2/flex-offers", flexBody(w.mon, "VET", 1, "UNDERSTAFFED")); a.status != 422 || a.slug(t) != "flex-site-mismatch" {
		t.Errorf("another site: %d %s", a.status, a.body)
	}
	w.mustOpenOffer("VET", 1, "ABSENCES")
	if a := w.open("VET", 1, "ABSENCES"); a.status != 409 || a.slug(t) != "flex-offer-exists" {
		t.Errorf("a second open offer: %d %s", a.status, a.body)
	}
	if a := w.open("VET", 3, "UNDERSTAFFED"); a.status != 409 {
		t.Errorf("a refusal that is not the key: %d %s", a.status, a.body)
	}
}

func TestAcceptingAVETIsAnAssignmentOfThePublishedSchedule(t *testing.T) {
	w := newFlexWorld(t)
	id := w.mustOpenOffer("VET", 2, "UNDERSTAFFED")
	since := len(w.store.EventNames())
	a := w.accept(id, "EMP-2001")
	if a.status != 201 || a.header.Get("Location") != "/flex-offers/"+id {
		t.Fatalf("accept = %d %s", a.status, a.body)
	}
	m := a.json(t)
	hasFields(t, "answer", m, map[string]any{"heads_accepted": 1.0, "state": "OPEN", "version": 2.0, "replayed": false})
	hasFields(t, "acceptance", m["acceptances"].([]any)[0].(map[string]any), map[string]any{"associate_id": "EMP-2001", "accepted_at": "2026-12-20T12:00:00Z"})
	if got := w.store.EventNames()[since:]; !slices.Equal(got, []string{"AssociateScheduled", "CoverageEvaluated", "CoverageGapDetected", "FlexOfferAccepted"}) {
		t.Fatalf("events = %v", got)
	}
	w.assertOnTheRoster("EMP-2001")
	hasFields(t, "coverage", w.get("/coverage/"+w.mon+"/PICK").json(t), map[string]any{"published_heads": 2.0, "gap_heads": 1.0})
	// the same associate again: 200, replayed, nothing moves
	n := len(w.store.EventNames())
	b := w.accept(id, "EMP-2001")
	hasFields(t, "replay", b.json(t), map[string]any{"replayed": true, "heads_accepted": 1.0, "version": 2.0})
	if b.status != 200 || len(w.store.EventNames()) != n {
		t.Fatalf("replay = %d %s", b.status, b.body)
	}
	// the last head fills it: two events, and a third associate meets a closed offer
	w.mustRegister("EMP-3001")
	w.grant("EMP-3001", "PICK", "2026-01-01", "")
	c := w.accept(id, "EMP-3001")
	hasFields(t, "fill", c.json(t), map[string]any{"state": "FILLED", "close_reason": "FILLED", "version": 4.0})
	if c.status != 201 || c.json(t)["closed_at"] == nil {
		t.Fatalf("fill = %d %s", c.status, c.body)
	}
	w.mustRegister("EMP-4001")
	if d := w.accept(id, "EMP-4001"); d.status != 409 || d.slug(t) != "flex-offer-not-open" {
		t.Fatalf("a filled offer = %d %s", d.status, d.body)
	}
	e := w.accept(id, "EMP-3001")
	hasFields(t, "a replay on a filled offer", e.json(t), map[string]any{"replayed": true, "state": "FILLED"})
	if e.status != 200 {
		t.Fatalf("a replay on a filled offer = %d %s", e.status, e.body)
	}
}

// hasFields fails the test unless every field of want is in got with the value given.
func hasFields(t *testing.T, what string, got, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s = %v, want %v in %v", what, k, got[k], v, got)
		}
	}
}

// assertOnTheRoster fails the test unless the associate is on the published schedule for the Monday and PICK.
func (w *flexWorld) assertOnTheRoster(who string) {
	w.t.Helper()
	sc := w.get(scheduleBase).json(w.t)
	found := slices.ContainsFunc(sc["assignments"].([]any), func(as any) bool {
		x := as.(map[string]any)
		return x["associate_id"] == who && x["scheduled_shift_id"] == w.mon && x["intended_path"] == "PICK"
	})
	if !found || sc["status"] != "PUBLISHED" {
		w.t.Fatalf("schedule = %v", sc)
	}
}

func TestARefusedVETAcceptanceIsTheRostersSlugAndLeavesTheOfferAlone(t *testing.T) {
	w := newFlexWorld(t)
	w.mustRegister("NOPICK")
	id := w.mustOpenOffer("VET", 2, "UNDERSTAFFED")
	before := w.get("/flex-offers/" + id).body
	for name, tc := range map[string]struct {
		who    string
		status int
		slug   string
	}{
		"no qualification":     {"NOPICK", 422, "qualification-missing"},
		"no profile":           {"GHOST", 422, "no-work-profile"},
		"already on the shift": {"EMP-1042", 409, "already-assigned"},
	} {
		a := w.accept(id, tc.who)
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want %d %s", name, a.status, a.body, tc.status, tc.slug)
		}
	}
	if string(w.get("/flex-offers/"+id).body) != string(before) {
		t.Fatal("a refused acceptance changed the offer")
	}
	// time off blocks the acceptance
	req := w.post("/sites/WH1/time-off-requests", leave("EMP-2001", "FAMILY", "2026-12-28", "2026-12-28"))
	tid := req.json(t)["id"].(string)
	if a := w.decideTimeOff(tid, "approvals"); a.status != 200 {
		t.Fatalf("approve = %d %s", a.status, a.body)
	}
	if a := w.accept(id, "EMP-2001"); a.status != 422 || a.slug(t) != "assignment-inside-time-off" {
		t.Fatalf("time off: %d %s", a.status, a.body)
	}
	if string(w.get("/flex-offers/"+id).body) != string(before) {
		t.Fatal("a refused acceptance changed the offer")
	}
}

func TestAcceptingAVTORemovesTheAssignmentAndAnAssociateNotThereIs409(t *testing.T) {
	w := newFlexWorld(t)
	w.setPlan(1)
	if a := w.assign("EMP-2001", w.mon, "PICK"); a.status != 201 {
		t.Fatalf("assign = %d %s", a.status, a.body)
	}
	id := w.mustOpenOffer("VTO", 1, "LOW_VOLUME")
	w.mustRegister("EMP-3001")
	if a := w.accept(id, "EMP-3001"); a.status != 409 || a.slug(t) != "associate-not-scheduled" {
		t.Fatalf("not scheduled = %d %s", a.status, a.body)
	}
	if got := w.get("/flex-offers/" + id).json(t); got["heads_accepted"] != 0.0 || got["version"] != 1.0 {
		t.Fatalf("offer = %v", got)
	}
	a := w.accept(id, "EMP-2001")
	if a.status != 201 || a.json(t)["state"] != "FILLED" {
		t.Fatalf("accept = %d %s", a.status, a.body)
	}
	for _, as := range w.get(scheduleBase).json(t)["assignments"].([]any) {
		if as.(map[string]any)["associate_id"] == "EMP-2001" {
			t.Fatalf("EMP-2001 is still assigned: %v", as)
		}
	}
}

func TestClosingAnOfferAndTheListing(t *testing.T) {
	w := newFlexWorld(t)
	first := w.mustOpenOffer("VET", 1, "UNDERSTAFFED")
	a := w.post("/flex-offers/"+first+"/closures", "")
	hasFields(t, "close", a.json(t), map[string]any{"state": "CLOSED", "close_reason": "WITHDRAWN", "version": 2.0})
	if a.status != 200 {
		t.Fatalf("close = %d %s", a.status, a.body)
	}
	if b := w.post("/flex-offers/"+first+"/closures", ""); b.status != 409 || b.slug(t) != "flex-offer-not-open" {
		t.Fatalf("closing twice = %d %s", b.status, b.body)
	}
	second := w.mustOpenOffer("VET", 2, "DEMAND_SPIKE")
	w.assertListing(first, second)
	w.assertBadQueries()
}

// assertListing holds the listing of the two offers to its filters and to the order of its pages.
func (w *flexWorld) assertListing(first, second string) {
	t := w.t
	ids := func(q string) []string {
		var out []string
		for _, r := range rowsOf(t, w.get("/flex-offers"+q)) {
			out = append(out, r["id"].(string))
		}
		return out
	}
	for q, want := range map[string]int{"": 2, "?kind=VTO": 0} {
		if got := ids(q); len(got) != want {
			t.Fatalf("%q = %v, want %d", q, got, want)
		}
	}
	if got := ids("?state=OPEN"); !slices.Equal(got, []string{second}) {
		t.Fatalf("open = %v", got)
	}
	if got := ids("?site=WH1&scheduled_shift_id=" + w.mon + "&path=PICK&state=CLOSED&kind=VET"); !slices.Equal(got, []string{first}) {
		t.Fatalf("filtered = %v", got)
	}
	var paged []string
	cursor := ""
	for range 4 {
		p := w.get("/flex-offers?limit=1&cursor=" + url.QueryEscape(cursor)).json(t)
		for _, it := range p["items"].([]any) {
			paged = append(paged, it.(map[string]any)["id"].(string))
		}
		next, _ := p["nextCursor"].(string)
		if cursor = next; cursor == "" {
			break
		}
	}
	if len(paged) != 2 {
		t.Fatalf("paged = %v", paged)
	}
}

// assertBadQueries holds the listing and the read of one offer to the refusal of what they cannot read.
func (w *flexWorld) assertBadQueries() {
	t := w.t
	for _, q := range []string{"?kind=vet", "?state=done", "?limit=0", "?limit=501", "?cursor=x", "?scheduled_shift_id=x", "?site=%20WH1", "?nope=1", "?state=OPEN&state=CLOSED"} {
		if a := w.get("/flex-offers" + q); a.status != 400 && a.status != 422 {
			t.Errorf("%s = %d %s", q, a.status, a.body)
		}
	}
	for _, id := range []string{"x", "0194F3C2-7B1A-7C3E-8A5F-000000000001"} {
		if a := w.get("/flex-offers/" + id); a.status != 400 {
			t.Errorf("get %q = %d %s", id, a.status, a.body)
		}
	}
	if a := w.get("/flex-offers/0194f3c2-7b1a-7c3e-8a5f-000000000999"); a.status != 404 || a.slug(t) != "flex-offer-not-found" {
		t.Errorf("a missing offer = %d %s", a.status, a.body)
	}
}

func TestACoverageChangeClosesTheOpenOfferAndAReplayedKeyAnswersTheSame(t *testing.T) {
	w := newFlexWorld(t)
	id := w.mustOpenOffer("VET", 2, "UNDERSTAFFED")
	// the plan falls to what the roster holds: the gap is gone and the offer with it
	w.setPlan(1)
	got := w.get("/flex-offers/" + id).json(t)
	if got["state"] != "CLOSED" || got["close_reason"] != "GAP_CLOSED" || got["version"] != 2.0 {
		t.Fatalf("offer = %v", got)
	}
	// the same key and body answers the stored response, byte for byte, and raises nothing
	w.setPlan(3)
	body := flexBody(w.mon, "VET", 2, "UNDERSTAFFED")
	first := w.withKey("POST", flexBase, body, "open-1")
	n := len(w.store.EventNames())
	again := w.withKey("POST", flexBase, body, "open-1")
	if first.status != 201 || again.status != 201 || string(first.body) != string(again.body) || again.header.Get("Idempotency-Replayed") != "true" || len(w.store.EventNames()) != n {
		t.Fatalf("first = %d, again = %d replayed=%q", first.status, again.status, again.header.Get("Idempotency-Replayed"))
	}
}

func TestACancelledShiftClosesItsOffer(t *testing.T) {
	w := newFlexWorld(t)
	id := w.mustOpenOffer("VET", 1, "UNDERSTAFFED")
	w.cancelShift(w.mon)
	got := w.get("/flex-offers/" + id).json(t)
	if got["state"] != "CLOSED" || got["close_reason"] != "SHIFT_CANCELLED" {
		t.Fatalf("offer = %v", got)
	}
	if a := w.open("VET", 1, "UNDERSTAFFED"); a.status != 422 || a.slug(t) != "flex-shift-cancelled" {
		t.Fatalf("an offer on a cancelled shift = %d %s", a.status, a.body)
	}
}

// An associate id is read exactly as written: one with blanks round it or no id at all is 422 and leaves the offer as it was, and
// is not trimmed into the id of someone who is qualified.
func TestAnAssociateIdOfAnAcceptanceIsReadExactly(t *testing.T) {
	w := newFlexWorld(t)
	id := w.mustOpenOffer("VET", 2, "UNDERSTAFFED")
	before := w.get("/flex-offers/" + id).body
	for _, who := range []string{" EMP-2001", "EMP-2001 ", ""} {
		if a := w.accept(id, who); a.status != 422 || a.slug(t) != "invalid-associate-id" {
			t.Errorf("accept %q = %d %s", who, a.status, a.body)
		}
	}
	if string(w.get("/flex-offers/"+id).body) != string(before) {
		t.Fatal("a refused acceptance changed the offer")
	}
	if a := w.accept(id, "EMP-2001"); a.status != 201 {
		t.Fatalf("the same id written exactly = %d %s", a.status, a.body)
	}
}

// The reads say an OPEN offer whose closing instant has come is expired; the state stays OPEN and the field is on the one and on
// the list.
func TestTheReadsSayAnOpenOfferPastItsClosingInstantIsExpired(t *testing.T) {
	w := newFlexWorld(t)
	id, _ := w.open("VET", 2, "UNDERSTAFFED").json(t)["id"].(string)
	closes := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		at   time.Time
		want bool
	}{"before": {closes.Add(-time.Second), false}, "at the closing instant": {closes, true}, "after": {closes.Add(time.Hour), true}} {
		w.clock.Set(tc.at)
		one := w.get("/flex-offers/" + id).json(t)
		hasFields(t, name+": one", one, map[string]any{"expired": tc.want, "state": "OPEN"})
		page := w.get("/flex-offers?state=OPEN").json(t)
		hasFields(t, name+": list", page["items"].([]any)[0].(map[string]any), map[string]any{"expired": tc.want, "state": "OPEN"})
	}
}
