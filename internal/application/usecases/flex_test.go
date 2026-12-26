package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func TestOpenAVETNeedsAnOpenGapAndCapsTheHeadsAtIt(t *testing.T) {
	f := newFlexEnv(t)
	// no plan names the shift: no gap
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vet(f.sh["mon"], 1)); !errors.Is(err, flex.ErrNoGap) {
		t.Fatalf("with no plan: %v", err)
	}
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1") // 3 required, 1 published: a gap of 2
	if row := f.coverageRow(f.sh["mon"]); row.Gap != 2 {
		t.Fatalf("coverage = %+v", row)
	}
	var capErr *flex.HeadsAboveCapError
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vet(f.sh["mon"], 3)); !errors.As(err, &capErr) || capErr.Cap != 2 {
		t.Fatalf("3 heads on a gap of 2: %v", err)
	}
	before := len(f.store.EventNames())
	v := f.open(f.vet(f.sh["mon"], 2))
	if _, err := flex.NewId(v.Id); err != nil || v.Site != "WH1" || v.ShiftId != f.sh["mon"] || v.Path != "PICK" || v.Kind != "VET" || v.HeadsOffered != 2 || v.HeadsAccepted != 0 ||
		v.State != "OPEN" || v.Version != 1 || v.ReasonCode != "UNDERSTAFFED" || v.OpensAt != f.at(0) || v.ClosesAt != f.at(24) || v.CloseReason != "" || v.ClosedAt != "" {
		t.Fatalf("view = %+v", v)
	}
	names := f.store.EventNames()[before:]
	if len(names) != 1 || names[0] != "FlexOfferOpened" {
		t.Fatalf("events = %v", names)
	}
	if got := f.get(v.Id); got.FlexOfferView != v || len(got.Acceptances) != 0 {
		t.Fatalf("stored = %+v", got)
	}
}

func TestOpenAVTONeedsASurplusAndCapsTheHeadsAtIt(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 1, 1)
	f.published(f.sh["mon"], "A1")
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vto(f.sh["mon"], 1)); !errors.Is(err, flex.ErrNoSurplus) {
		t.Fatalf("on a roster that is exactly full: %v", err)
	}
	if _, err := f.assign(ref, "A2", f.sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.assign(ref, "A3", f.sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vto(f.sh["mon"], 3)); !errors.Is(err, flex.ErrHeadsAboveCap) {
		t.Fatalf("3 heads on a surplus of 2: %v", err)
	}
	v := f.open(f.vto(f.sh["mon"], 2))
	if v.Kind != "VTO" || v.HeadsOffered != 2 || v.ReasonCode != "OVERSTAFFED" {
		t.Fatalf("view = %+v", v)
	}
}

func TestOpenRefusesWhatItCannotJudge(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	bad := func(edit func(c *usecases.OpenFlexOfferCmd)) usecases.OpenFlexOfferCmd {
		c := f.vet(f.sh["mon"], 1)
		edit(&c)
		return c
	}
	for name, tc := range map[string]struct {
		cmd  usecases.OpenFlexOfferCmd
		want error
	}{
		"unknown shift":     {bad(func(c *usecases.OpenFlexOfferCmd) { c.ScheduledShiftId = string(memory.SeqId(999)) }), ports.ErrNotFound},
		"bad shift id":      {bad(func(c *usecases.OpenFlexOfferCmd) { c.ScheduledShiftId = "x" }), nil},
		"bad kind":          {bad(func(c *usecases.OpenFlexOfferCmd) { c.Kind = "vet" }), flex.ErrInvalidKind},
		"reason of a VTO":   {bad(func(c *usecases.OpenFlexOfferCmd) { c.Reason = "LOW_VOLUME" }), flex.ErrInvalidReason},
		"another site":      {bad(func(c *usecases.OpenFlexOfferCmd) { c.Site = "WH2" }), flex.ErrSiteMismatch},
		"unreadable opens":  {bad(func(c *usecases.OpenFlexOfferCmd) { c.OpensAt = "tomorrow" }), flex.ErrInvalidWindow},
		"unreadable closes": {bad(func(c *usecases.OpenFlexOfferCmd) { c.ClosesAt = "" }), flex.ErrInvalidWindow},
		"closing after the start": {bad(func(c *usecases.OpenFlexOfferCmd) {
			c.ClosesAt = time.Date(2026, 12, 28, 8, 1, 0, 0, time.UTC).Format(time.RFC3339)
		}), flex.ErrWindowAfterShift},
		"0 heads":    {bad(func(c *usecases.OpenFlexOfferCmd) { c.Heads = 0 }), flex.ErrInvalidHeads},
		"empty path": {bad(func(c *usecases.OpenFlexOfferCmd) { c.Path = "" }), nil},
		"empty site": {bad(func(c *usecases.OpenFlexOfferCmd) { c.Site = "" }), nil},
	} {
		before := f.fingerprint()
		_, err := f.flex.OpenFlexOffer(context.Background(), tc.cmd)
		if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
		if f.fingerprint() != before {
			t.Errorf("%s: a refusal changed the store", name)
		}
	}
	// a cancelled shift
	if _, err := f.cal.CancelShift(context.Background(), f.sh["tue"], "WEATHER"); err != nil {
		t.Fatal(err)
	}
	f.plan(f.sh["tue"], 2, 1)
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vet(f.sh["tue"], 1)); !errors.Is(err, flex.ErrShiftCancelled) {
		t.Fatalf("on a cancelled shift: %v", err)
	}
}

func TestAVETAcceptanceBecomesAnAssignmentOfThePublishedSchedule(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	f.clock.Advance(time.Hour)
	before := len(f.store.EventNames())

	got := f.mustAccept(offer.Id, "A2")
	if got.Replayed || got.HeadsAccepted != 1 || got.State != "OPEN" || got.Version != 2 || len(got.Acceptances) != 1 || got.Acceptances[0].AssociateId != "A2" ||
		got.Acceptances[0].AcceptedAt != f.clock.Now().Format(time.RFC3339) {
		t.Fatalf("answer = %+v", got)
	}
	// the associate is on the published schedule of the shift, for the path
	sc, err := f.svc.GetSchedule(context.Background(), ref)
	must(t, err)
	found := false
	for _, a := range sc.Assignments {
		found = found || (a.AssociateId == "A2" && a.ScheduledShiftId == f.sh["mon"] && a.IntendedPath == "PICK")
	}
	if !found || sc.Status != "PUBLISHED" {
		t.Fatalf("schedule = %+v", sc)
	}
	if row := f.coverageRow(f.sh["mon"]); row.Gap != 1 || row.Published != 2 {
		t.Fatalf("coverage = %+v", row)
	}
	names := f.store.EventNames()[before:]
	if len(names) != 3 || names[0] != "AssociateScheduled" || names[1] != "CoverageGapDetected" || names[2] != "FlexOfferAccepted" {
		t.Fatalf("events = %v", names)
	}

	// the second head fills the offer and closes the gap
	got = f.mustAccept(offer.Id, "A3")
	if got.State != "FILLED" || got.CloseReason != "FILLED" || got.HeadsAccepted != 2 || got.Version != 4 {
		t.Fatalf("answer = %+v", got)
	}
	if row := f.coverageRow(f.sh["mon"]); row.Gap != 0 || row.Published != 3 {
		t.Fatalf("coverage = %+v", row)
	}
	evs := f.flexEvents()
	if len(evs) != 4 {
		t.Fatalf("events = %+v", evs)
	}
	last := evs[3].(flex.FlexOfferClosed)
	if last.Reason != flex.CloseFilled || last.Version != 4 || last.HeadsAccepted != 2 || last.Kind != flex.KindVET || last.Site != "WH1" || last.OfferId.String() != offer.Id {
		t.Fatalf("last = %+v", last)
	}
	// the gap closed by the acceptance is announced once, and the fill is not a second closure of the offer
	n := 0
	for _, ev := range f.flexEvents() {
		if _, ok := ev.(flex.FlexOfferClosed); ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d closures", n)
	}
}

func TestAnAcceptanceThatClosesTheGapBeforeTheOfferFillsClosesTheRest(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	// a planner assigns one head by hand: the gap is 1 and the offer, for 2, still stands
	if _, err := f.assign(ref, "A2", f.sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if got := f.get(offer.Id); got.State != "OPEN" {
		t.Fatalf("offer = %+v", got)
	}
	got := f.mustAccept(offer.Id, "A3")
	if got.State != "CLOSED" || got.CloseReason != "GAP_CLOSED" || got.HeadsAccepted != 1 || got.Version != 3 {
		t.Fatalf("answer = %+v", got)
	}
	names := f.flexNames()
	if len(names) != 3 || names[1] != "FlexOfferAccepted" || names[2] != "FlexOfferClosed" {
		t.Fatalf("events = %v", names)
	}
}

func TestARefusedAcceptanceReturnsTheRosterRuleAndLeavesTheOfferAlone(t *testing.T) {
	f := newFlexEnv(t)
	f.person("NOQUAL", "WH1")
	f.plan(f.sh["mon"], 5, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 3))
	// A4 is on the other shift of that day, which overlaps
	if _, err := f.assign(ref, "A4", f.sh["mon-late"], ""); err != nil {
		t.Fatal(err)
	}
	// and approved time off at ANOTHER site
	off := usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: f.store.TimeOff(), Roster: f.store.Roster(), UoW: f.store, Clock: f.clock, Ids: memory.NewSeqIds(), Events: f.store})
	req, err := off.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{Site: "WH2", AssociateId: "A3", Reason: "FAMILY", Zone: "UTC", FromDate: "2026-12-28", ToDate: "2026-12-28"})
	must(t, err)
	_, err = off.ApproveTimeOff(context.Background(), req.Id)
	must(t, err)

	for name, tc := range map[string]struct {
		who  string
		want error
	}{
		"no qualification":         {"NOQUAL", schedule.ErrQualificationMissing},
		"another home site":        {"FOREIGN", schedule.ErrHomeSiteMismatch},
		"no profile":               {"GHOST", schedule.ErrNoProfile},
		"double booked":            {"A4", schedule.ErrDoubleBooked},
		"time off at another site": {"A3", schedule.ErrAssignmentInsideTimeOff},
		"already on the shift":     {"A1", schedule.ErrAlreadyAssigned},
	} {
		before := f.fingerprint()
		_, err := f.accept(offer.Id, tc.who)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
		if f.fingerprint() != before {
			t.Errorf("%s: a refused acceptance changed the store", name)
		}
		if got := f.get(offer.Id); got.HeadsAccepted != 0 || got.Version != 1 || got.State != "OPEN" {
			t.Errorf("%s: offer = %+v", name, got.FlexOfferView)
		}
	}
	if len(f.flexNames()) != 1 {
		t.Fatalf("events = %v", f.flexNames())
	}
	// time off ends where the shift may begin: cancelling the request lets A3 in
	_, err = off.CancelTimeOff(context.Background(), req.Id)
	must(t, err)
	f.mustAccept(offer.Id, "A3")
	var _ = timeoff.ErrIllegalTransition
}

func TestAReplayIsTheSameAnswerAndNeverASecondHead(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 4, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 3))
	first := f.mustAccept(offer.Id, "A2")
	before := f.fingerprint()
	for range 3 {
		again := f.mustAccept(offer.Id, "A2")
		if !again.Replayed || again.HeadsAccepted != 1 || again.Version != first.Version {
			t.Fatalf("replay = %+v", again)
		}
	}
	if f.fingerprint() != before {
		t.Fatal("a replay changed the store")
	}
	// after the offer ended, by a withdrawal, a replay is still the answer for the associate who holds a head
	if _, err := f.flex.CloseFlexOffer(context.Background(), offer.Id); err != nil {
		t.Fatal(err)
	}
	again := f.mustAccept(offer.Id, "A2")
	if !again.Replayed || again.State != "CLOSED" {
		t.Fatalf("replay on a closed offer = %+v", again)
	}
	// while another associate meets the closed offer
	if _, err := f.accept(offer.Id, "A3"); !errors.Is(err, flex.ErrIllegalTransition) {
		t.Fatalf("a closed offer: %v", err)
	}
}

func TestTwoAssociatesRaceForTheLastHead(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 2, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 1))
	f.mustAccept(offer.Id, "A2")
	before := f.fingerprint()
	if _, err := f.accept(offer.Id, "A3"); !errors.Is(err, flex.ErrIllegalTransition) {
		t.Fatalf("the loser: %v", err)
	}
	if f.fingerprint() != before {
		t.Fatal("the loser changed the store")
	}
	sc, _ := f.svc.GetSchedule(context.Background(), ref)
	for _, a := range sc.Assignments {
		if a.AssociateId == "A3" {
			t.Fatalf("the loser was assigned: %+v", a)
		}
	}
}

func TestAcceptanceNeedsAPublishedScheduleAndTheWindow(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	f.clock.Set(t0.Add(25 * time.Hour)) // past the closing
	if _, err := f.accept(offer.Id, "A2"); !errors.Is(err, flex.ErrOutsideWindow) {
		t.Fatalf("after the window: %v", err)
	}
	if _, err := f.accept(string(memory.SeqFlexOfferId(77)), "A2"); !errors.Is(err, usecases.ErrFlexOfferNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("an offer that does not exist: %v", err)
	}
	if _, err := f.accept("x", "A2"); !errors.Is(err, flex.ErrInvalidId) {
		t.Fatalf("a bad id: %v", err)
	}
	if _, err := f.accept(offer.Id, ""); err == nil {
		t.Fatal("an empty associate")
	}
	// a shift on a day no schedule holds
	other := f.shift("WH1", "FAR", "2027-02-01", "08:00", "16:00")
	f.clock.Set(time.Date(2027, 1, 28, 0, 0, 0, 0, time.UTC))
	f.plan(other, 2, 1)
	far := f.vet(other, 1)
	far.OpensAt, far.ClosesAt = f.clock.Now().Format(time.RFC3339), f.clock.Now().Add(24*time.Hour).Format(time.RFC3339)
	farOffer := f.open(far)
	if _, err := f.accept(farOffer.Id, "A2"); !errors.Is(err, flex.ErrScheduleNotPublished) {
		t.Fatalf("with no schedule: %v", err)
	}
}

func TestADraftScheduleTakesNoAcceptance(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	other := usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2027-01-17"}
	f.open2(other)
	sh2 := f.shift("WH2", "WH2MON", "2026-12-28", "08:00", "16:00")
	f.person("B1", "WH2")
	f.qualify("B1", "PICK", "2026-01-01", "")
	f.planSite("WH2", sh2, 2)
	cmd := f.vet(sh2, 1)
	cmd.Site = "WH2"
	offer := f.open(cmd)
	if _, err := f.accept(offer.Id, "B1"); !errors.Is(err, flex.ErrScheduleNotPublished) {
		t.Fatalf("a draft: %v", err)
	}
}

func (e *senv) open2(r usecases.ScheduleRef) { e.open(r) }

func TestAVTOAcceptanceRemovesTheAssignmentAndIsALateChangeInsideTheNotice(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 1, 1)
	f.published(f.sh["mon"], "A1", "A2", "A3")
	cmd := f.vto(f.sh["mon"], 2)
	cmd.OpensAt, cmd.ClosesAt = f.at(48), f.at(96)
	offer := f.open(cmd)
	// the shift is Monday 2026-12-28 08:00 and the notice is 7 days: on the 22nd it is inside it
	f.clock.Set(t0.Add(50 * time.Hour))
	before := len(f.store.EventNames())
	got := f.mustAccept(offer.Id, "A2")
	if got.HeadsAccepted != 1 || got.State != "OPEN" {
		t.Fatalf("answer = %+v", got)
	}
	sc, _ := f.svc.GetSchedule(context.Background(), ref)
	for _, a := range sc.Assignments {
		if a.AssociateId == "A2" {
			t.Fatalf("A2 is still assigned: %+v", a)
		}
	}
	if sc.LateChanges != 1 {
		t.Fatalf("late changes = %d", sc.LateChanges)
	}
	var unsch schedule.AssociateUnscheduled
	for _, ev := range f.store.Appended()[before:] {
		if u, ok := ev.(schedule.AssociateUnscheduled); ok {
			unsch = u
		}
	}
	if unsch.AssociateId != "A2" || !unsch.Late || unsch.IntendedPath != "PICK" {
		t.Fatalf("unscheduled = %+v", unsch)
	}
	// the surplus fell to 1; the second head takes the last of it and fills the offer
	got = f.mustAccept(offer.Id, "A3")
	if got.State != "FILLED" || got.Version != 4 {
		t.Fatalf("answer = %+v", got)
	}
	if row := f.coverageRow(f.sh["mon"]); row.Published != 1 || row.Gap != 0 {
		t.Fatalf("coverage = %+v", row)
	}
}

func TestAVTOAcceptanceByAnAssociateWhoIsNotScheduledThereIsRefused(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 1, 1)
	f.published(f.sh["mon"], "A1", "A2")
	// A3 holds the other shift, and A4 the same shift for no path
	if _, err := f.assign(ref, "A3", f.sh["tue"], "PICK"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.assign(ref, "A4", f.sh["mon"], ""); err != nil {
		t.Fatal(err)
	}
	offer := f.open(f.vto(f.sh["mon"], 1))
	for _, who := range []string{"A3", "A4", "GHOST"} {
		before := f.fingerprint()
		if _, err := f.accept(offer.Id, who); !errors.Is(err, flex.ErrNotScheduled) {
			t.Errorf("%s: %v", who, err)
		}
		if f.fingerprint() != before {
			t.Errorf("%s: a refusal changed the store", who)
		}
	}
}

func TestAVTOClosesWhenTheSurplusIsGone(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 1, 1)
	f.published(f.sh["mon"], "A1", "A2", "A3")
	offer := f.open(f.vto(f.sh["mon"], 2))
	// a planner removes one head: the surplus is 1, the offer for 2 stands
	if _, err := f.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A3", ScheduledShiftId: f.sh["mon"]}); err != nil {
		t.Fatal(err)
	}
	if got := f.get(offer.Id); got.State != "OPEN" {
		t.Fatalf("offer = %+v", got)
	}
	// and the other: the surplus is gone
	if _, err := f.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: f.sh["mon"]}); err != nil {
		t.Fatal(err)
	}
	got := f.get(offer.Id)
	if got.State != "CLOSED" || got.CloseReason != "SURPLUS_GONE" || got.Version != 2 {
		t.Fatalf("offer = %+v", got)
	}
	closed := f.flexEvents()[1].(flex.FlexOfferClosed)
	if closed.Reason != flex.CloseSurplusGone || closed.HeadsAccepted != 0 {
		t.Fatalf("event = %+v", closed)
	}
}

func TestAPlannerAssigningTheLastHeadClosesTheVETInTheSameUnit(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 2, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 1))
	before := len(f.store.EventNames())
	if _, err := f.assign(ref, "A2", f.sh["mon"], "PICK"); err != nil {
		t.Fatal(err)
	}
	got := f.get(offer.Id)
	if got.State != "CLOSED" || got.CloseReason != "GAP_CLOSED" || got.Version != 2 {
		t.Fatalf("offer = %+v", got)
	}
	names := f.store.EventNames()[before:]
	if len(names) != 3 || names[0] != "AssociateScheduled" || names[1] != "CoverageGapDetected" || names[2] != "FlexOfferClosed" {
		t.Fatalf("events = %v", names)
	}
}

func TestAPublicationAndAPlanMoveTheOffersToo(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	// the plan falls to what the roster already holds: no gap, the offer goes
	f.plan(f.sh["mon"], 1, 2)
	got := f.get(offer.Id)
	if got.State != "CLOSED" || got.CloseReason != "GAP_CLOSED" {
		t.Fatalf("offer = %+v", got)
	}
	// a plan that rises again opens the gap; the closed offer stays closed and a new one can be made
	f.plan(f.sh["mon"], 4, 3)
	if got := f.get(offer.Id); got.State != "CLOSED" {
		t.Fatalf("offer = %+v", got)
	}
	second := f.open(f.vet(f.sh["mon"], 3))
	if second.Id == offer.Id || second.State != "OPEN" {
		t.Fatalf("second = %+v", second)
	}
}

func TestACancelledShiftClosesItsOffersOfEveryPath(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["tue"], 3, 1)
	f.published(f.sh["tue"], "A1")
	a := f.open(f.vet(f.sh["tue"], 1))
	other := f.vet(f.sh["tue"], 1)
	other.Path = "PACK"
	f.planPath(f.sh["tue"], "PACK", 2, 1)
	b := f.open(other)
	before := len(f.store.EventNames())
	if _, err := f.cal.CancelShift(context.Background(), f.sh["tue"], "WEATHER"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.Id, b.Id} {
		got := f.get(id)
		if got.State != "CLOSED" || got.CloseReason != "SHIFT_CANCELLED" || got.Version != 2 {
			t.Fatalf("offer %s = %+v", id, got.FlexOfferView)
		}
	}
	names := f.store.EventNames()[before:]
	if len(names) != 3 || names[0] != "FlexOfferClosed" || names[1] != "FlexOfferClosed" || names[2] != "ShiftCancelled" {
		t.Fatalf("events = %v", names)
	}
}

func TestACancellationThatFailsClosesNothing(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["tue"], 3, 1)
	f.published(f.sh["tue"], "A1")
	offer := f.open(f.vet(f.sh["tue"], 1))
	if _, err := f.cal.CancelShift(context.Background(), f.sh["tue"], "x"); err == nil {
		t.Fatal("a reason of one character")
	}
	if got := f.get(offer.Id); got.State != "OPEN" {
		t.Fatalf("offer = %+v", got)
	}
}

func TestCloseWithdrawsAnOfferOnceAndRaisesOneEvent(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	got, err := f.flex.CloseFlexOffer(context.Background(), offer.Id)
	must(t, err)
	if got.State != "CLOSED" || got.CloseReason != "WITHDRAWN" || got.Version != 2 || got.ClosedAt != f.clock.Now().Format(time.RFC3339) {
		t.Fatalf("closed = %+v", got)
	}
	if names := f.flexNames(); len(names) != 2 || names[1] != "FlexOfferClosed" {
		t.Fatalf("events = %v", names)
	}
	before := f.fingerprint()
	if _, err := f.flex.CloseFlexOffer(context.Background(), offer.Id); !errors.Is(err, flex.ErrIllegalTransition) {
		t.Fatalf("closing twice: %v", err)
	}
	if f.fingerprint() != before {
		t.Fatal("a refusal changed the store")
	}
	if _, err := f.flex.CloseFlexOffer(context.Background(), string(memory.SeqFlexOfferId(9))); !errors.Is(err, usecases.ErrFlexOfferNotFound) {
		t.Fatalf("a missing offer: %v", err)
	}
	if _, err := f.flex.CloseFlexOffer(context.Background(), "x"); !errors.Is(err, flex.ErrInvalidId) {
		t.Fatalf("a bad id: %v", err)
	}
	// after the window it is WINDOW_ENDED
	other := f.open(f.vet(f.sh["mon"], 1))
	f.clock.Set(t0.Add(30 * time.Hour))
	got, err = f.flex.CloseFlexOffer(context.Background(), other.Id)
	must(t, err)
	if got.CloseReason != "WINDOW_ENDED" {
		t.Fatalf("closed = %+v", got)
	}
}

func TestAnOfferWhoseWindowIsOverNoLongerKeepsTheKeyFromTheNextOne(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	first := f.open(f.vet(f.sh["mon"], 1))
	// while it stands, a second offer of the key is refused
	if _, err := f.flex.OpenFlexOffer(context.Background(), f.vet(f.sh["mon"], 1)); !errors.Is(err, flex.ErrOpenOfferExists) {
		t.Fatalf("a second open offer: %v", err)
	}
	f.clock.Set(t0.Add(25 * time.Hour))
	cmd := f.vet(f.sh["mon"], 1)
	cmd.OpensAt, cmd.ClosesAt = f.at(25), f.at(30)
	second := f.open(cmd)
	got := f.get(first.Id)
	if got.State != "CLOSED" || got.CloseReason != "WINDOW_ENDED" || second.State != "OPEN" {
		t.Fatalf("first = %+v, second = %+v", got, second)
	}
	names := f.flexNames()
	if len(names) != 3 || names[1] != "FlexOfferClosed" || names[2] != "FlexOfferOpened" {
		t.Fatalf("events = %v", names)
	}
}

func TestListFiltersAndPagesInByteOrder(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 8, 1)
	f.plan(f.sh["tue"], 8, 1)
	f.published(f.sh["mon"], "A1")
	if _, err := f.assign(ref, "A1", f.sh["tue"], "PICK"); err != nil {
		t.Fatal(err)
	}
	a := f.open(f.vet(f.sh["mon"], 1))
	b := f.open(f.vet(f.sh["tue"], 2))
	if _, err := f.flex.CloseFlexOffer(context.Background(), b.Id); err != nil {
		t.Fatal(err)
	}
	c := f.open(f.vet(f.sh["tue"], 3))
	list := func(q usecases.FlexQuery) []string {
		page, err := f.flex.ListFlexOffers(context.Background(), q)
		must(t, err)
		var ids []string
		for _, v := range page.Items {
			ids = append(ids, v.Id)
		}
		return ids
	}
	if got := list(usecases.FlexQuery{}); len(got) != 3 {
		t.Fatalf("all = %v", got)
	}
	if got := list(usecases.FlexQuery{State: "OPEN"}); len(got) != 2 {
		t.Fatalf("open = %v", got)
	}
	if got := list(usecases.FlexQuery{ScheduledShiftId: f.sh["mon"]}); len(got) != 1 || got[0] != a.Id {
		t.Fatalf("by shift = %v", got)
	}
	if got := list(usecases.FlexQuery{Kind: "VTO"}); len(got) != 0 {
		t.Fatalf("VTO = %v", got)
	}
	if got := list(usecases.FlexQuery{Site: "WH1", Path: "PICK", Kind: "VET", State: "CLOSED"}); len(got) != 1 || got[0] != b.Id {
		t.Fatalf("closed = %v", got)
	}
	// paging: one at a time, in the byte order of (site, shift, path, id)
	var seen []string
	cursor := ""
	for range 5 {
		page, err := f.flex.ListFlexOffers(context.Background(), usecases.FlexQuery{Limit: 1, Cursor: cursor})
		must(t, err)
		for _, v := range page.Items {
			seen = append(seen, v.Id)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != 3 || seen[0] != a.Id || seen[1] != b.Id || seen[2] != c.Id {
		t.Fatalf("paged = %v, want %v", seen, []string{a.Id, b.Id, c.Id})
	}
	for _, q := range []usecases.FlexQuery{{Kind: "vet"}, {State: "done"}, {Limit: 501}, {Cursor: "x"}, {Site: ""}, {ScheduledShiftId: "x"}} {
		if q.Site == "" && q.Kind == "" && q.State == "" && q.Limit == 0 && q.Cursor == "" && q.ScheduledShiftId == "" {
			continue
		}
		if _, err := f.flex.ListFlexOffers(context.Background(), q); err == nil {
			t.Errorf("%+v was accepted", q)
		}
	}
}

func TestNoWageCostOrPerformanceFieldIsInAnOfferView(t *testing.T) {
	f := newFlexEnv(t)
	f.plan(f.sh["mon"], 3, 1)
	f.published(f.sh["mon"], "A1")
	offer := f.open(f.vet(f.sh["mon"], 2))
	v := f.mustAccept(offer.Id, "A2")
	for _, name := range fieldNames(v) {
		for _, banned := range []string{"wage", "pay", "cost", "salary", "score", "performance", "rate", "adherence"} {
			if containsFold(name, banned) {
				t.Errorf("the view has a field %q", name)
			}
		}
	}
}
