package usecases_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func listed(t *testing.T, e *senv, q usecases.ScheduleQuery) ([]string, string) {
	t.Helper()
	page, err := e.svc.ListSchedules(context.Background(), q)
	must(t, err)
	var keys []string
	for _, v := range page.Items {
		keys = append(keys, v.Site+"@"+v.From)
	}
	return keys, page.NextCursor
}

func TestListSchedulesPagesByKeysetInByteOrderOfSiteThenDay(t *testing.T) {
	e := newSchedEnv(t)
	for _, r := range []usecases.ScheduleRef{
		{Site: "WH2", From: "2026-12-21", To: "2026-12-27"}, {Site: "WH1", From: "2027-01-04", To: "2027-01-10"}, {Site: "WH1", From: "2026-12-21", To: "2026-12-27"},
		{Site: "a1", From: "2026-12-21", To: "2026-12-27"}, {Site: "B2", From: "2026-12-21", To: "2026-12-27"},
	} {
		e.open(r)
	}
	want := []string{"B2@2026-12-21", "WH1@2026-12-21", "WH1@2027-01-04", "WH2@2026-12-21", "a1@2026-12-21"}
	for _, size := range []int{1, 2, 5} {
		var got []string
		cursor := ""
		for range 10 {
			keys, next := listed(t, e, usecases.ScheduleQuery{Limit: size, Cursor: cursor})
			got = append(got, keys...)
			if cursor = next; cursor == "" {
				break
			}
			if len(keys) != size {
				t.Fatalf("a page with a next cursor holds %d, want %d", len(keys), size)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("pages of %d: %v, want %v", size, got, want)
		}
	}
	if keys, next := listed(t, e, usecases.ScheduleQuery{Limit: 5}); len(keys) != 5 || next != "" {
		t.Fatalf("a last full page: %v, %q", keys, next)
	}
}

func TestListSchedulesFiltersAndCountsCancelledAssignments(t *testing.T) {
	e := newSchedEnv(t)
	e.person("A1", "WH1")
	e.open(ref)
	e.open(usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2027-01-17"})
	s1 := e.shift("WH1", "S1", "2026-12-22", "08:00", "16:00")
	e.mustAssign(ref, "A1", s1)
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cal.CancelShift(context.Background(), s1, "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	page, err := e.svc.ListSchedules(context.Background(), usecases.ScheduleQuery{Status: "PUBLISHED"})
	must(t, err)
	if len(page.Items) != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
	v := page.Items[0]
	if v.Site != "WH1" || v.Status != "PUBLISHED" || v.AssignmentCount != 1 || v.CancelledAssignments != 1 || v.Version != 3 || v.PublishedAt != "2026-12-20T12:00:00Z" {
		t.Fatalf("summary = %+v", v)
	}
	for q, want := range map[usecases.ScheduleQuery][]string{
		{Site: "WH2"}: {"WH2@2026-12-21"}, {Status: "DRAFT"}: {"WH2@2026-12-21"}, {Site: "WH1", Status: "DRAFT"}: nil, {Site: "WH3"}: nil,
	} {
		if keys, _ := listed(t, e, q); !slices.Equal(keys, want) {
			t.Errorf("%+v: %v, want %v", q, keys, want)
		}
	}
}

func TestListSchedulesRefusesWhatItCannotServe(t *testing.T) {
	e := newSchedEnv(t)
	for name, q := range map[string]usecases.ScheduleQuery{
		"a limit over the maximum": {Limit: usecases.MaxListLimit + 1}, "a negative limit": {Limit: -1}, "an unknown status": {Status: "OPEN"},
		"a cursor that is not base64": {Cursor: "%%%"}, "a cursor that is not a key": {Cursor: "e30"}, "a cursor of a bad site": {Cursor: "eyJzIjoiICIsImYiOiIyMDI2LTEyLTIxIiwidCI6IjIwMjYtMTItMjcifQ"},
	} {
		if _, err := e.svc.ListSchedules(context.Background(), q); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("%s: %v, want ErrInvalidListQuery", name, err)
		}
	}
	if _, err := e.svc.ListSchedules(context.Background(), usecases.ScheduleQuery{Site: " "}); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Errorf("a blank site: %v", err)
	}
}

func TestListSchedulesServesTheDefaultAndTheMaximumPage(t *testing.T) {
	e := newSchedEnv(t)
	e.open(ref)
	for _, limit := range []int{0, 1, usecases.MaxListLimit} {
		if keys, _ := listed(t, e, usecases.ScheduleQuery{Limit: limit}); len(keys) != 1 {
			t.Errorf("limit %d: %v", limit, keys)
		}
	}
}
