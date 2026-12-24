//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// consumer is the use case the Kafka consumer drives, over the Postgres adapters and the real outbox.
func (w *racer) consumer(sink ports.EventSink) *usecases.RecordLabourRequirement {
	return &usecases.RecordLabourRequirement{
		Requirements: postgres.NewRequirementRepo(w.pool), Consumed: postgres.NewConsumedEventsRepo(w.pool), Coverage: postgres.NewCoverageProjector(w.pool),
		UoW: postgres.NewUnitOfWork(w.pool), Clock: memory.NewFixedClock(now), Events: sink,
	}
}

func planOf(shift string, heads int, version int64) coverage.Requirement {
	return coverage.Requirement{
		Key:            coverage.PlanKey{Site: "WH1", ShiftId: "AM", Path: "PICK"},
		ScheduledShift: shared.ScheduledShiftId(shift), PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceForecast, Version: version,
	}
}

// qualified registers the associate and grants PICK.
func (w *racer) qualified(t *testing.T, id string) {
	t.Helper()
	w.profile(t, id)
	if _, _, err := w.profiles.GrantOrRenewQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: id, Qualification: "PICK", ValidFrom: "2026-01-01"}); err != nil {
		t.Fatal(err)
	}
}

func (w *racer) assignTo(r usecases.ScheduleRef, who, shift string) error {
	_, err := w.schedules.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: r, AssociateId: who, ScheduledShiftId: shift, IntendedPath: "PICK"})
	return err
}

type gapEvent struct{ gap, version int64 }

// gapEvents are the CoverageGapDetected rows of the outbox, in order.
func (w *racer) gapEvents(t *testing.T) []gapEvent {
	t.Helper()
	var out []gapEvent
	for _, m := range w.sink.messages(t) {
		if !strings.HasSuffix(m.EventType, ".CoverageGapDetected") {
			continue
		}
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Gap     int64 `json:"gap_heads"`
			Version int64 `json:"version"`
		}
		if err := json.Unmarshal(ev.Data(), &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, gapEvent{d.Gap, d.Version})
	}
	return out
}

// Eight assigners amend a published schedule while two consumers apply two plans (versions 2 and 3, in any order):
// nobody deadlocks, the row ends up as the assignment table and the highest plan say, and the events are exactly the
// changes of the gap: the versions increase, no event repeats the gap of the one before it and the last one is the
// final gap.
func TestAssignersAndConsumersLeaveTheCoverageAsTheTablesSay(t *testing.T) {
	ctx := context.Background()
	const assigners = 8
	for round := range 3 {
		w := newRacer(t)
		r := refOf("2026-12-21", "2027-01-03")
		shift := w.publishedWithOneHead(t, r, assigners+1)
		errs := make([]error, assigners+2)
		fanOut(assigners+2, func(i int) {
			switch {
			case i < assigners:
				errs[i] = w.assignTo(r, fmt.Sprintf("P%03d", i+1), shift)
			case i == assigners:
				_, errs[i] = w.consumer(w.sink).Execute(ctx, "plan-3", planOf(shift, 20, 3))
			default:
				_, errs[i] = w.consumer(w.sink).Execute(ctx, "plan-2", planOf(shift, 5, 2))
			}
		})
		for i, e := range errs {
			if e != nil {
				t.Fatalf("round %d, worker %d: %v", round, i, e)
			}
		}
		row, err := postgres.NewCoverageReader(w.pool).Get(ctx, coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: "PICK"})
		if err != nil {
			t.Fatal(err)
		}
		if row.Published != assigners+1 || row.Draft != 0 || row.Required != 20 || row.RequiredVersion != 3 || row.Gap != 20-(assigners+1) {
			t.Fatalf("round %d: row = %+v, want 9 published, 0 draft, 20 required at version 3", round, row)
		}
		checkGapEvents(t, w.gapEvents(t), row.Row)
	}
}

// publishedWithOneHead opens the schedule, qualifies n associates, assigns the first to a new shift under a plan of
// three heads and publishes: the shift is returned with one published head.
func (w *racer) publishedWithOneHead(t *testing.T, r usecases.ScheduleRef, n int) string {
	t.Helper()
	ctx := context.Background()
	w.open(t, r)
	shift := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	for i := range n {
		w.qualified(t, fmt.Sprintf("P%03d", i))
	}
	if err := w.assignTo(r, "P000", shift); err != nil {
		t.Fatal(err)
	}
	if _, err := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 3, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.schedules.PublishSchedule(ctx, r); err != nil {
		t.Fatal(err)
	}
	return shift
}

func checkGapEvents(t *testing.T, got []gapEvent, row coverage.Row) {
	t.Helper()
	if len(got) == 0 {
		t.Fatal("no gap event was raised")
	}
	for i := 1; i < len(got); i++ {
		if got[i].version <= got[i-1].version {
			t.Fatalf("event %d is at version %d after version %d: %v", i, got[i].version, got[i-1].version, got)
		}
		if got[i].gap == got[i-1].gap {
			t.Fatalf("event %d announces the gap %d again: %v", i, got[i].gap, got)
		}
	}
	if last := got[len(got)-1]; last.gap != int64(row.Gap) || last.version > row.Version {
		t.Fatalf("the last event %+v does not say the final row %+v: %v", last, row, got)
	}
}

// failingSink lets the claim, the save and the recompute through and fails the events: the one unit of work of a
// message must then leave nothing behind.
type failingSink struct{ ports.EventSink }

func (failingSink) Append(context.Context, ...calendar.Event) error {
	return errors.New("outbox is down")
}

// A message whose events cannot be written is not applied at all: no claim, no plan, no coverage row, no event; the
// redelivery then applies it once.
func TestAFailedApplyLeavesNothingAndTheRedeliveryAppliesOnce(t *testing.T) {
	ctx := context.Background()
	w := newRacer(t)
	shift := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	events := len(w.sink.names(t))
	if _, err := w.consumer(failingSink{w.sink}).Execute(ctx, "plan-1", planOf(shift, 3, 1)); err == nil {
		t.Fatal("the apply succeeded without its events")
	}
	for _, table := range []string{"labour_plan_requirements", "consumed_events", "coverage"} {
		if n := rowsIn(t, w, table); n != 0 {
			t.Fatalf("a failed apply left %d rows in %s", n, table)
		}
	}
	if len(w.sink.names(t)) != events {
		t.Fatal("a failed apply left events behind")
	}
	outcome, err := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 3, 1))
	if err != nil || outcome != usecases.OutcomeApplied {
		t.Fatalf("redelivery = %q, %v", outcome, err)
	}
	if got := w.gapEvents(t); len(got) != 1 || got[0].gap != 3 || got[0].version != 1 {
		t.Fatalf("events = %v, want exactly one of gap 3 at version 1", got)
	}
	if outcome, _ := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 3, 1)); outcome != usecases.OutcomeDuplicate || len(w.gapEvents(t)) != 1 {
		t.Fatalf("a third delivery = %q: it must change nothing", outcome)
	}
}

func rowsIn(t *testing.T, w *racer, table string) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A publication the rules refuse (its shift was cancelled) changes nothing: the coverage keeps its draft heads and no
// gap event is raised.
func TestARefusedPublicationLeavesTheCoverageAlone(t *testing.T) {
	ctx := context.Background()
	w := newRacer(t)
	r := refOf("2026-12-21", "2027-01-03")
	w.open(t, r)
	shift := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	w.qualified(t, "P000")
	if _, err := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 2, 1)); err != nil {
		t.Fatal(err)
	}
	if err := w.assignTo(r, "P000", shift); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.CancelShift(ctx, shift, "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	reader := postgres.NewCoverageReader(w.pool)
	key := coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: "PICK"}
	before, _ := reader.Get(ctx, key)
	names := len(w.sink.names(t))
	if _, err := w.schedules.PublishSchedule(ctx, r); err == nil {
		t.Fatal("the publication was accepted")
	}
	after, _ := reader.Get(ctx, key)
	if after != before || len(w.sink.names(t)) != names || before.Draft != 1 || before.Published != 0 {
		t.Fatalf("a refused publication moved the coverage: %+v -> %+v, events %d -> %d", before, after, names, len(w.sink.names(t)))
	}
}
