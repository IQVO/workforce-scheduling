//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

type evaluatedEvent struct{ required, scheduled, counted, version int64 }

// evaluatedEvents are the CoverageEvaluated rows of the outbox, in order.
func (w *racer) evaluatedEvents(t *testing.T) []evaluatedEvent {
	t.Helper()
	var out []evaluatedEvent
	for _, m := range w.sink.messages(t) {
		if !strings.HasSuffix(m.EventType, ".CoverageEvaluated") {
			continue
		}
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Required  int64 `json:"required_heads"`
			Scheduled int64 `json:"scheduled_heads"`
			Counted   int64 `json:"counted_heads"`
			Version   int64 `json:"version"`
		}
		if err := json.Unmarshal(ev.Data(), &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, evaluatedEvent{d.Required, d.Scheduled, d.Counted, d.Version})
	}
	return out
}

// Eight assigners amend a published schedule while two consumers apply two plans, as the gap test does: the evaluations are
// exactly the changes of the required and the scheduled heads, in row version order (concurrent recomputes never announce one
// figure twice nor out of order), every one counts min(scheduled, required), and the last one is what the row ends as.
func TestConcurrentRecomputesEvaluateEachChangeOfHeadsOnceAndInVersionOrder(t *testing.T) {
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
		checkEvaluations(t, round, w.evaluatedEvents(t), row)
	}
}

// checkEvaluations: the evaluations of a round are never empty, every one counts min(scheduled, required), they follow the version
// of the row, none repeats the heads of the one before, and the last one says the final row.
func checkEvaluations(t *testing.T, round int, got []evaluatedEvent, row repository.CoverageEntry) {
	t.Helper()
	if len(got) == 0 {
		t.Fatalf("round %d: no evaluation was raised", round)
	}
	for i, ev := range got {
		if ev.counted != min(ev.scheduled, ev.required) {
			t.Fatalf("round %d: event %d counts %d of %d scheduled and %d required", round, i, ev.counted, ev.scheduled, ev.required)
		}
		if i == 0 {
			continue
		}
		if ev.version <= got[i-1].version {
			t.Fatalf("round %d: event %d is at version %d after version %d: %v", round, i, ev.version, got[i-1].version, got)
		}
		if ev.required == got[i-1].required && ev.scheduled == got[i-1].scheduled {
			t.Fatalf("round %d: event %d announces the same heads again: %v", round, i, got)
		}
	}
	if last := got[len(got)-1]; last.required != int64(row.Required) || last.scheduled != int64(row.Published) || last.version > row.Version {
		t.Fatalf("round %d: the last evaluation %+v does not say the final row %+v: %v", round, last, row.Row, got)
	}
}

// A message whose events cannot be written leaves no row and no evaluation behind: the redelivery announces the key once, a
// third delivery nothing.
func TestAnEvaluationIsWrittenInTheTransactionOfItsRowOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	w := newRacer(t)
	shift := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	if _, err := w.consumer(failingSink{w.sink}).Execute(ctx, "plan-1", planOf(shift, 3, 1)); err == nil {
		t.Fatal("the apply succeeded without its events")
	}
	if n := rowsIn(t, w, "coverage"); n != 0 || len(w.evaluatedEvents(t)) != 0 {
		t.Fatalf("a failed apply left %d rows and %d evaluations", n, len(w.evaluatedEvents(t)))
	}
	if _, err := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 3, 1)); err != nil {
		t.Fatal(err)
	}
	if got := w.evaluatedEvents(t); len(got) != 1 || got[0] != (evaluatedEvent{3, 0, 0, 1}) {
		t.Fatalf("evaluations = %v", got)
	}
	if _, err := w.consumer(w.sink).Execute(ctx, "plan-1", planOf(shift, 3, 1)); err != nil || len(w.evaluatedEvents(t)) != 1 {
		t.Fatalf("a redelivery announced again: %v", err)
	}
}

// Migration 0013 on its own: a row from before it keeps its facts and reads as never evaluated (0 and 0), so its next recompute
// announces it once; one step down removes the columns and keeps the row, and one step up brings them back.
func TestMigration0013AddsAndRemovesTheEvaluatedHeadsWithoutTouchingTheRows(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	conn, ctx := connect(t, dsn)
	if err := m.Migrate(12); err != nil {
		t.Fatalf("down to 12: %v", err)
	}
	var cols int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'coverage' AND column_name LIKE 'evaluated\_%'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("the columns survived their down migration: %d, %v", cols, err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, version, updated_at)
		VALUES ('0194f3c2-7b1a-7c3e-8a5d-1234567890ab', 'PICK', 'WH1', 5, 2, 3, 0, 2, false, 4, now())`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(13); err != nil {
		t.Fatalf("up to 13: %v", err)
	}
	var required, published, version int
	if err := conn.QueryRow(ctx, `SELECT evaluated_required, evaluated_published, version FROM coverage`).Scan(&required, &published, &version); err != nil || required != 0 || published != 0 || version != 4 {
		t.Fatalf("a row from before the columns reads %d, %d at version %d: %v", required, published, version, err)
	}
	_, err = conn.Exec(ctx, `UPDATE coverage SET evaluated_required = -1`)
	if err == nil {
		t.Fatal("a negative evaluated heads was accepted")
	}
}
