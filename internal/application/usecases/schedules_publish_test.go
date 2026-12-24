package usecases_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func (e *senv) newEvents(since int) []string { return e.store.EventNames()[since:] }

func TestPublishRaisesThePublicationThenOneEventPerAssignmentAtTheSameVersion(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	e.mustAssign(ref, "A2", sh["tue"])
	since := len(e.store.EventNames())
	reads := e.clock.reads
	v, err := e.publish(ref)
	must(t, err)
	if v.Status != "PUBLISHED" || v.Version != 4 || v.PublishedAt != "2026-12-20T12:00:00Z" || v.AssignmentCount != 2 || v.LateChanges != 0 {
		t.Fatalf("view = %+v", v)
	}
	if e.clock.reads != reads+1 {
		t.Fatalf("clock reads %d", e.clock.reads-reads)
	}
	if got, want := e.newEvents(since), []string{"SchedulePublished", "AssociateScheduled", "AssociateScheduled"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	evs := e.store.Appended()[since:]
	pub := evs[0].(schedule.SchedulePublished)
	first, second := evs[1].(schedule.AssociateScheduled), evs[2].(schedule.AssociateScheduled)
	if pub.Version != 4 || pub.AssignmentCount != 2 {
		t.Fatalf("publication = %+v", pub)
	}
	for _, ev := range []schedule.AssociateScheduled{first, second} {
		if ev.Version != 4 || ev.Late {
			t.Fatalf("assignment event = %+v", ev)
		}
	}
	if first.AssociateId != "A1" || second.AssociateId != "A2" {
		t.Fatalf("assignment events are not in the order of the roster: %v %v", first.AssociateId, second.AssociateId)
	}
}

func TestPublishingAnEmptyScheduleRaisesOnlyThePublication(t *testing.T) {
	e, _ := ready(t)
	since := len(e.store.EventNames())
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	if got := e.newEvents(since); !slices.Equal(got, []string{"SchedulePublished"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestPublishIsAllOrNothingAndListsEveryViolation(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	e.mustAssign(ref, "A2", sh["tue"])
	// Between the draft and the publication the world moved: A1 lost the profile's home site match is not possible, so the
	// calendar cancels a shift and the policy tightens the rest of everybody.
	if _, err := e.cal.CancelShift(context.Background(), sh["mon"], "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	e.avail.blocked["A2"] = []schedule.Window{{Start: mustTime(t, "2026-12-29T00:00:00Z"), End: mustTime(t, "2026-12-30T00:00:00Z")}}
	before := e.fingerprint()
	_, err := e.publish(ref)
	if !errors.Is(err, schedule.ErrNotPublishable) {
		t.Fatalf("err = %v", err)
	}
	np, ok := schedule.AsNotPublishable(err)
	if !ok || np.Total != 2 || len(np.Violations) != 2 {
		t.Fatalf("violations = %+v", np)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused publication changed the store or raised events")
	}
	got, err := e.svc.GetSchedule(context.Background(), ref)
	must(t, err)
	if got.Status != "DRAFT" || got.Version != 3 {
		t.Fatalf("stored = %+v", got)
	}
}

func TestPublishOfAPublishedScheduleIsRefused(t *testing.T) {
	e, _ := ready(t)
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	before := e.fingerprint()
	if _, err := e.publish(ref); !errors.Is(err, schedule.ErrAlreadyPublished) {
		t.Fatalf("err = %v", err)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused publication changed the store")
	}
	if _, err := e.publish(usecases.ScheduleRef{Site: "WH1", From: "2027-06-01", To: "2027-06-07"}); !errors.Is(err, usecases.ErrScheduleNotFound) {
		t.Fatalf("a missing schedule: %v", err)
	}
}

// Rest, the week and the days in a row are judged across schedules: the associate's work in the schedule of the
// neighbouring period counts.
func TestRulesAreJudgedAcrossTheSchedulesOfNeighbouringPeriods(t *testing.T) {
	e, _ := ready(t)
	prev := usecases.ScheduleRef{Site: "WH1", From: "2026-12-14", To: "2026-12-20"}
	e.open(prev)
	late := e.shift("WH1", "LATE", "2026-12-20", "20:00", "04:00")
	early := e.shift("WH1", "EARLY", "2026-12-21", "08:00", "16:00")
	fine := e.shift("WH1", "FINE", "2026-12-22", "08:00", "16:00")
	e.mustAssign(prev, "A1", late)
	if _, err := e.assign(ref, "A1", early, ""); !errors.Is(err, schedule.ErrRestRule) {
		t.Fatalf("rest across the boundary: %v", err)
	}
	if _, err := e.assign(ref, "A1", fine, ""); err != nil {
		t.Fatalf("a day with enough rest: %v", err)
	}
}

func TestDaysInARowAndWeeklyMinutesCountTheOtherSchedulesToo(t *testing.T) {
	e := newSchedEnv(t)
	e.person("A1", "WH1")
	e.policy(func(c *usecases.SetWorkRulesCmd) { c.MaxConsecutiveDays = 3; c.MaxWeeklyMinutes = 2400 })
	prev := usecases.ScheduleRef{Site: "WH1", From: "2026-12-14", To: "2026-12-20"}
	e.open(prev)
	e.open(ref)
	for _, d := range []string{"2026-12-18", "2026-12-19", "2026-12-20"} {
		e.mustAssign(prev, "A1", e.shift("WH1", "D"+d[8:], d, "08:00", "16:00"))
	}
	if _, err := e.assign(ref, "A1", e.shift("WH1", "D21", "2026-12-21", "08:00", "16:00"), ""); !errors.Is(err, schedule.ErrConsecutiveDays) {
		t.Fatalf("a fourth day in a row across the boundary: %v", err)
	}
}

func TestAnAmendmentOfAPublishedScheduleRaisesOneEventAndFlagsALateChange(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	since := len(e.store.EventNames())
	v, err := e.assign(ref, "A2", sh["tue"], "")
	must(t, err)
	if v.ScheduleVersion != 4 {
		t.Fatalf("version = %d", v.ScheduleVersion)
	}
	ev := e.store.Appended()[since].(schedule.AssociateScheduled)
	if ev.AssociateId != "A2" || ev.Version != 4 || ev.Late || ev.ScheduledShiftId.String() != sh["tue"] || len(e.newEvents(since)) != 1 {
		t.Fatalf("event = %+v", ev)
	}
	// 2026-12-28 08:00 is 8 days away from the clock, 2026-12-27 would be inside 7 days: build one by moving "now".
	e.clock.Set(mustTime(t, "2026-12-23T12:00:00Z"))
	late, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
	must(t, err)
	if late.LateChanges != 1 || late.Version != 5 || late.Status != "PUBLISHED" || late.AssignmentCount != 1 {
		t.Fatalf("view = %+v", late)
	}
	un := e.store.Appended()[since+1].(schedule.AssociateUnscheduled)
	if !un.Late || un.Version != 5 || un.AssociateId != "A1" {
		t.Fatalf("event = %+v", un)
	}
}

func TestUnassignRefusalsAndTheSilenceOfADraft(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	since := len(e.store.EventNames())
	ctx := context.Background()
	if _, err := e.svc.UnassignAssociate(ctx, usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: sh["mon"]}); !errors.Is(err, schedule.ErrNotAssigned) {
		t.Fatalf("an assignment that is not there: %v", err)
	}
	if _, err := e.svc.UnassignAssociate(ctx, usecases.UnassignCmd{ScheduleRef: usecases.ScheduleRef{Site: "WH1", From: "2027-06-01", To: "2027-06-07"}, AssociateId: "A1", ScheduledShiftId: sh["mon"]}); !errors.Is(err, usecases.ErrScheduleNotFound) {
		t.Fatalf("a missing schedule: %v", err)
	}
	for _, bad := range []usecases.UnassignCmd{{ScheduleRef: ref, AssociateId: " ", ScheduledShiftId: sh["mon"]}, {ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: "x"}, {ScheduleRef: usecases.ScheduleRef{}, AssociateId: "A1", ScheduledShiftId: sh["mon"]}} {
		if _, err := e.svc.UnassignAssociate(ctx, bad); err == nil || errors.Is(err, schedule.ErrNotAssigned) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	v, err := e.svc.UnassignAssociate(ctx, usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
	must(t, err)
	if v.AssignmentCount != 0 || v.Version != 3 || len(e.newEvents(since)) != 0 {
		t.Fatalf("view = %+v, events %v", v, e.newEvents(since))
	}
}

// An assignment to a shift that the calendar has cancelled since stays in the roster as history: it is counted, it can
// be removed, and a publication refuses it.
func TestACancelledShiftStaysUntilThePlannerRemovesIt(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	if _, err := e.cal.CancelShift(context.Background(), sh["mon"], "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.publish(ref); !errors.Is(err, schedule.ErrNotPublishable) {
		t.Fatalf("publish: %v", err)
	}
	v, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
	must(t, err)
	if v.CancelledAssignments != 0 || v.AssignmentCount != 0 {
		t.Fatalf("view = %+v", v)
	}
	if _, err := e.publish(ref); err != nil {
		t.Fatalf("publish after the removal: %v", err)
	}
}

// The publication judges the shift as the calendar has it now: the associate is checked for availability over
// the moved window, not over the one the draft was built on, and the stored window is the new one.
func TestPublishJudgesAShiftThatTheCalendarMovedByItsNewWindow(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	_, err := e.cal.RescheduleShift(context.Background(), sh["mon"], usecases.WindowInput{Start: "2026-12-28T10:00:00Z", End: "2026-12-28T18:00:00Z"}, nil)
	must(t, err)
	e.avail.calls = nil
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	if len(e.avail.calls) != 1 || e.avail.calls[0] != "A1 2026-12-28T10:00:00Z 2026-12-28T18:00:00Z" {
		t.Fatalf("availability calls = %v", e.avail.calls)
	}
	got, err := e.svc.GetSchedule(context.Background(), ref)
	must(t, err)
	if got.Assignments[0].ShiftStart != "2026-12-28T10:00:00Z" {
		t.Fatalf("stored window = %+v", got.Assignments[0])
	}
}

var _ calendar.Event = schedule.SchedulePublished{}

func publishedEvent(t *testing.T, e *senv, since int) schedule.SchedulePublished {
	t.Helper()
	for _, ev := range e.store.Appended()[since:] {
		if pub, ok := ev.(schedule.SchedulePublished); ok {
			return pub
		}
	}
	t.Fatal("no SchedulePublished was appended")
	return schedule.SchedulePublished{}
}

func TestPublishScheduleInitiatedByStampsThePublicationAndPublishScheduleDoesNot(t *testing.T) {
	by, err := shared.NewInitiator(shared.ViaMCP, "planner-7")
	must(t, err)
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	since := len(e.store.EventNames())
	if _, err := e.svc.PublishScheduleInitiatedBy(context.Background(), ref, by); err != nil {
		t.Fatal(err)
	}
	if got := publishedEvent(t, e, since).InitiatedBy; got != by {
		t.Fatalf("stamped %+v, want %+v", got, by)
	}

	plain, sh := ready(t)
	plain.mustAssign(ref, "A1", sh["mon"])
	since = len(plain.store.EventNames())
	if _, err := plain.publish(ref); err != nil {
		t.Fatal(err)
	}
	if got := publishedEvent(t, plain, since).InitiatedBy; !got.IsZero() {
		t.Fatalf("PublishSchedule stamped %+v", got)
	}

	zero, sh := ready(t)
	zero.mustAssign(ref, "A1", sh["mon"])
	since = len(zero.store.EventNames())
	if _, err := zero.svc.PublishScheduleInitiatedBy(context.Background(), ref, shared.Initiator{}); err != nil {
		t.Fatal(err)
	}
	if got := publishedEvent(t, zero, since).InitiatedBy; !got.IsZero() {
		t.Fatalf("the zero initiator stamped %+v", got)
	}
}

func TestARefusedPublishScheduleInitiatedByLeavesNothingBehind(t *testing.T) {
	by, err := shared.NewInitiator(shared.ViaMCP, "planner-7")
	must(t, err)
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	e.avail.blocked["A1"] = []schedule.Window{{Start: mustTime(t, "2026-12-28T00:00:00Z"), End: mustTime(t, "2026-12-31T00:00:00Z")}}
	before := e.fingerprint()
	if _, err := e.svc.PublishScheduleInitiatedBy(context.Background(), ref, by); !errors.Is(err, schedule.ErrNotPublishable) {
		t.Fatalf("err = %v", err)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused publication changed the store or raised events")
	}
}
