package repocontract

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// saveManyDays stores one schedule of each (site, from) pair, a week long.
func saveSchedules(t *testing.T, e Env, pairs [][2]string) {
	t.Helper()
	for _, p := range pairs {
		from := localDate(t, p[1])
		s, err := schedule.Open(schedule.ScheduleKey{Site: shared.SiteCode(p[0]), From: from, To: from.AddDays(6)}, created)
		must(t, err)
		saveSched(t, e, s)
	}
}

func keysOf(rows []repository.ScheduleSummary) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Key.Site.String()+"@"+r.Key.From.String())
	}
	return out
}

// The listing is ordered by site in byte order and then by first day, and a page starts strictly after the key it
// is given, however the pages are cut.
func schedulesPaging(t *testing.T, e Env) {
	ctx := context.Background()
	pairs := [][2]string{{"WH2", "2026-12-21"}, {"WH1", "2027-01-04"}, {"WH1", "2026-12-21"}, {"WH10", "2026-12-21"}, {"a1", "2026-12-21"}, {"B2", "2026-12-21"}, {"WH1", "2027-01-18"}}
	saveSchedules(t, e, pairs)
	want := []string{"B2@2026-12-21", "WH1@2026-12-21", "WH1@2027-01-04", "WH1@2027-01-18", "WH10@2026-12-21", "WH2@2026-12-21", "a1@2026-12-21"}
	all, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 100})
	must(t, err)
	if !slices.Equal(keysOf(all), want) {
		t.Fatalf("order = %v, want %v", keysOf(all), want)
	}
	for _, size := range []int{1, 2, 3, 7} {
		var got []string
		var after *schedule.ScheduleKey
		for pages := 0; pages < 20; pages++ {
			page, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: size, After: after})
			must(t, err)
			if len(page) == 0 {
				break
			}
			got = append(got, keysOf(page)...)
			last := page[len(page)-1].Key
			after = &last
		}
		if !slices.Equal(got, want) {
			t.Fatalf("pages of %d: %v, want %v", size, got, want)
		}
	}
}

// A schedule inserted while the pages are read shows up on the page it sorts into and never moves a key already served.
func schedulesPagingWithInserts(t *testing.T, e Env) {
	ctx := context.Background()
	saveSchedules(t, e, [][2]string{{"A", "2026-12-21"}, {"C", "2026-12-21"}, {"E", "2026-12-21"}})
	first, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 2})
	must(t, err)
	saveSchedules(t, e, [][2]string{{"B", "2026-12-21"}, {"D", "2026-12-21"}})
	last := first[len(first)-1].Key
	rest, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 10, After: &last})
	must(t, err)
	if got, want := keysOf(first), []string{"A@2026-12-21", "C@2026-12-21"}; !slices.Equal(got, want) {
		t.Fatalf("first page %v, want %v", got, want)
	}
	if got, want := keysOf(rest), []string{"D@2026-12-21", "E@2026-12-21"}; !slices.Equal(got, want) {
		t.Fatalf("second page %v, want %v", got, want)
	}
}

// The site and status filters narrow the listing, singly and together, and the status of a summary is the stored one.
func schedulesFilters(t *testing.T, e Env) {
	ctx := context.Background()
	saveSchedules(t, e, [][2]string{{"WH1", "2026-12-21"}, {"WH1", "2027-01-04"}, {"WH2", "2026-12-21"}})
	pub := openSched(t, "WH1", "2027-02-01", "2027-02-07")
	must(t, pub.Publish(schedule.Facts{}, created))
	saveSched(t, e, pub)
	for name, tc := range map[string]struct {
		f    repository.ScheduleFilter
		want []string
	}{
		"site":            {repository.ScheduleFilter{Site: "WH1", Limit: 10}, []string{"WH1@2026-12-21", "WH1@2027-01-04", "WH1@2027-02-01"}},
		"published":       {repository.ScheduleFilter{Status: schedule.StatusPublished, Limit: 10}, []string{"WH1@2027-02-01"}},
		"draft":           {repository.ScheduleFilter{Status: schedule.StatusDraft, Limit: 10}, []string{"WH1@2026-12-21", "WH1@2027-01-04", "WH2@2026-12-21"}},
		"site and status": {repository.ScheduleFilter{Site: "WH2", Status: schedule.StatusDraft, Limit: 10}, []string{"WH2@2026-12-21"}},
		"no such site":    {repository.ScheduleFilter{Site: "WH3", Limit: 10}, []string{}},
		"a site is exact": {repository.ScheduleFilter{Site: "wh1", Limit: 10}, []string{}},
	} {
		got, err := e.Schedules.List(ctx, tc.f)
		must(t, err)
		if !slices.Equal(keysOf(got), tc.want) {
			t.Errorf("%s: %v, want %v", name, keysOf(got), tc.want)
		}
	}
}

func schedulesInvalidFilters(t *testing.T, e Env) {
	for name, f := range map[string]repository.ScheduleFilter{
		"no limit": {}, "negative limit": {Limit: -1}, "unknown status": {Status: "OPEN", Limit: 5},
	} {
		if _, err := e.Schedules.List(context.Background(), f); !errors.Is(err, repository.ErrInvalidScheduleFilter) {
			t.Errorf("%s: %v, want ErrInvalidScheduleFilter", name, err)
		}
	}
}

// Thousands of sites page in byte order whatever the collation of the database: upper case before lower case,
// a prefix before its extensions, digits before letters, and not one key twice or lost across pages.
func schedulesManySites(t *testing.T, e Env) {
	ctx := context.Background()
	const n = 3200
	alphabet := []string{"a", "B", "c", "D", "e", "_", "-", "0", "9", "Z", "z", "\u00e9"}
	var want []string
	for i := 0; i < n; i++ {
		site := fmt.Sprintf("%s%s-%d", alphabet[i%len(alphabet)], alphabet[(i/len(alphabet))%len(alphabet)], i)
		want = append(want, site)
		saveSchedules(t, e, [][2]string{{site, "2026-12-21"}})
	}
	slices.Sort(want)
	var got []string
	var after *schedule.ScheduleKey
	for {
		page, err := e.Schedules.List(ctx, repository.ScheduleFilter{Limit: 500, After: after})
		must(t, err)
		for _, r := range page {
			got = append(got, r.Key.Site.String())
		}
		if len(page) < 500 {
			break
		}
		last := page[len(page)-1].Key
		after = &last
	}
	if !slices.Equal(got, want) {
		for i := range got {
			if i >= len(want) || got[i] != want[i] {
				t.Fatalf("site %d is %q, want %q (of %d and %d)", i, got[i], want[i], len(got), len(want))
			}
		}
		t.Fatalf("%d sites listed, want %d", len(got), len(want))
	}
}
