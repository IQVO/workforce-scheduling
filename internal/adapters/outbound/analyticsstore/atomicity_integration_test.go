//go:build integration

package analyticsstore_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// The claim of an event id and its fact are ONE transaction: a fact that cannot be written leaves no claim behind, so the
// redelivery is applied (a claim that survived would make the event a duplicate of itself and lose the figure for good).
func TestAFactThatCannotBeWrittenLeavesNoClaimAndTheRedeliveryIsApplied(t *testing.T) {
	db := newAnalyticalDB(t)
	ctx := context.Background()
	p := analyticsstore.NewProjection(db.writer)
	fact := kpi.CoverageFact{Site: "WH1", Shift: shiftA, Path: "PICK", Required: 4, Published: 2, Version: 1}
	if _, err := db.writer.Exec(ctx, `ALTER TABLE kpi_coverage RENAME TO kpi_coverage_away`); err != nil {
		t.Fatal(err)
	}
	if applied, err := p.Apply(ctx, ev("e-1"), fact); err == nil || applied {
		t.Fatalf("Apply over a missing table = %v, %v; want a failure", applied, err)
	}
	var claims int
	if err := db.writer.QueryRow(ctx, `SELECT count(*) FROM kpi_consumed_events`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("a failed write left %d claims (%v), want none", claims, err)
	}
	if _, err := db.writer.Exec(ctx, `ALTER TABLE kpi_coverage_away RENAME TO kpi_coverage`); err != nil {
		t.Fatal(err)
	}
	if applied, err := p.Apply(ctx, ev("e-1"), fact); err != nil || !applied {
		t.Fatalf("the redelivery = %v, %v; want it applied", applied, err)
	}
}
