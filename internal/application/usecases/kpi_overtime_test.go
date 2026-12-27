package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// seedWeeks puts one shift on each day from 2027-01-06 (a Wednesday) for n days, a head of ten hours on each, under a regular
// shift of eight.
func seedWeeks(t *testing.T, store *memory.KPIStore, n int) {
	t.Helper()
	uc := &usecases.ProjectKPI{Store: store}
	apply := func(id string, f kpi.Fact) {
		if _, err := uc.Execute(context.Background(), kpiEvent(id), f); err != nil {
			t.Fatal(err)
		}
	}
	apply("rule", kpi.WorkRuleFact{Site: "WH1", Regular: 480, Version: 1})
	first := shared.LocalDate{Year: 2027, Month: 1, Day: 6}
	for i := range n {
		id := shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", i+1))
		start := time.Date(2027, 1, 6+i, 6, 0, 0, 0, time.UTC)
		apply(fmt.Sprintf("s%d", i), kpi.ShiftFact{Shift: id, Site: "WH1", Date: first.AddDays(i), Code: "S1", Version: 1})
		apply(fmt.Sprintf("a%d", i), kpi.AssignmentFact{Site: "WH1", Shift: id, Associate: "A-1", Present: true, Start: start, End: start.Add(10 * time.Hour), Version: 1})
	}
}

// A week list is cut at the Monday of its weeks, so the Monday of the first week of a window that starts on a Wednesday lies
// before the window: the token of its page still points to a place of the report, and the pages add up to the weeks.
func TestTheWeeksOfAWindowThatStartsMidWeekArePagedWithoutLosingTheFirst(t *testing.T) {
	store := memory.NewKPIStore()
	seedWeeks(t, store, 20) // Wed 2027-01-06 .. Mon 2027-01-25: four ISO weeks
	r := reports(store)
	ctx := context.Background()
	for name, walk := range map[string]func(usecases.KPIQuery) (usecases.KPIPage[kpi.OvertimeRow], error){
		"overtime": func(q usecases.KPIQuery) (usecases.KPIPage[kpi.OvertimeRow], error) { return r.OvertimeWeeks(ctx, q) },
	} {
		query := q("WH1", "2027-01-06", "2027-01-25")
		query.Limit = 1
		var weeks []string
		for {
			page, err := walk(query)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, it := range page.Items {
				weeks = append(weeks, it.Date.String())
			}
			if page.NextCursor == "" {
				break
			}
			query.Cursor = page.NextCursor
		}
		if len(weeks) != 4 || weeks[0] != "2027-01-04" || weeks[3] != "2027-01-25" {
			t.Fatalf("%s: weeks = %v", name, weeks)
		}
	}
	// the stability report cuts weeks the same way: a late change in each of two weeks, the first of which starts before the window
	for i, n := range []int{1, 6} {
		id := shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
		if _, err := (&usecases.ProjectKPI{Store: store}).Execute(ctx, kpiEvent(fmt.Sprintf("late%d", i)), kpi.AssignmentFact{Site: "WH1", Shift: id, Associate: "A-2", Present: true, Late: true,
			Start: kpiNow, End: kpiNow.Add(time.Hour), Version: 2}); err != nil {
			t.Fatal(err)
		}
	}
	query := q("WH1", "2027-01-06", "2027-01-25")
	query.Limit = 1
	first, err := r.Stability(ctx, query)
	if err != nil || len(first.Items) != 1 || first.NextCursor == "" {
		t.Fatalf("stability, first page: %+v, %v", first, err)
	}
	query.Cursor = first.NextCursor
	second, err := r.Stability(ctx, query)
	if err != nil || len(second.Items) != 1 || second.Items[0].Week.String() != "2027-01-11" {
		t.Fatalf("the token of a week that starts before the window is refused or loses the next week: %+v, %v", second, err)
	}
}

func TestOvertimeIsBoundedLikeEveryOtherList(t *testing.T) {
	r := reports(memory.NewKPIStore())
	ctx := context.Background()
	query := q("WH1", "2027-01-01", "2027-01-31")
	query.Limit = usecases.MaxListLimit + 1
	if _, err := r.OvertimeDays(ctx, query); !errors.Is(err, usecases.ErrInvalidListQuery) {
		t.Errorf("a limit over the maximum: %v", err)
	}
	query.Limit = 0
	if _, err := r.OvertimeWeeks(ctx, q("WH1", "2027-01-01", "2028-12-31")); err == nil {
		t.Error("a window of two years was served")
	}
	query.Cursor = "not-a-token"
	if _, err := r.OvertimeDays(ctx, query); !errors.Is(err, usecases.ErrInvalidListQuery) {
		t.Errorf("a token nobody wrote: %v", err)
	}
	if _, err := r.OvertimeDays(ctx, q("", "2027-01-01", "2027-01-31")); err == nil {
		t.Error("a report without a site was served")
	}
}

func TestOvertimeOfADayIsComputedOnceFromTheHeadsOfItsShifts(t *testing.T) {
	store := memory.NewKPIStore()
	seedWeeks(t, store, 3)
	page, err := reports(store).OvertimeDays(context.Background(), q("WH1", "2027-01-06", "2027-01-08"))
	if err != nil || len(page.Items) != 3 || page.Items[0].Heads != 1 || page.Items[0].ScheduledMinutes != 600 || page.Items[0].OvertimeMinutes != 120 {
		t.Fatalf("days = %+v, %v", page, err)
	}
	sum, err := reports(store).Summary(context.Background(), q("WH1", "2027-01-06", "2027-01-08"))
	if err != nil || sum.Summary.Overtime.OvertimeMinutes != 360 || !sum.Summary.RegularDefined {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
}
