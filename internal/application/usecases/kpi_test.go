package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const kpiShiftID = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")

var kpiNow = time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)

func kpiEvent(id string) repository.KPIEvent {
	return repository.KPIEvent{ID: id, Type: "t", Time: time.Date(2027, 1, 20, 11, 59, 30, 0, time.UTC)}
}

func goodShift() kpi.ShiftFact {
	return kpi.ShiftFact{Shift: kpiShiftID, Site: "WH1", Date: shared.LocalDate{Year: 2027, Month: 1, Day: 4}, Code: "S1", Version: 1}
}

func TestProjectingAFactAppliesItOnceAndNamesTheRedelivery(t *testing.T) {
	store := memory.NewKPIStore()
	uc := &usecases.ProjectKPI{Store: store}
	for i, want := range []string{usecases.OutcomeApplied, usecases.OutcomeDuplicate} {
		got, err := uc.Execute(context.Background(), kpiEvent("e1"), goodShift())
		if err != nil || got != want {
			t.Fatalf("delivery %d = %q, %v; want %q", i+1, got, err, want)
		}
	}
}

func TestAFactThatBreaksItsContractIsRefusedBeforeTheStoreIsTouched(t *testing.T) {
	store := memory.NewKPIStore()
	uc := &usecases.ProjectKPI{Store: store}
	bad := goodShift()
	bad.Site = ""
	for name, c := range map[string]struct {
		ev   repository.KPIEvent
		fact kpi.Fact
	}{
		"a bad fact":       {kpiEvent("e1"), bad},
		"an event no id":   {repository.KPIEvent{Type: "t", Time: kpiNow}, goodShift()},
		"an event no time": {repository.KPIEvent{ID: "e1", Type: "t"}, goodShift()},
	} {
		if _, err := uc.Execute(context.Background(), c.ev, c.fact); !errors.Is(err, kpi.ErrInvalidFact) || !usecases.IsPermanentKPI(err) {
			t.Errorf("%s: err = %v, want a permanent ErrInvalidFact", name, err)
		}
	}
	if store.Statements != 0 {
		t.Errorf("the store ran %d statements for facts it should never have seen", store.Statements)
	}
}

type failingKPIStore struct{ err error }

func (f failingKPIStore) Apply(context.Context, repository.KPIEvent, kpi.Fact) (bool, error) {
	return false, f.err
}

func TestAStoreFailureIsReturnedAndOnlyTheDatasIsPermanent(t *testing.T) {
	boom := errors.New("connection reset")
	_, err := (&usecases.ProjectKPI{Store: failingKPIStore{boom}}).Execute(context.Background(), kpiEvent("e1"), goodShift())
	if !errors.Is(err, boom) || usecases.IsPermanentKPI(err) {
		t.Errorf("an environment failure = %v (permanent %v), want it returned and retried", err, usecases.IsPermanentKPI(err))
	}
	refused := fmt.Errorf("%w: value out of range", ports.ErrStoreRejected)
	if !usecases.IsPermanentKPI(refused) {
		t.Error("a write the store refuses because of the data is permanent")
	}
}

func reports(store *memory.KPIStore) *usecases.KPIReports {
	return &usecases.KPIReports{Reader: store, Clock: memory.NewFixedClock(kpiNow)}
}

func q(site, from, to string) usecases.KPIQuery {
	return usecases.KPIQuery{Site: site, From: from, To: to}
}

func TestAReportNeedsASiteAndAWindowOfAtMostAYear(t *testing.T) {
	r := reports(memory.NewKPIStore())
	ctx := context.Background()
	for name, c := range map[string]struct {
		q    usecases.KPIQuery
		want error
	}{
		"no site":                                {q("", "2027-01-01", "2027-01-31"), shared.ErrInvalidSiteCode},
		"no from":                                {q("WH1", "", "2027-01-31"), shared.ErrInvalidLocalDate},
		"a bad to":                               {q("WH1", "2027-01-01", "2027-13-31"), shared.ErrInvalidLocalDate},
		"backwards":                              {q("WH1", "2027-02-01", "2027-01-31"), kpi.ErrInvalidWindow},
		"a year and a day":                       {q("WH1", "2027-01-01", "2028-01-02"), kpi.ErrInvalidWindow},
		"backwards, as the calendar's own range": {q("WH1", "2027-02-01", "2027-01-31"), calendar.ErrInvalidRange},
		"366 days":                               {q("WH1", "2027-01-01", "2028-01-01"), nil},
		"one day":                                {q("WH1", "2027-01-01", "2027-01-01"), nil},
	} {
		_, err := r.Coverage(ctx, c.q)
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
}

func TestAListIsBoundedByTheLimitAndAPageTokenIsOnlyEverOneItWrote(t *testing.T) {
	r := reports(memory.NewKPIStore())
	ctx := context.Background()
	for _, limit := range []int{-1, 501, 1000} {
		query := q("WH1", "2027-01-01", "2027-01-31")
		query.Limit = limit
		if _, err := r.Coverage(ctx, query); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("limit %d: err = %v, want invalid-list-query", limit, err)
		}
	}
	for _, limit := range []int{0, 1, 500} {
		query := q("WH1", "2027-01-01", "2027-01-31")
		query.Limit = limit
		if _, err := r.Coverage(ctx, query); err != nil {
			t.Errorf("limit %d refused: %v", limit, err)
		}
	}
	for name, cursor := range map[string]string{
		"not base64":       "!!!",
		"not json":         "bm9wZQ",
		"a date outside":   "eyJkIjoiMjAyNi0xMi0zMSIsImsiOiJQSUNLIn0",
		"a key with a NUL": "eyJkIjoiMjAyNy0wMS0wNSIsImsiOiJQXHUwMDAwIn0",
		"no date":          "eyJrIjoiUElDSyJ9",
	} {
		query := q("WH1", "2027-01-01", "2027-01-31")
		query.Cursor = cursor
		if _, err := r.Coverage(ctx, query); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("%s: err = %v, want invalid-list-query", name, err)
		}
	}
}

func seedDays(t *testing.T, store *memory.KPIStore, days int, paths ...string) {
	t.Helper()
	uc := &usecases.ProjectKPI{Store: store}
	n := 0
	apply := func(f kpi.Fact) {
		n++
		if _, err := uc.Execute(context.Background(), kpiEvent(fmt.Sprintf("seed-%d", n)), f); err != nil {
			t.Fatal(err)
		}
	}
	for d := range days {
		id := shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", d+1))
		apply(kpi.ShiftFact{Shift: id, Site: "WH1", Date: shared.LocalDate{Year: 2027, Month: 1, Day: 4}.AddDays(d), Code: "S1", Version: 1})
		for _, p := range paths {
			apply(kpi.CoverageFact{Site: "WH1", Shift: id, Path: shared.QualificationName(p), Required: 4, Published: 3, Version: 1})
		}
	}
}

func TestPagesAreWalkedByTheTokenAndAddUpToTheList(t *testing.T) {
	store := memory.NewKPIStore()
	seedDays(t, store, 4, "A", "B", "C") // 12 rows
	r := reports(store)
	ctx := context.Background()
	for _, limit := range []int{1, 3, 5, 6, 11, 12, 13} {
		query := q("WH1", "2027-01-01", "2027-01-31")
		query.Limit = limit
		var got []kpi.CoverageRow
		pages := 0
		for {
			page, err := r.Coverage(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) > limit {
				t.Fatalf("limit %d: a page of %d rows", limit, len(page.Items))
			}
			got = append(got, page.Items...)
			pages++
			if page.NextCursor == "" {
				break
			}
			if len(page.Items) != limit {
				t.Fatalf("limit %d: a short page of %d rows has a next cursor", limit, len(page.Items))
			}
			query.Cursor = page.NextCursor
		}
		if len(got) != 12 {
			t.Fatalf("limit %d: %d rows over %d pages, want 12", limit, len(got), pages)
		}
		if want := (12 + limit - 1) / limit; pages != want {
			t.Errorf("limit %d: %d pages, want %d (an exact multiple has no empty page after it)", limit, pages, want)
		}
	}
}

func TestAReportCostsOneStatementWhateverTheDataHolds(t *testing.T) {
	for _, days := range []int{1, 20} {
		store := memory.NewKPIStore()
		seedDays(t, store, days, "A", "B", "C")
		before := store.Statements
		if _, err := reports(store).Coverage(context.Background(), q("WH1", "2027-01-01", "2027-02-28")); err != nil {
			t.Fatal(err)
		}
		if got := store.Statements - before; got != 1 {
			t.Errorf("%d days: a list ran %d statements, want 1", days, got)
		}
		before = store.Statements
		if _, err := reports(store).Summary(context.Background(), q("WH1", "2027-01-01", "2027-02-28")); err != nil {
			t.Fatal(err)
		}
		if got := store.Statements - before; got != 1 {
			t.Errorf("%d days: a summary ran %d statements, want 1", days, got)
		}
	}
}

func TestASummaryTakesNoPage(t *testing.T) {
	r := reports(memory.NewKPIStore())
	for name, query := range map[string]usecases.KPIQuery{
		"a limit":  {Site: "WH1", From: "2027-01-01", To: "2027-01-31", Limit: 10},
		"a cursor": {Site: "WH1", From: "2027-01-01", To: "2027-01-31", Cursor: "e30"},
	} {
		if _, err := r.Summary(context.Background(), query); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestTheAdherenceReadsHeadsAsOfTheClockOfTheService(t *testing.T) {
	store := memory.NewKPIStore()
	uc := &usecases.ProjectKPI{Store: store}
	date := shared.LocalDate{Year: 2027, Month: 1, Day: 20}
	apply := func(id string, f kpi.Fact) {
		if _, err := uc.Execute(context.Background(), kpiEvent(id), f); err != nil {
			t.Fatal(err)
		}
	}
	apply("a", kpi.ShiftFact{Shift: kpiShiftID, Site: "WH1", Date: date, Code: "S1", Version: 1})
	apply("b", kpi.AssignmentFact{Site: "WH1", Shift: kpiShiftID, Associate: "A-1", Present: true, Start: kpiNow, End: kpiNow.Add(8 * time.Hour), Version: 1})
	got, err := reports(store).Adherence(context.Background(), q("WH1", "2027-01-20", "2027-01-20"))
	if err != nil || len(got.Items) != 1 || got.Items[0].Heads != 1 {
		t.Fatalf("a shift that starts at the clock has started: %+v, %v", got, err)
	}
	late := &usecases.KPIReports{Reader: store, Clock: memory.NewFixedClock(kpiNow.Add(-time.Second))}
	got, err = late.Adherence(context.Background(), q("WH1", "2027-01-20", "2027-01-20"))
	if err != nil || len(got.Items) != 0 {
		t.Fatalf("a shift a second ahead of the clock has not started: %+v, %v", got, err)
	}
}

func TestFreshnessIsTheClockMinusTheNewestEventAndNeverNegative(t *testing.T) {
	store := memory.NewKPIStore()
	r := reports(store)
	f, err := r.Freshness(context.Background())
	if err != nil || f.Known {
		t.Fatalf("an empty projection is not fresh or stale: %+v, %v", f, err)
	}
	uc := &usecases.ProjectKPI{Store: store}
	if _, err := uc.Execute(context.Background(), repository.KPIEvent{ID: "e", Type: "t", Time: kpiNow.Add(-90 * time.Second)}, goodShift()); err != nil {
		t.Fatal(err)
	}
	f, err = r.Freshness(context.Background())
	if err != nil || !f.Known || f.Lag != 90*time.Second || !f.LastEventAt.Equal(kpiNow.Add(-90*time.Second)) {
		t.Fatalf("freshness = %+v, %v", f, err)
	}
	ahead := &usecases.KPIReports{Reader: store, Clock: memory.NewFixedClock(kpiNow.Add(-5 * time.Minute))}
	if f, _ = ahead.Freshness(context.Background()); f.Lag != 0 {
		t.Errorf("an event ahead of the clock has a lag of %v, want 0", f.Lag)
	}
}
