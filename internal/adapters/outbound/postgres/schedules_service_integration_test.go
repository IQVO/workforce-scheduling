//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

var period = usecases.ScheduleRef{Site: "WH1", From: "2026-12-21", To: "2027-01-17"}

// rosterWired is the roster use cases over the Postgres adapters and the real outbox, with the calendar and profile
// services that fill the facts.
type rosterWired struct {
	*wired
	profiles  *usecases.ProfileService
	schedules *usecases.ScheduleService
	timeOff   *usecases.TimeOffService
}

func newRosterWired(t *testing.T, sink func(ports.EventSink) ports.EventSink) *rosterWired {
	t.Helper()
	return newRosterWiredOn(t, pgtest.NewPool(t), sink)
}

// newRosterWiredOn is newRosterWired over a pool the test made (one that counts statements, for example).
func newRosterWiredOn(t *testing.T, pool *pgxpool.Pool, sink func(ports.EventSink) ports.EventSink) *rosterWired {
	t.Helper()
	w := wire(t, pool)
	var events ports.EventSink = w.sink
	if sink != nil {
		events = sink(events)
	}
	clock := memory.NewFixedClock(now)
	uow := watched(t, w.pool)
	return &rosterWired{
		wired:    w,
		timeOff:  usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: postgres.NewTimeOffRepo(w.pool), Roster: postgres.NewRosterRepo(w.pool), UoW: uow, Clock: clock, Ids: memory.NewSeqIds(), Events: events}),
		profiles: usecases.NewProfileService(usecases.ProfileDeps{Profiles: postgres.NewProfileRepo(w.pool), UoW: uow, Clock: clock, Events: w.sink}),
		schedules: usecases.NewScheduleService(usecases.ScheduleDeps{
			Schedules: postgres.NewScheduleRepo(w.pool), Roster: postgres.NewRosterRepo(w.pool), Profiles: postgres.NewProfileRepo(w.pool),
			Rules: postgres.NewRulePolicyRepo(w.pool), Availability: availability.NoTimeOff{}, UoW: uow, Clock: clock, Events: events, Coverage: postgres.NewCoverageProjector(w.pool),
			Adherence: usecases.NewAdherenceProjector(postgres.NewAdherenceStore(w.pool), events, adherence.DefaultConfig()),
		}),
	}
}

func (w *rosterWired) prepare(t *testing.T) (monday string) {
	t.Helper()
	ctx := context.Background()
	w.define(t, "DAY", lisbonDays())
	for _, id := range []string{"EMP-1", "EMP-2"} {
		if _, err := w.profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}}); err != nil {
			t.Fatal(err)
		}
	}
	shift, err := w.svc.ScheduleShift(ctx, "WH1", "DAY", "2026-12-28")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.schedules.OpenSchedule(ctx, period); err != nil {
		t.Fatal(err)
	}
	return shift.Id
}

// The whole roster over real storage: a draft is silent, a publication raises the publication and one event per
// assignment in one unit of work with the write, each keyed by the schedule (the publication) or by the schedule and the associate (an assignment event), and an amendment raises one.
func TestARosterFlowsThroughPostgresAndTheOutbox(t *testing.T) {
	ctx := context.Background()
	w := newRosterWired(t, nil)
	mon := w.prepare(t)
	before := len(w.sink.names(t))
	for _, id := range []string{"EMP-2", "EMP-1"} {
		if _, err := w.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: period, AssociateId: id, ScheduledShiftId: mon}); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(w.sink.names(t)); got != before {
		t.Fatalf("a draft raised %d events", got-before)
	}
	pub, err := w.schedules.PublishSchedule(ctx, period)
	if err != nil || pub.Status != "PUBLISHED" || pub.Version != 4 {
		t.Fatalf("publish = %+v, %v", pub, err)
	}
	if _, err := w.schedules.UnassignAssociate(ctx, usecases.UnassignCmd{ScheduleRef: period, AssociateId: "EMP-2", ScheduledShiftId: mon}); err != nil {
		t.Fatal(err)
	}
	want := []string{"SchedulePublished", "AssociateScheduled", "AssociateScheduled", "AssociateUnscheduled"}
	if got := w.sink.names(t)[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	// the publication is keyed by the schedule, an assignment event by the schedule and the associate
	for i, key := range []string{"WH1/2026-12-21/2027-01-17", "WH1/2026-12-21/2027-01-17/EMP-1", "WH1/2026-12-21/2027-01-17/EMP-2", "WH1/2026-12-21/2027-01-17/EMP-2"} {
		if got := string(w.sink.messages(t)[before+i].Key); got != key {
			t.Fatalf("outbox key of event %d = %q, want %q", i, got, key)
		}
	}
	got, err := w.schedules.GetSchedule(ctx, period)
	if err != nil || got.Version != 5 || got.AssignmentCount != 1 || got.Assignments[0].AssociateId != "EMP-1" {
		t.Fatalf("stored = %+v, %v", got, err)
	}
}

// failAfter lets n calls of Append through and fails the next one.
type failAfter struct {
	ports.EventSink
	n int
}

func (f *failAfter) Append(ctx context.Context, evs ...calendar.Event) error {
	if f.n == 0 {
		return errors.New("outbox is down")
	}
	f.n--
	return f.EventSink.Append(ctx, evs...)
}

// A publication whose events cannot be written leaves the schedule a draft with its assignments as they were and the
// outbox as it was: the write and its events are one unit. A publication the rules refuse never reaches the outbox.
func TestAPublicationIsOneUnitWithItsEvents(t *testing.T) {
	ctx := context.Background()
	w := newRosterWired(t, func(s ports.EventSink) ports.EventSink { return &failAfter{EventSink: s, n: 0} })
	mon := w.prepare(t)
	if _, err := w.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: period, AssociateId: "EMP-1", ScheduledShiftId: mon}); err != nil {
		t.Fatal(err)
	}
	before := len(w.sink.names(t))
	if _, err := w.schedules.PublishSchedule(ctx, period); err == nil {
		t.Fatal("the publication succeeded without its events")
	}
	got, err := w.schedules.GetSchedule(ctx, period)
	if err != nil || got.Status != "DRAFT" || got.Version != 2 || got.AssignmentCount != 1 {
		t.Fatalf("stored after the failed publication = %+v, %v", got, err)
	}
	if len(w.sink.names(t)) != before {
		t.Fatal("a failed publication left events behind")
	}
	if _, err := w.svc.CancelShift(ctx, mon, "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	_, err = w.schedules.PublishSchedule(ctx, period)
	if !errors.Is(err, schedule.ErrNotPublishable) {
		t.Fatalf("publication of a roster with a cancelled shift = %v", err)
	}
}
