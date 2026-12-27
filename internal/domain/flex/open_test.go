package flex_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestOpenMakesAnOpenOfferAtVersionOneAndRaisesOneEvent(t *testing.T) {
	o, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 2, window(1, 24), flex.ReasonDemandSpike, theShift(), gap3(), now)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "id", o.Id(), id1)
	same(t, "site", o.Site(), "WH1")
	same(t, "shift", o.Shift(), shift)
	same(t, "path", o.Path(), path)
	same(t, "kind", o.Kind(), flex.KindVET)
	same(t, "heads offered", o.HeadsOffered(), 2)
	same(t, "heads accepted", o.HeadsAccepted(), 0)
	same(t, "state", o.State(), flex.StateOpen)
	same(t, "version", o.Version(), 1)
	same(t, "reason", o.Reason(), flex.ReasonDemandSpike)
	same(t, "close reason", o.CloseReason(), "")
	same(t, "acceptances", len(o.Acceptances()), 0)
	sameTime(t, "opened at", o.OpenedAt(), now)
	sameTime(t, "updated at", o.UpdatedAt(), now)
	sameTime(t, "closed at", o.ClosedAt(), time.Time{})
	w := o.Window()
	sameTime(t, "window opens", w.Opens, now.Add(time.Hour))
	sameTime(t, "window closes", w.Closes, now.Add(24*time.Hour))
	evs := o.PullEvents()
	same(t, "events", len(evs), 1)
	ev, ok := evs[0].(flex.FlexOfferOpened)
	same(t, "the event is FlexOfferOpened", ok, true)
	same(t, "event name", ev.EventName(), "FlexOfferOpened")
	same(t, "event version", ev.Version, 1)
	same(t, "event heads offered", ev.HeadsOffered, 2)
	same(t, "event heads accepted", ev.HeadsAccepted, 0)
	same(t, "event kind", ev.Kind, flex.KindVET)
	same(t, "event site", ev.Site, "WH1")
	same(t, "event offer", ev.OfferId, id1)
	same(t, "event shift", ev.ScheduledShiftId, shift)
	same(t, "event path", ev.Path, path)
	sameTime(t, "event occurred at", ev.OccurredAt, now)
	same(t, "events left after PullEvents", len(o.PullEvents()), 0)
}

func TestOpenKeepsTheWindowInUTC(t *testing.T) {
	plus3 := time.FixedZone("x", 3*3600)
	w := flex.Window{Opens: now.In(plus3), Closes: now.Add(2 * time.Hour).In(plus3)}
	o, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, w, flex.ReasonOther, theShift(), gap3(), now)
	if err != nil {
		t.Fatal(err)
	}
	if o.Window().Opens.Location() != time.UTC || o.Window().Closes.Location() != time.UTC {
		t.Fatalf("window = %+v", o.Window())
	}
}

func TestOpenHeadsAtEveryBoundary(t *testing.T) {
	big := flex.Coverage{Known: true, Required: 500, Published: 0}
	for _, tc := range []struct {
		heads int
		cov   flex.Coverage
		want  error
	}{
		{0, big, flex.ErrInvalidHeads},
		{-1, big, flex.ErrInvalidHeads},
		{1, big, nil},
		{flex.MaxHeads, big, nil},
		{flex.MaxHeads + 1, big, flex.ErrInvalidHeads},
		{3, gap3(), nil},
		{4, gap3(), flex.ErrHeadsAboveCap},
		{1, flex.Coverage{Known: true, Required: 3, Published: 2}, nil},
		{2, flex.Coverage{Known: true, Required: 3, Published: 2}, flex.ErrHeadsAboveCap},
	} {
		_, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, tc.heads, window(0, 24), flex.ReasonUnderstaffed, theShift(), tc.cov, now)
		if !errors.Is(err, tc.want) {
			t.Errorf("heads %d on %+v: err = %v, want %v", tc.heads, tc.cov, err, tc.want)
		}
	}
}

func TestOpenCapsAVTOBySurplusAndAVETByGap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  flex.Kind
		heads int
		cov   flex.Coverage
		want  error
		cap   int
	}{
		{"VET at the gap", flex.KindVET, 3, gap3(), nil, 0},
		{"VET above the gap", flex.KindVET, 4, gap3(), flex.ErrHeadsAboveCap, 3},
		{"VET with the roster full", flex.KindVET, 1, flex.Coverage{Known: true, Required: 4, Published: 4}, flex.ErrNoGap, 0},
		{"VET with a surplus", flex.KindVET, 1, surplus2(), flex.ErrNoGap, 0},
		{"VET with no plan", flex.KindVET, 1, flex.Coverage{Required: 5}, flex.ErrNoGap, 0},
		{"VET with a plan of another site", flex.KindVET, 1, flex.Coverage{Known: true, SiteMismatch: true, Required: 5}, flex.ErrNoGap, 0},
		{"VTO at the surplus", flex.KindVTO, 2, surplus2(), nil, 0},
		{"VTO above the surplus", flex.KindVTO, 3, surplus2(), flex.ErrHeadsAboveCap, 2},
		{"VTO with the roster full", flex.KindVTO, 1, flex.Coverage{Known: true, Required: 4, Published: 4}, flex.ErrNoSurplus, 0},
		{"VTO with a gap", flex.KindVTO, 1, gap3(), flex.ErrNoSurplus, 0},
		{"VTO with no plan", flex.KindVTO, 1, flex.Coverage{Published: 5}, flex.ErrNoSurplus, 0},
		{"VTO with a plan of another site", flex.KindVTO, 1, flex.Coverage{Known: true, SiteMismatch: true, Published: 5}, flex.ErrNoSurplus, 0},
	} {
		reason := flex.ReasonUnderstaffed
		if tc.kind == flex.KindVTO {
			reason = flex.ReasonOverstaffed
		}
		_, err := flex.Open(id1, "WH1", shift, path, tc.kind, tc.heads, window(0, 24), reason, theShift(), tc.cov, now)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
		var capErr *flex.HeadsAboveCapError
		if tc.cap > 0 && (!errors.As(err, &capErr) || capErr.Cap != tc.cap || capErr.Heads != tc.heads) {
			t.Errorf("%s: err = %#v, want a cap of %d", tc.name, err, tc.cap)
		}
	}
}

func TestCoverageGapAndSurplusAreNeverBelowZero(t *testing.T) {
	for _, tc := range []struct {
		c            flex.Coverage
		gap, surplus int
	}{
		{flex.Coverage{Known: true, Required: 5, Published: 2}, 3, 0},
		{flex.Coverage{Known: true, Required: 2, Published: 5}, 0, 3},
		{flex.Coverage{Known: true, Required: 4, Published: 4}, 0, 0},
		{flex.Coverage{Required: 5, Published: 2}, 0, 0},
		{flex.Coverage{Known: true, SiteMismatch: true, Required: 5, Published: 2}, 0, 0},
		{flex.Coverage{Known: true, SiteMismatch: true, Required: 2, Published: 5}, 0, 0},
	} {
		if tc.c.Gap() != tc.gap || tc.c.Surplus() != tc.surplus {
			t.Errorf("%+v: gap %d surplus %d, want %d and %d", tc.c, tc.c.Gap(), tc.c.Surplus(), tc.gap, tc.surplus)
		}
	}
}

func TestOpenWindowAtEveryBoundary(t *testing.T) {
	m := time.Minute
	for _, tc := range []struct {
		name string
		w    flex.Window
		want error
	}{
		{"one minute", flex.Window{Opens: now, Closes: now.Add(m)}, nil},
		{"empty", flex.Window{Opens: now, Closes: now}, flex.ErrInvalidWindow},
		{"backwards", flex.Window{Opens: now.Add(m), Closes: now}, flex.ErrInvalidWindow},
		{"14 days", flex.Window{Opens: now, Closes: now.Add(flex.MaxWindowMinutes * m)}, nil},
		{"14 days and a minute", flex.Window{Opens: now, Closes: now.Add((flex.MaxWindowMinutes + 1) * m)}, flex.ErrInvalidWindow},
		{"opens in the past and closes after now", flex.Window{Opens: now.Add(-time.Hour), Closes: now.Add(m)}, nil},
		{"closes a minute after now", flex.Window{Opens: now.Add(-2 * m), Closes: now.Add(m)}, nil},
		{"closes at now", flex.Window{Opens: now.Add(-time.Hour), Closes: now}, flex.ErrInvalidWindow},
		{"closes before now", flex.Window{Opens: now.Add(-2 * time.Hour), Closes: now.Add(-time.Hour)}, flex.ErrInvalidWindow},
		{"seconds in the opening", flex.Window{Opens: now.Add(time.Second), Closes: now.Add(time.Hour)}, flex.ErrInvalidWindow},
		{"seconds in the closing", flex.Window{Opens: now, Closes: now.Add(time.Hour + time.Second)}, flex.ErrInvalidWindow},
		{"nanoseconds", flex.Window{Opens: now.Add(time.Nanosecond), Closes: now.Add(time.Hour)}, flex.ErrInvalidWindow},
		{"before the year 2000", flex.Window{Opens: time.Date(1999, 12, 31, 23, 0, 0, 0, time.UTC), Closes: time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC)}, flex.ErrInvalidWindow},
		{"after the year 2100", flex.Window{Opens: time.Date(2100, 12, 31, 23, 0, 0, 0, time.UTC), Closes: time.Date(2101, 1, 1, 1, 0, 0, 0, time.UTC)}, flex.ErrInvalidWindow},
	} {
		sh := flex.Shift{Site: "WH1", Start: tc.w.Closes.Add(time.Hour), End: tc.w.Closes.Add(9 * time.Hour)}
		_, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, tc.w, flex.ReasonOther, sh, gap3(), now)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestOpenYearBoundsAreInclusive(t *testing.T) {
	// 2000-01-01 00:00 is the first minute and 2100-12-31 23:59 the last the window may name; the closing is judged by
	// its year, so the first instant of 2101 is out.
	now2000 := time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC)
	w := flex.Window{Opens: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Closes: time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC)}
	sh := flex.Shift{Site: "WH1", Start: w.Closes, End: w.Closes.Add(8 * time.Hour)}
	if _, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, w, flex.ReasonOther, sh, gap3(), now2000); err != nil {
		t.Fatalf("a window opening on 2000-01-01: %v", err)
	}
	now2100 := time.Date(2100, 12, 30, 0, 0, 0, 0, time.UTC)
	w = flex.Window{Opens: time.Date(2100, 12, 31, 22, 0, 0, 0, time.UTC), Closes: time.Date(2100, 12, 31, 23, 59, 0, 0, time.UTC)}
	sh = flex.Shift{Site: "WH1", Start: w.Closes, End: w.Closes.Add(8 * time.Hour)}
	if _, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, w, flex.ReasonOther, sh, gap3(), now2100); err != nil {
		t.Fatalf("a window closing on 2100-12-31: %v", err)
	}
	w.Closes = time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, w, flex.ReasonOther, sh, gap3(), now2100); !errors.Is(err, flex.ErrInvalidWindow) {
		t.Fatalf("a window closing in 2101: %v", err)
	}
}

func TestOpenWindowEndsByTheShiftStartForAVETAndByItsEndForAVTO(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   flex.Kind
		closes time.Time
		want   error
	}{
		{"VET closing at the shift start", flex.KindVET, shiftStart, nil},
		{"VET closing a minute before the start", flex.KindVET, shiftStart.Add(-time.Minute), nil},
		{"VET closing a minute after the start", flex.KindVET, shiftStart.Add(time.Minute), flex.ErrWindowAfterShift},
		{"VET closing at the shift end", flex.KindVET, shiftEnd, flex.ErrWindowAfterShift},
		{"VTO closing at the shift end", flex.KindVTO, shiftEnd, nil},
		{"VTO closing after the start, before the end", flex.KindVTO, shiftStart.Add(time.Hour), nil},
		{"VTO closing a minute after the end", flex.KindVTO, shiftEnd.Add(time.Minute), flex.ErrWindowAfterShift},
	} {
		cov, reason := gap3(), flex.ReasonUnderstaffed
		if tc.kind == flex.KindVTO {
			cov, reason = surplus2(), flex.ReasonOverstaffed
		}
		w := flex.Window{Opens: now, Closes: tc.closes}
		_, err := flex.Open(id1, "WH1", shift, path, tc.kind, 1, w, reason, theShift(), cov, now)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// Two offers of one shift and path that follow each other: the first closes where the second opens. Windows that only touch
// do not overlap, so the offer that has ended refuses the instant the next one opens.
func TestAdjacentOffersShareNoInstant(t *testing.T) {
	first := flex.Window{Opens: now, Closes: now.Add(time.Hour)}
	second := flex.Window{Opens: now.Add(time.Hour), Closes: now.Add(2 * time.Hour)}
	a, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, first, flex.ReasonOther, theShift(), gap3(), now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, second, flex.ReasonOther, theShift(), gap3(), now)
	if err != nil {
		t.Fatal(err)
	}
	edge := now.Add(time.Hour)
	if _, err := a.Accept("A1", edge); !errors.Is(err, flex.ErrOutsideWindow) {
		t.Fatalf("the first offer at its closing instant: %v", err)
	}
	if _, err := b.Accept("A1", edge); err != nil {
		t.Fatalf("the second offer at its opening instant: %v", err)
	}
}

func TestOpenWindowAcrossAClockChangeIsMeasuredInElapsedTime(t *testing.T) {
	lisbon, err := time.LoadLocation("Europe/Lisbon")
	if err != nil {
		t.Skip("no zoneinfo")
	}
	// On 2027-03-28 the clocks of Lisbon go from 01:00 to 02:00 (at 01:00 UTC). A window from 00:00 to 03:00 local is two hours.
	opens := time.Date(2027, 3, 28, 0, 0, 0, 0, lisbon)
	closes := time.Date(2027, 3, 28, 3, 0, 0, 0, lisbon)
	if got := closes.Sub(opens); got != 2*time.Hour {
		t.Fatalf("the fixture is wrong: %v", got)
	}
	nowLocal := time.Date(2027, 3, 27, 12, 0, 0, 0, lisbon)
	sh := flex.Shift{Site: "WH1", Start: closes, End: closes.Add(8 * time.Hour)}
	o, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 2, flex.Window{Opens: opens, Closes: closes}, flex.ReasonOther, sh, gap3(), nowLocal)
	if err != nil {
		t.Fatal(err)
	}
	if o.Window().Minutes() != 120 {
		t.Fatalf("minutes = %d", o.Window().Minutes())
	}
	// 00:59 UTC is 00:59 local, inside; 02:00 UTC is 03:00 local, the closing, outside.
	if _, err := o.Accept("A1", time.Date(2027, 3, 28, 0, 59, 0, 0, time.UTC)); err != nil {
		t.Fatalf("inside the window: %v", err)
	}
	if _, err := o.Accept("A2", time.Date(2027, 3, 28, 2, 0, 0, 0, time.UTC)); !errors.Is(err, flex.ErrOutsideWindow) {
		t.Fatalf("at the closing: %v", err)
	}
}

func TestOpenRefusesWhatTheShiftForbids(t *testing.T) {
	cancelled := theShift()
	cancelled.Cancelled = true
	other := theShift()
	other.Site = "WH2"
	for _, tc := range []struct {
		name string
		sh   flex.Shift
		want error
	}{
		{"a cancelled shift", cancelled, flex.ErrShiftCancelled},
		{"a shift of another site", other, flex.ErrSiteMismatch},
	} {
		_, err := flex.Open(id1, "WH1", shift, path, flex.KindVET, 1, window(0, 24), flex.ReasonOther, tc.sh, gap3(), now)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestOpenRefusesBadValuesInTheOrderOfTheFields(t *testing.T) {
	zero := time.Time{}
	for _, tc := range []struct {
		name   string
		id     flex.Id
		site   shared.SiteCode
		shift  shared.ScheduledShiftId
		path   shared.QualificationName
		kind   flex.Kind
		reason flex.Reason
		now    time.Time
		want   error
	}{
		{"id", "x", "WH1", shift, path, flex.KindVET, flex.ReasonOther, now, flex.ErrInvalidId},
		{"site", id1, "", shift, path, flex.KindVET, flex.ReasonOther, now, shared.ErrInvalidSiteCode},
		{"shift", id1, "WH1", "x", path, flex.KindVET, flex.ReasonOther, now, shared.ErrInvalidScheduledShiftId},
		{"path", id1, "WH1", shift, "", flex.KindVET, flex.ReasonOther, now, shared.ErrInvalidQualificationName},
		{"kind", id1, "WH1", shift, path, "vet", flex.ReasonOther, now, flex.ErrInvalidKind},
		{"reason of the other kind", id1, "WH1", shift, path, flex.KindVET, flex.ReasonLowVolume, now, flex.ErrInvalidReason},
		{"free text reason", id1, "WH1", shift, path, flex.KindVET, "Sick", now, flex.ErrInvalidReason},
		{"zero now", id1, "WH1", shift, path, flex.KindVET, flex.ReasonOther, zero, flex.ErrInvalidInstant},
	} {
		_, err := flex.Open(tc.id, tc.site, tc.shift, tc.path, tc.kind, 1, window(0, 24), tc.reason, theShift(), gap3(), tc.now)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestEveryReasonOfTheListIsAcceptedForItsKindAndNoOtherKind(t *testing.T) {
	want := map[flex.Kind][]flex.Reason{
		flex.KindVET: {flex.ReasonUnderstaffed, flex.ReasonAbsences, flex.ReasonDemandSpike, flex.ReasonPlanChange, flex.ReasonOther},
		flex.KindVTO: {flex.ReasonOverstaffed, flex.ReasonLowVolume, flex.ReasonPlanChange, flex.ReasonOther},
	}
	for kind, reasons := range want {
		if got := flex.ReasonsFor(kind); !slices.Equal(got, reasons) {
			t.Fatalf("%s: reasons = %v, want %v", kind, got, reasons)
		}
		for _, r := range allReasons {
			assertParsesOnlyWhenListed(t, kind, r, slices.Contains(reasons, r))
		}
	}
	if flex.ReasonsFor("") != nil {
		t.Error("a kind that is not one has no reasons")
	}
	if _, err := flex.ParseReason(flex.KindVET, " OTHER"); !errors.Is(err, flex.ErrInvalidReason) {
		t.Errorf("a code is read exactly as written: %v", err)
	}
	if _, err := flex.ParseKind("VET "); !errors.Is(err, flex.ErrInvalidKind) {
		t.Errorf("a kind is read exactly as written: %v", err)
	}
	if k, err := flex.ParseKind("VTO"); err != nil || k != flex.KindVTO {
		t.Errorf("kind = %q, %v", k, err)
	}
}

var allReasons = []flex.Reason{flex.ReasonUnderstaffed, flex.ReasonAbsences, flex.ReasonDemandSpike, flex.ReasonOverstaffed, flex.ReasonLowVolume, flex.ReasonPlanChange, flex.ReasonOther}

// assertParsesOnlyWhenListed holds ParseReason to the list of the kind: a listed code parses to itself and no other does.
func assertParsesOnlyWhenListed(t *testing.T, kind flex.Kind, r flex.Reason, listed bool) {
	t.Helper()
	parsed, err := flex.ParseReason(kind, string(r))
	if listed != (err == nil) {
		t.Errorf("%s %s: parsed %q, %v, listed %v", kind, r, parsed, err, listed)
	}
	if err == nil && (parsed != r || parsed.String() != string(r)) {
		t.Errorf("%s %s: parsed %q", kind, r, parsed)
	}
}

func TestIdsAndStatesAreChecked(t *testing.T) {
	if _, err := flex.NewId("0194F5A0-7C3E-7A11-8B22-3C4D5E6F7A81"); !errors.Is(err, flex.ErrInvalidId) {
		t.Fatalf("an upper case id: %v", err)
	}
	if id, err := flex.NewId(string(id1)); err != nil || id != id1 || id.String() != string(id1) || !id.Valid() {
		t.Fatalf("id = %q, %v", id, err)
	}
	for _, s := range []flex.State{flex.StateOpen, flex.StateFilled, flex.StateClosed} {
		if !s.Valid() {
			t.Errorf("%s is a state", s)
		}
	}
	if flex.State("open").Valid() || flex.State("").Valid() {
		t.Error("a state is read exactly")
	}
	if flex.Kind("").Valid() || !flex.KindVET.Valid() || !flex.KindVTO.Valid() {
		t.Error("kinds")
	}
}
