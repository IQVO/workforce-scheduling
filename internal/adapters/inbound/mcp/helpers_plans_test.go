package mcp_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// recordUnmatched stores a labour plan that names no scheduled shift.
func recordUnmatched(t *testing.T, r *rig) {
	t.Helper()
	_, err := r.recorder().Execute(context.Background(), "plan-unmatched", coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-LATE", Path: shared.QualificationName("LOAD")},
		PlannedHeads: 4, Hours: 8, HeadsSource: coverage.SourceRequest, Version: 1,
	})
	must(t, err)
}

// recordUnmatchedAgain stores a second one, so a listing has two pages of one.
func recordUnmatchedAgain(t *testing.T, r *rig) {
	t.Helper()
	_, err := r.recorder().Execute(context.Background(), "plan-unmatched-2", coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-LATE", Path: shared.QualificationName("UNLOAD")},
		PlannedHeads: 1, Hours: 8, HeadsSource: coverage.SourceRequest, Version: 1,
	})
	must(t, err)
}
