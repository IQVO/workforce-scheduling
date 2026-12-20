package usecases_test

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// listEnv holds five day shifts on 2026-12-21..25 (ids 1..5) and a night shift on the 21st (id 6);
// the shift of the 23rd is cancelled.
func listEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.define("S1", daySpec())
	e.define("NIGHT", nightSpec())
	if _, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2026-12-25"); err != nil {
		t.Fatal(err)
	}
	e.schedule("NIGHT", "2026-12-21")
	e.cancel(memory.SeqId(3).String())
	return e
}

func (e *env) listIds(q usecases.ShiftQuery) []string {
	e.t.Helper()
	page, err := e.svc.ListShifts(context.Background(), q)
	must(e.t, err)
	var out []string
	for _, s := range page.Items {
		out = append(out, s.Id)
	}
	return out
}

func seq(ns ...int) []string {
	var out []string
	for _, n := range ns {
		out = append(out, memory.SeqId(n).String())
	}
	return out
}

func TestListShiftsFilters(t *testing.T) {
	e := listEnv(t)
	cases := []struct {
		name string
		q    usecases.ShiftQuery
		want []string
	}{
		// 2026-12-21: the night shift starts at 01:00Z on the 22nd, after the day shift at 06:00Z.
		{"site", usecases.ShiftQuery{Site: "WH1"}, seq(1, 6, 2, 3, 4, 5)},
		{"another site", usecases.ShiftQuery{Site: "WH2"}, nil},
		{"from", usecases.ShiftQuery{Site: "WH1", From: "2026-12-24"}, seq(4, 5)},
		{"to", usecases.ShiftQuery{Site: "WH1", To: "2026-12-21"}, seq(1, 6)},
		{"code", usecases.ShiftQuery{Site: "WH1", Code: "NIGHT"}, seq(6)},
		{"cancelled", usecases.ShiftQuery{Site: "WH1", Status: "CANCELLED"}, seq(3)},
		{"scheduled", usecases.ShiftQuery{Site: "WH1", Status: "SCHEDULED", From: "2026-12-22", To: "2026-12-24"}, seq(2, 4)},
	}
	for _, c := range cases {
		if got := e.listIds(c.q); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestListShiftsPagesByCursor(t *testing.T) {
	e := listEnv(t)
	q := usecases.ShiftQuery{Site: "WH1", Limit: 2}
	var got [][]string
	for pages := 0; pages < 10; pages++ {
		page, err := e.svc.ListShifts(context.Background(), q)
		must(t, err)
		var ids []string
		for _, s := range page.Items {
			ids = append(ids, s.Id)
		}
		got = append(got, ids)
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	want := [][]string{seq(1, 6), seq(2, 3), seq(4, 5)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
}

func TestListShiftsAnswersEmptyPageWithoutCursor(t *testing.T) {
	page, err := newEnv(t).svc.ListShifts(context.Background(), usecases.ShiftQuery{Site: "WH1"})
	if err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("page = %#v, %v", page, err)
	}
}

// A page that ends exactly at the last row has no cursor.
func TestListShiftsLastFullPageHasNoCursor(t *testing.T) {
	e := listEnv(t)
	page, err := e.svc.ListShifts(context.Background(), usecases.ShiftQuery{Site: "WH1", Limit: 6})
	if err != nil || len(page.Items) != 6 || page.NextCursor != "" {
		t.Fatalf("page = %d items, cursor %q, %v", len(page.Items), page.NextCursor, err)
	}
}

func TestListShiftsRefusals(t *testing.T) {
	e := listEnv(t)
	token := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	rows := []struct {
		name string
		q    usecases.ShiftQuery
		want error
	}{
		{"blank site", usecases.ShiftQuery{}, shared.ErrInvalidSiteCode},
		{"negative limit", usecases.ShiftQuery{Site: "WH1", Limit: -1}, usecases.ErrInvalidListQuery},
		{"limit over the maximum", usecases.ShiftQuery{Site: "WH1", Limit: usecases.MaxListLimit + 1}, usecases.ErrInvalidListQuery},
		{"bad status", usecases.ShiftQuery{Site: "WH1", Status: "DONE"}, usecases.ErrInvalidListQuery},
		{"bad from", usecases.ShiftQuery{Site: "WH1", From: "yesterday"}, shared.ErrInvalidLocalDate},
		{"bad to", usecases.ShiftQuery{Site: "WH1", To: "2026-02-31"}, shared.ErrInvalidLocalDate},
		{"to before from", usecases.ShiftQuery{Site: "WH1", From: "2026-12-22", To: "2026-12-21"}, calendar.ErrInvalidRange},
		{"bad code", usecases.ShiftQuery{Site: "WH1", Code: "a b"}, shared.ErrInvalidShiftCode},
		{"cursor is not base64", usecases.ShiftQuery{Site: "WH1", Cursor: "***"}, usecases.ErrInvalidListQuery},
		{"cursor is not json", usecases.ShiftQuery{Site: "WH1", Cursor: token("x")}, usecases.ErrInvalidListQuery},
		{"cursor date is bad", usecases.ShiftQuery{Site: "WH1", Cursor: token(`{"d":"x","s":"2026-12-21T06:00:00Z","i":"` + seq(1)[0] + `"}`)}, usecases.ErrInvalidListQuery},
		{"cursor instant is bad", usecases.ShiftQuery{Site: "WH1", Cursor: token(`{"d":"2026-12-21","s":"x","i":"` + seq(1)[0] + `"}`)}, usecases.ErrInvalidListQuery},
		{"cursor id is bad", usecases.ShiftQuery{Site: "WH1", Cursor: token(`{"d":"2026-12-21","s":"2026-12-21T06:00:00Z","i":"x"}`)}, usecases.ErrInvalidListQuery},
	}
	for _, r := range rows {
		if _, err := e.svc.ListShifts(context.Background(), r.q); !errors.Is(err, r.want) {
			t.Fatalf("%s: error = %v, want %v", r.name, err, r.want)
		}
	}
	if _, err := e.svc.ListShifts(context.Background(), usecases.ShiftQuery{Site: "WH1", Limit: usecases.MaxListLimit}); err != nil {
		t.Fatalf("the maximum limit is allowed: %v", err)
	}
}
