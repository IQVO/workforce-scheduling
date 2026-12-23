package usecases_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestGetProfileRefusals(t *testing.T) {
	e := newProfileEnv(t)
	if _, err := e.svc.GetProfile(context.Background(), " "); !errors.Is(err, shared.ErrInvalidAssociateId) {
		t.Fatalf("blank id: %v", err)
	}
	if _, err := e.svc.GetProfile(context.Background(), "ZZ"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

// The view lists every qualification, expired ones too, sorted by name, and an empty list is an
// empty slice.
func TestGetProfileListsTheQualificationsSortedAndNeverNil(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	v, err := e.svc.GetProfile(context.Background(), "A100")
	must(t, err)
	if v.Qualifications == nil || len(v.Qualifications) != 0 {
		t.Fatalf("a profile without qualifications has %#v", v.Qualifications)
	}
	e.grant("A100", "reach", "2026-12-01", "")
	e.grant("A100", "Reach", "2026-12-01", "2026-12-24")
	e.grant("A100", "Forklift", "2026-12-01", "2026-12-21")
	e.clock.Set(e.clock.Now().AddDate(0, 0, 10)) // the 30th: the first two windows ended, nothing is revoked
	v, err = e.svc.GetProfile(context.Background(), "A100")
	must(t, err)
	want := []views.QualificationView{
		{Name: "Forklift", ValidFrom: "2026-12-01", ValidUntil: "2026-12-21"},
		{Name: "Reach", ValidFrom: "2026-12-01", ValidUntil: "2026-12-24"},
		{Name: "reach", ValidFrom: "2026-12-01"},
	}
	if !reflect.DeepEqual(v.Qualifications, want) {
		t.Fatalf("qualifications = %+v", v.Qualifications)
	}
}

// seedMany registers n employees A000.. at WH1, every third at WH2 as an agency worker.
func seedMany(e *penv, n int) {
	for i := range n {
		cmd := employeeCmd(fmt.Sprintf("A%03d", i))
		if i%3 == 2 {
			cmd = agencyCmd(cmd.AssociateId)
		}
		e.register(cmd)
	}
}

func itemIds(p views.WorkProfilePage) []string {
	out := make([]string, 0, len(p.Items))
	for _, v := range p.Items {
		out = append(out, v.AssociateId)
	}
	return out
}

func TestListProfilesWithoutALimitServesTheDefaultPage(t *testing.T) {
	e := newProfileEnv(t)
	seedMany(e, usecases.DefaultListLimit+1)
	page, err := e.svc.ListProfiles(context.Background(), usecases.ProfileQuery{})
	must(t, err)
	if len(page.Items) != usecases.DefaultListLimit || page.NextCursor == "" || usecases.DefaultListLimit != 100 {
		t.Fatalf("page of %d items, cursor %q", len(page.Items), page.NextCursor)
	}
	rest, err := e.svc.ListProfiles(context.Background(), usecases.ProfileQuery{Cursor: page.NextCursor})
	must(t, err)
	if !reflect.DeepEqual(itemIds(rest), []string{"A100"}) || rest.NextCursor != "" {
		t.Fatalf("last page = %v, cursor %q", itemIds(rest), rest.NextCursor)
	}
}

func TestListProfilesPagesInOrderWithoutRepeatingARow(t *testing.T) {
	e := newProfileEnv(t)
	seedMany(e, 7)
	for _, limit := range []int{1, 2, 3, 6, 7, 8, 500} {
		var all []string
		cursor := ""
		for range 20 {
			page, err := e.svc.ListProfiles(context.Background(), usecases.ProfileQuery{Limit: limit, Cursor: cursor})
			must(t, err)
			if page.Items == nil || len(page.Items) > limit {
				t.Fatalf("limit %d: %d items", limit, len(page.Items))
			}
			all = append(all, itemIds(page)...)
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		if !reflect.DeepEqual(all, []string{"A000", "A001", "A002", "A003", "A004", "A005", "A006"}) {
			t.Fatalf("limit %d served %v", limit, all)
		}
	}
	// A page that ends exactly at the last row has no cursor.
	page, err := e.svc.ListProfiles(context.Background(), usecases.ProfileQuery{Limit: 7})
	must(t, err)
	if page.NextCursor != "" || len(page.Items) != 7 {
		t.Fatalf("exact page: %d items, cursor %q", len(page.Items), page.NextCursor)
	}
}

func TestListProfilesAnEmptyStoreIsAnEmptyPage(t *testing.T) {
	page, err := newProfileEnv(t).svc.ListProfiles(context.Background(), usecases.ProfileQuery{})
	if err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("page = %#v, %v", page, err)
	}
}

func TestListProfilesFilters(t *testing.T) {
	e := newProfileEnv(t)
	seedMany(e, 6) // A002 and A005 are agency workers at WH2
	e.grant("A000", "Forklift", "2026-12-21", "2026-12-23")
	e.grant("A002", "Forklift", "2026-12-01", "")
	e.grant("A003", "forklift", "2026-12-01", "")
	for name, c := range map[string]struct {
		q    usecases.ProfileQuery
		want []string
	}{
		"site":                {usecases.ProfileQuery{Site: "WH2"}, []string{"A002", "A005"}},
		"padded site":         {usecases.ProfileQuery{Site: " WH2 "}, []string{"A002", "A005"}},
		"employment":          {usecases.ProfileQuery{Employment: "AGENCY"}, []string{"A002", "A005"}},
		"employees":           {usecases.ProfileQuery{Employment: "EMPLOYEE"}, []string{"A000", "A001", "A003", "A004"}},
		"qualified":           {usecases.ProfileQuery{QualifiedFor: "Forklift", On: "2026-12-22"}, []string{"A000", "A002"}},
		"qualified, the edge": {usecases.ProfileQuery{QualifiedFor: "Forklift", On: "2026-12-23"}, []string{"A000", "A002"}},
		"qualified, past it":  {usecases.ProfileQuery{QualifiedFor: "Forklift", On: "2026-12-24"}, []string{"A002"}},
		"qualified, before":   {usecases.ProfileQuery{QualifiedFor: "Forklift", On: "2026-11-30"}, nil},
		"name case":           {usecases.ProfileQuery{QualifiedFor: "forklift", On: "2026-12-22"}, []string{"A003"}},
		"everything":          {usecases.ProfileQuery{Site: "WH1", Employment: "EMPLOYEE", QualifiedFor: "Forklift", On: "2026-12-22"}, []string{"A000"}},
	} {
		page, err := e.svc.ListProfiles(context.Background(), c.q)
		must(t, err)
		if got := itemIds(page); !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Errorf("%s = %v, want %v", name, got, c.want)
		}
	}
}

func TestListQualifiedIsAThinViewOverListProfiles(t *testing.T) {
	e := newProfileEnv(t)
	seedMany(e, 6)
	for _, id := range []string{"A000", "A001", "A002", "A004"} {
		e.grant(id, "Forklift", "2026-12-21", "2026-12-23")
	}
	ctx := context.Background()
	all, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Qualification: "Forklift", On: "2026-12-23"})
	must(t, err)
	if got := itemIds(all); !reflect.DeepEqual(got, []string{"A000", "A001", "A002", "A004"}) {
		t.Fatalf("every site = %v", got)
	}
	site, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Site: "WH2", Qualification: "Forklift", On: "2026-12-23"})
	must(t, err)
	if got := itemIds(site); !reflect.DeepEqual(got, []string{"A002"}) {
		t.Fatalf("one site = %v", got)
	}
	first, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Qualification: "Forklift", On: "2026-12-23", Limit: 3})
	must(t, err)
	next, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Qualification: "Forklift", On: "2026-12-23", Limit: 3, Cursor: first.NextCursor})
	must(t, err)
	if len(first.Items) != 3 || !reflect.DeepEqual(itemIds(next), []string{"A004"}) || next.NextCursor != "" {
		t.Fatalf("paging: %v then %v", itemIds(first), itemIds(next))
	}
	if page, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Qualification: "Forklift", On: "2026-12-24"}); err != nil || len(page.Items) != 0 {
		t.Fatalf("the day after every window: %v, %v", itemIds(page), err)
	}
}

func TestListQueriesAreRefusedBeforeTheStoreIsRead(t *testing.T) {
	badCursor := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	invalid := usecases.ErrInvalidListQuery
	for name, c := range map[string]struct {
		q    usecases.ProfileQuery
		want error
	}{
		"negative limit":        {usecases.ProfileQuery{Limit: -1}, invalid},
		"501 rows":              {usecases.ProfileQuery{Limit: 501}, invalid},
		"unknown employment":    {usecases.ProfileQuery{Employment: "agency"}, invalid},
		"qualification, no day": {usecases.ProfileQuery{QualifiedFor: "Forklift"}, invalid},
		"day, no qualification": {usecases.ProfileQuery{On: "2026-12-21"}, invalid},
		"bad site":              {usecases.ProfileQuery{Site: "\x00"}, shared.ErrInvalidSiteCode},
		"bad qualification":     {usecases.ProfileQuery{QualifiedFor: "a\nb", On: "2026-12-21"}, shared.ErrInvalidQualificationName},
		"bad day":               {usecases.ProfileQuery{QualifiedFor: "Forklift", On: "2026-02-30"}, shared.ErrInvalidLocalDate},
		"cursor not base64":     {usecases.ProfileQuery{Cursor: "***"}, invalid},
		"cursor not json":       {usecases.ProfileQuery{Cursor: badCursor("nope")}, invalid},
		"cursor with a bad id":  {usecases.ProfileQuery{Cursor: badCursor(`{"a":" x"}`)}, invalid},
		"cursor with no id":     {usecases.ProfileQuery{Cursor: badCursor(`{}`)}, invalid},
	} {
		e, fail, _ := brokenProfileEnv(t)
		fail["list"] = true // a query that reaches the store would fail with errBoom instead
		if _, err := e.svc.ListProfiles(context.Background(), c.q); !errors.Is(err, c.want) || errors.Is(err, errBoom) {
			t.Errorf("%s: error = %v, want %v", name, err, c.want)
		}
	}
	e := newProfileEnv(t)
	for _, limit := range []int{1, 500} {
		if _, err := e.svc.ListProfiles(context.Background(), usecases.ProfileQuery{Limit: limit}); err != nil {
			t.Errorf("limit %d: %v", limit, err)
		}
	}
	for name, q := range map[string]usecases.QualifiedQuery{
		"no qualification": {On: "2026-12-21"}, "no day": {Qualification: "Forklift"}, "bad day": {Qualification: "Forklift", On: "x"},
		"bad name": {Qualification: " ", On: "2026-12-21"},
	} {
		if _, err := e.svc.ListQualified(context.Background(), q); err == nil || errors.Is(err, errBoom) {
			t.Errorf("ListQualified %s: error = %v", name, err)
		}
	}
}
