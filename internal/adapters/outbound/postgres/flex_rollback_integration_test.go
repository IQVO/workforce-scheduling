//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// failOnClosed is an event sink that refuses the batch that holds the closing of an offer, and passes everything else on: the
// outbox is gone at the last step of a change, after the roster, the coverage and the offer were written.
type failOnClosed struct{ ports.EventSink }

var errOutboxGone = errors.New("injected: the outbox is gone after the coverage changed")

func (f failOnClosed) Append(ctx context.Context, evs ...calendar.Event) error {
	for _, e := range evs {
		if _, ok := e.(flex.FlexOfferClosed); ok {
			return errOutboxGone
		}
	}
	return f.EventSink.Append(ctx, evs...)
}

// stored is everything a change of the roster, the coverage or an offer writes, read as text: the rows of the roster of the
// associate, the coverage row, the offer and its heads, and the number of rows of the outbox. Two reads are equal when nothing
// changed in between.
func (w *flexRacer) stored(t *testing.T, shift, offer, who string) string {
	t.Helper()
	var s string
	if err := w.pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM work_schedule_assignments WHERE associate_id = $3)::text || ' assignments | ' ||
		(SELECT coalesce(row_to_json(c)::text, 'no coverage row') FROM coverage c WHERE scheduled_shift_id = $1::uuid AND path_id = 'PICK') || ' | ' ||
		(SELECT row_to_json(o)::text FROM flex_offers o WHERE id = $2::uuid) || ' | ' ||
		(SELECT count(*) FROM flex_offer_acceptances)::text || ' heads | ' ||
		(SELECT count(*) FROM outbox_events)::text || ' outbox rows'`, shift, offer, who).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// failingWorld wires the roster and the flex offers over the pool of the racer with a closer whose outbox refuses the closing of an
// offer. The assignment goes through the schedule service, the acceptance through the flex service; both end with that closer.
func (w *flexRacer) failingWorld(t *testing.T) (*usecases.ScheduleService, *usecases.FlexService) {
	pool := w.pool
	closer := &usecases.FlexCloser{Offers: postgres.NewFlexOfferRepo(pool), Events: failOnClosed{w.sink}}
	uow := watched(t, pool)
	clock := memory.NewFixedClock(now)
	sched := usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
		Availability: availability.NoTimeOff{}, UoW: uow, Clock: clock, Events: w.sink, Coverage: postgres.NewCoverageProjector(pool), Flex: closer,
		Adherence: usecases.NewAdherenceProjector(postgres.NewAdherenceStore(pool), w.sink, adherence.DefaultConfig()),
	})
	fx := usecases.NewFlexService(usecases.FlexDeps{
		Offers: postgres.NewFlexOfferRepo(pool), Roster: postgres.NewRosterRepo(pool), Finder: postgres.NewRosterRepo(pool), Schedules: sched, Closer: closer, UoW: uow,
		Clock: clock, Ids: memory.NewSeqIds(),
	})
	return sched, fx
}

// A change that fails after the coverage was recomputed and the offers were looked at leaves nothing behind: the assignment, the
// coverage row, the offer, its heads and the rows of the outbox are as they were. Two changes are tried: a planner's assignment
// that closes the gap (and so the offer), and the acceptance of the last head of an offer (the roster move, the head, the fill).
func TestAChangeThatFailsAfterTheCoverageChangedLeavesNothingHalfDone(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, w *flexRacer, sched *usecases.ScheduleService, fx *usecases.FlexService, ref usecases.ScheduleRef, shift, offer string) error{
		"an assignment that closes the gap and with it the offer": func(t *testing.T, w *flexRacer, sched *usecases.ScheduleService, _ *usecases.FlexService, ref usecases.ScheduleRef, shift, _ string) error {
			_, err := sched.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: ref, AssociateId: "KILL", ScheduledShiftId: shift, IntendedPath: "PICK"})
			return err
		},
		"the acceptance of the last head of an offer": func(t *testing.T, w *flexRacer, _ *usecases.ScheduleService, fx *usecases.FlexService, _ usecases.ScheduleRef, _, offer string) error {
			_, err := fx.AcceptFlexOffer(context.Background(), offer, "KILL")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newFlexRacer(t)
			ref, shift := w.world(t)
			if err := w.plan(shift, 2); err != nil { // required 2, ANCHOR published: a gap of 1
				t.Fatal(err)
			}
			offer, err := w.offer(shift, "VET", 1)
			if err != nil {
				t.Fatal(err)
			}
			w.qualified(t, "KILL")
			sched, fx := w.failingWorld(t)
			before := w.stored(t, shift, offer, "KILL")
			err = run(t, w, sched, fx, ref, shift, offer)
			if !errors.Is(err, errOutboxGone) {
				t.Fatalf("the change answered %v, want the failure of the outbox: it went through, or failed for another reason", err)
			}
			if after := w.stored(t, shift, offer, "KILL"); after != before {
				t.Errorf("the change was not rolled back whole:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}
