package repocontract

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// seedProfiles stores seven profiles whose ids sort bytewise: A1, B2, Z9, a1, aa, b1, then a one
// that starts with a multi-byte letter. Sites, employment and qualifications vary.
func seedProfiles(t *testing.T, e Env) {
	t.Helper()
	rows := []struct {
		id, site, engaged string
		quals             [][3]string
	}{
		{"b1", "WH1", "", [][3]string{{"Forklift", "2026-12-10", "2026-12-20"}}},
		{"A1", "WH1", "2027-03-31", [][3]string{{"Forklift", "2026-12-15", ""}, {"Reach", "2026-12-01", ""}}},
		{"é1", "WH2", "", nil},
		{"Z9", "WH2", "2027-01-31", [][3]string{{"forklift", "2026-12-01", ""}}},
		{"a1", "WH1", "", [][3]string{{"Forklift", "2026-12-15", "2026-12-15"}}},
		{"B2", "WH1", "", nil},
		{"aa", "WH3", "2027-06-30", [][3]string{{"Reach", "2026-12-10", "2026-12-12"}}},
	}
	for _, r := range rows {
		p := newProfile(t, shared.AssociateId(r.id), shared.SiteCode(r.site), r.engaged)
		saveProfile(t, e, p)
		for _, q := range r.quals {
			grantAndSave(t, e, p, q[0], q[1], q[2])
		}
	}
}

func listProfiles(t *testing.T, e Env, f repository.ProfileFilter) []string {
	t.Helper()
	got, err := e.Profiles.List(context.Background(), f)
	must(t, err)
	out := make([]string, 0, len(got))
	for _, p := range got {
		out = append(out, p.AssociateId().String())
	}
	return out
}

// pageAllProfiles follows the keyset until a short page. A keyset that repeats a row never reaches
// a short page, so the walk fails after as many pages as there are rows plus two.
func pageAllProfiles(t *testing.T, e Env, f repository.ProfileFilter) []string {
	t.Helper()
	all := f
	all.Limit, all.After = 1<<20, ""
	maxPages := len(listProfiles(t, e, all)) + 2
	var out []string
	for range maxPages {
		page := listProfiles(t, e, f)
		out = append(out, page...)
		if len(page) < f.Limit {
			return out
		}
		f.After = shared.AssociateId(page[len(page)-1])
	}
	t.Fatalf("paging did not terminate after %d pages: %v", maxPages, out)
	return nil
}

var bytewiseIds = []string{"A1", "B2", "Z9", "a1", "aa", "b1", "é1"}

// Keyset paging serves the ids bytewise (upper case before lower case, a multi-byte letter last),
// one row once, whatever the page size.
func profilePaging(t *testing.T, e Env) {
	seedProfiles(t, e)
	for _, limit := range []int{1, 2, 3, 7, 50} {
		if got := pageAllProfiles(t, e, repository.ProfileFilter{Limit: limit}); !reflect.DeepEqual(got, bytewiseIds) {
			t.Fatalf("limit %d served %v, want %v", limit, got, bytewiseIds)
		}
	}
}

// After is strict and works with an id that is not stored: the page starts at the next id in byte
// order, whether After is the boundary row itself, a gap between two rows, an id past the last, or one
// that sorts before the first.
func profilePagingBoundary(t *testing.T, e Env) {
	seedProfiles(t, e)
	for _, c := range []struct {
		after string
		limit int
		want  []string
	}{
		{"", 2, []string{"A1", "B2"}}, {"A1", 2, []string{"B2", "Z9"}}, {"Z9", 2, []string{"a1", "aa"}},
		{"a", 2, []string{"a1", "aa"}}, {"a1", 1, []string{"aa"}}, {"aa", 10, []string{"b1", "é1"}},
		{"b1", 10, []string{"é1"}}, {"é1", 10, nil}, {"\u00ff", 10, nil}, {"0", 3, []string{"A1", "B2", "Z9"}},
		{"A", 1, []string{"A1"}}, {"B2 ", 1, []string{"Z9"}},
	} {
		got := listProfiles(t, e, repository.ProfileFilter{After: shared.AssociateId(c.after), Limit: c.limit})
		if !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Fatalf("after %q limit %d = %v, want %v", c.after, c.limit, got, c.want)
		}
	}
}

// Rows inserted between two pages never duplicate or skip a row that was not behind the cursor.
func profilePagingWithInserts(t *testing.T, e Env) {
	seedProfiles(t, e)
	f := repository.ProfileFilter{Limit: 3}
	first := listProfiles(t, e, f)
	if !reflect.DeepEqual(first, []string{"A1", "B2", "Z9"}) {
		t.Fatalf("first page = %v", first)
	}
	saveProfile(t, e, newProfile(t, "A0", "WH1", ""))
	saveProfile(t, e, newProfile(t, "ab", "WH1", ""))
	f.After = shared.AssociateId(first[len(first)-1])
	if rest, want := pageAllProfiles(t, e, f), []string{"a1", "aa", "ab", "b1", "é1"}; !reflect.DeepEqual(rest, want) {
		t.Fatalf("the pages after the inserts = %v, want %v", rest, want)
	}
}

// Every filter narrows, together they intersect, and a profile is listed once however many
// qualifications match.
func profileFilters(t *testing.T, e Env) {
	seedProfiles(t, e)
	on := localDate(t, "2026-12-15")
	for _, c := range []struct {
		name string
		f    repository.ProfileFilter
		want []string
	}{
		{"nothing narrows", repository.ProfileFilter{}, bytewiseIds},
		{"site", repository.ProfileFilter{Site: "WH1"}, []string{"A1", "B2", "a1", "b1"}},
		{"other site", repository.ProfileFilter{Site: "WH2"}, []string{"Z9", "é1"}},
		{"unknown site", repository.ProfileFilter{Site: "WH9"}, nil},
		{"employees", repository.ProfileFilter{Employment: profile.Employee}, []string{"B2", "a1", "b1", "é1"}},
		{"agency", repository.ProfileFilter{Employment: profile.Agency}, []string{"A1", "Z9", "aa"}},
		{"site and employment", repository.ProfileFilter{Site: "WH1", Employment: profile.Agency}, []string{"A1"}},
		{"qualified", repository.ProfileFilter{QualifiedFor: "Reach", On: on}, []string{"A1"}},
		{"qualified at a site", repository.ProfileFilter{Site: "WH1", QualifiedFor: "Forklift", On: on}, []string{"A1", "a1", "b1"}},
		{"qualified at another site", repository.ProfileFilter{Site: "WH2", QualifiedFor: "Forklift", On: on}, nil},
		{"qualified and agency", repository.ProfileFilter{Employment: profile.Agency, QualifiedFor: "Forklift", On: on}, []string{"A1"}},
		{"qualified nobody", repository.ProfileFilter{QualifiedFor: "Welding", On: on}, nil},
		{"all together", repository.ProfileFilter{Site: "WH1", Employment: profile.Employee, QualifiedFor: "Forklift", On: on, After: "a1"}, []string{"b1"}},
	} {
		c.f.Limit = 50
		if got := listProfiles(t, e, c.f); !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Fatalf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

// The qualified-on day filter is inclusive at both ends of a window, open-ended windows never end,
// and a one-day window holds on that day only.
func profileQualifiedWindowEdges(t *testing.T, e Env) {
	seedProfiles(t, e)
	for _, c := range []struct {
		on   string
		want []string
	}{
		{"2026-12-09", nil}, {"2026-12-10", []string{"b1"}}, {"2026-12-14", []string{"b1"}},
		{"2026-12-15", []string{"A1", "a1", "b1"}}, {"2026-12-16", []string{"A1", "b1"}},
		{"2026-12-20", []string{"A1", "b1"}}, {"2026-12-21", []string{"A1"}}, {"2100-12-31", []string{"A1"}},
	} {
		got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: "Forklift", On: localDate(t, c.on), Limit: 50})
		if !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Fatalf("Forklift on %s = %v, want %v", c.on, got, c.want)
		}
	}
	for on, want := range map[string][]string{"2026-12-09": nil, "2026-12-10": {"aa"}, "2026-12-12": {"aa"}, "2026-12-13": nil} {
		got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: "Reach", Site: "WH3", On: localDate(t, on), Limit: 50})
		if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Fatalf("Reach at WH3 on %s = %v, want %v", on, got, want)
		}
	}
}

// Qualification names compare exactly: Forklift, forklift and FORKLIFT are three names.
func profileQualifiedNameExact(t *testing.T, e Env) {
	seedProfiles(t, e)
	on := localDate(t, "2026-12-15")
	for _, c := range []struct {
		name string
		want []string
	}{{"forklift", []string{"Z9"}}, {"FORKLIFT", nil}, {"Forklift" + " ", nil}, {"Forklif", nil}} {
		got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: shared.QualificationName(c.name), On: on, Limit: 50})
		if !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Fatalf("QualifiedFor %q = %v, want %v", c.name, got, c.want)
		}
	}
}

// A filter the repository cannot serve is ErrInvalidProfileFilter, never an empty page.
func profileInvalidFilters(t *testing.T, e Env) {
	seedProfiles(t, e)
	day := localDate(t, "2026-12-15")
	for name, f := range map[string]repository.ProfileFilter{
		"no limit": {}, "negative limit": {Limit: -1}, "qualification without a day": {QualifiedFor: "Forklift", Limit: 5},
		"day without a qualification": {On: day, Limit: 5},
	} {
		if _, err := e.Profiles.List(context.Background(), f); !errors.Is(err, repository.ErrInvalidProfileFilter) {
			t.Fatalf("%s: error = %v, want ErrInvalidProfileFilter", name, err)
		}
	}
}
