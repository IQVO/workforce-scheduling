package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

func (e *senv) coverageService() *usecases.CoverageService {
	return usecases.NewCoverageService(e.store.CoverageReader())
}

func TestGetCoverageAnswersTheRowOrNotFound(t *testing.T) {
	e, sh := ready(t)
	e.mustRecord("e1", planFor(sh["mon"], "PICK", 3, 1))
	v, err := e.coverageService().GetCoverage(context.Background(), sh["mon"], "PICK")
	must(t, err)
	if v.Site != "WH1" || v.ScheduledShiftId != sh["mon"] || v.PathId != "PICK" || v.RequiredHeads != 3 || v.GapHeads != 3 || v.RequiredVersion != 1 || v.Version != 1 || v.UpdatedAt != "2026-12-20T12:00:00Z" {
		t.Fatalf("view = %+v", v)
	}
	_, err = e.coverageService().GetCoverage(context.Background(), sh["tue"], "PICK")
	if !errors.Is(err, usecases.ErrCoverageNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a missing row = %v", err)
	}
	for _, c := range [][2]string{{"nope", "PICK"}, {sh["mon"], ""}, {sh["mon"], "P\x00"}} {
		if _, err := e.coverageService().GetCoverage(context.Background(), c[0], c[1]); err == nil || errors.Is(err, ports.ErrNotFound) {
			t.Errorf("Get(%q,%q) = %v, want a validation error", c[0], c[1], err)
		}
	}
}

func TestListCoverageFiltersAndPages(t *testing.T) {
	e, sh := ready(t)
	for i, p := range []string{"PACK", "PICK", "ZONE"} {
		e.mustRecord(fmt.Sprintf("e%d", i), planFor(sh["mon"], p, i, 1))
		r := planFor(sh["tue"], p, i, 1)
		r.Key.ShiftId = "OTHER"
		e.mustRecord(fmt.Sprintf("f%d", i), r)
	}
	svc, ctx := e.coverageService(), context.Background()
	var walked []string
	cursor := ""
	for {
		page, err := svc.ListCoverage(ctx, usecases.CoverageQuery{Limit: 4, Cursor: cursor})
		must(t, err)
		for _, v := range page.Items {
			walked = append(walked, v.ScheduledShiftId[len(v.ScheduledShiftId)-1:]+v.PathId)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(walked) != 6 {
		t.Fatalf("walked %v", walked)
	}
	for name, q := range map[string]usecases.CoverageQuery{
		"site": {Site: "WH1"}, "shift": {ScheduledShiftId: sh["mon"]}, "path": {PathId: "PICK"}, "open": {Gap: "open"}, "closed": {Gap: "closed"},
	} {
		page, err := svc.ListCoverage(ctx, q)
		must(t, err)
		want := map[string]int{"site": 6, "shift": 3, "path": 2, "open": 4, "closed": 2}[name]
		if len(page.Items) != want {
			t.Errorf("%s: %d rows, want %d", name, len(page.Items), want)
		}
	}
}

func TestListCoverageRefusesWhatItCannotServe(t *testing.T) {
	e, sh := ready(t)
	svc := e.coverageService()
	for name, q := range map[string]usecases.CoverageQuery{
		"limit above the cap": {Limit: usecases.MaxListLimit + 1}, "negative limit": {Limit: -1}, "a gap that is neither": {Gap: "half"},
		"a cursor that is not base64": {Cursor: "%%%"}, "a cursor that is not json": {Cursor: "e30"}, "a site that is blank": {Site: " "},
		"a shift that is no id": {ScheduledShiftId: "nope"}, "a path with a NUL": {PathId: "P\x00"},
		"a cursor of nothing": {Cursor: "e30"}, "a cursor of a bad key": {Cursor: "eyJzIjoiV0gxIiwiaSI6Im5vIiwicCI6IlAifQ"},
	} {
		if _, err := svc.ListCoverage(context.Background(), q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	_ = sh
}

func TestListUnmatchedPagesTheLegacyPlans(t *testing.T) {
	e, sh := ready(t)
	for i, id := range []string{"B", "A", "C"} {
		r := legacyPlan("PICK", i, 1)
		r.Key.ShiftId = id
		e.mustRecord("e"+id, r)
	}
	e.mustRecord("m", planFor(sh["mon"], "PICK", 1, 1))
	svc, ctx := e.coverageService(), context.Background()
	page, err := svc.ListUnmatched(ctx, 2, "")
	must(t, err)
	if page.Count != 3 || len(page.Items) != 2 || page.Items[0].ShiftId != "A" || page.Items[1].ShiftId != "B" || page.NextCursor == "" || page.Items[0].HeadsSource != "request" || page.Items[0].ShiftStart != "" {
		t.Fatalf("page = %+v", page)
	}
	next, err := svc.ListUnmatched(ctx, 2, page.NextCursor)
	must(t, err)
	if next.Count != 3 || len(next.Items) != 1 || next.Items[0].ShiftId != "C" || next.NextCursor != "" {
		t.Fatalf("next = %+v", next)
	}
}

func TestListUnmatchedRefusesWhatItCannotServe(t *testing.T) {
	e, _ := ready(t)
	svc, ctx := e.coverageService(), context.Background()
	for _, c := range []string{"%%%", "e30", "eyJzIjoiIiwiaSI6IiIsInAiOiIifQ"} {
		if _, err := svc.ListUnmatched(ctx, 2, c); err == nil {
			t.Errorf("cursor %q accepted", c)
		}
	}
	if _, err := svc.ListUnmatched(ctx, usecases.MaxListLimit+1, ""); err == nil {
		t.Error("a limit above the cap was accepted")
	}
}
