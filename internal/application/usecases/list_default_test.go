package usecases_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// A listing that names no limit serves DefaultListLimit rows and a cursor for the rest.
func TestListShiftsWithoutALimitServesTheDefaultPage(t *testing.T) {
	e := newEnv(t)
	e.define("NIGHT", nightSpec())
	for _, r := range [][2]string{{"2026-12-21", "2027-03-21"}, {"2027-03-22", "2027-03-31"}} { // 91 + 10 days
		_, err := e.svc.ScheduleRange(context.Background(), "WH1", "NIGHT", r[0], r[1])
		must(t, err)
	}
	page, err := e.svc.ListShifts(context.Background(), usecases.ShiftQuery{Site: "WH1"})
	must(t, err)
	if len(page.Items) != usecases.DefaultListLimit || page.NextCursor == "" {
		t.Fatalf("page of %d items, cursor %q; want %d items and a cursor", len(page.Items), page.NextCursor, usecases.DefaultListLimit)
	}
}
