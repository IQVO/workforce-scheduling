package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestOpenScheduleCreatesADraftAndRaisesNothing(t *testing.T) {
	e := newSchedEnv(t)
	v := e.open(ref)
	want := "WH1 2026-12-21 2027-01-17 DRAFT 1 0 0 0 2026-12-20T12:00:00Z 2026-12-20T12:00:00Z "
	got := fmt.Sprint(v.Site, " ", v.From, " ", v.To, " ", v.Status, " ", v.Version, " ", v.AssignmentCount, " ", v.LateChanges, " ", v.CancelledAssignments, " ", v.OpenedAt, " ", v.UpdatedAt, " ", v.PublishedAt)
	if got != want {
		t.Fatalf("view = %q, want %q", got, want)
	}
	if n := len(e.store.EventNames()); n != 0 || e.clock.reads != 1 {
		t.Fatalf("events %d, clock reads %d: a draft raises nothing and a command reads the clock once", n, e.clock.reads)
	}
}

func TestOpenScheduleRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		r    usecases.ScheduleRef
		want error
	}{
		"the same key":            {ref, schedule.ErrScheduleExists},
		"an overlapping period":   {usecases.ScheduleRef{Site: "WH1", From: "2027-01-10", To: "2027-01-31"}, schedule.ErrScheduleOverlaps},
		"42 days":                 {usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2027-01-31"}, nil},
		"43 days":                 {usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2027-02-01"}, schedule.ErrInvalidPeriod},
		"ends before it starts":   {usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2026-12-20"}, schedule.ErrInvalidPeriod},
		"not a date":              {usecases.ScheduleRef{Site: "WH2", From: "21/12/2026", To: "2026-12-22"}, shared.ErrInvalidLocalDate},
		"not an end date":         {usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "soon"}, shared.ErrInvalidLocalDate},
		"a blank site":            {usecases.ScheduleRef{Site: " ", From: "2026-12-21", To: "2026-12-22"}, shared.ErrInvalidSiteCode},
		"another site, same days": {usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2027-01-17"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSchedEnv(t)
			e.open(ref)
			before := e.fingerprint()
			_, err := e.svc.OpenSchedule(context.Background(), tc.r)
			if tc.want == nil {
				must(t, err)
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if e.fingerprint() != before {
				t.Fatal("a refused open changed the store")
			}
		})
	}
}

func TestGetScheduleReturnsTheAssignmentsAndCountsTheCancelledOnes(t *testing.T) {
	e := newSchedEnv(t)
	e.person("A1", "WH1")
	e.person("A2", "WH1")
	e.open(ref)
	s1, s2 := e.shift("WH1", "S1", "2026-12-22", "08:00", "16:00"), e.shift("WH1", "S2", "2026-12-23", "08:00", "16:00")
	e.mustAssign(ref, "A2", s1)
	e.mustAssign(ref, "A1", s2)
	e.mustAssign(ref, "A1", s1)
	v, err := e.svc.GetSchedule(context.Background(), ref)
	must(t, err)
	if v.Version != 4 || v.AssignmentCount != 3 || v.CancelledAssignments != 0 || len(v.Assignments) != 3 {
		t.Fatalf("view = %+v", v)
	}
	wantRows := []views.AssignmentView{
		{AssociateId: "A1", ScheduledShiftId: s1, ShiftDate: "2026-12-22", ShiftStart: "2026-12-22T08:00:00Z", ShiftEnd: "2026-12-22T16:00:00Z"},
		{AssociateId: "A1", ScheduledShiftId: s2, ShiftDate: "2026-12-23", ShiftStart: "2026-12-23T08:00:00Z", ShiftEnd: "2026-12-23T16:00:00Z"},
		{AssociateId: "A2", ScheduledShiftId: s1, ShiftDate: "2026-12-22", ShiftStart: "2026-12-22T08:00:00Z", ShiftEnd: "2026-12-22T16:00:00Z"},
	}
	if !slices.Equal(v.Assignments, wantRows) {
		t.Fatalf("assignments = %+v, want %+v (sorted by associate, then shift)", v.Assignments, wantRows)
	}
	if _, err := e.cal.CancelShift(context.Background(), s1, "SITE_CLOSED"); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.GetSchedule(context.Background(), ref)
	must(t, err)
	if again.CancelledAssignments != 2 || again.AssignmentCount != 3 || again.Version != 4 {
		t.Fatalf("after a cancel: %+v", again)
	}
}

func TestGetScheduleOfAMissingKeyIsNotFoundBothWays(t *testing.T) {
	e := newSchedEnv(t)
	_, err := e.svc.GetSchedule(context.Background(), ref)
	if !errors.Is(err, usecases.ErrScheduleNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "work schedule WH1/2026-12-21/2027-01-17 was not found" {
		t.Fatalf("text = %q", err)
	}
	for name, r := range map[string]usecases.ScheduleRef{
		"a bad site": {Site: "", From: "2026-12-21", To: "2027-01-17"}, "a bad period": {Site: "WH1", From: "2026-12-21", To: "2028-01-17"},
	} {
		if _, err := e.svc.GetSchedule(context.Background(), r); err == nil || errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%s: err = %v, want a value error", name, err)
		}
	}
}
