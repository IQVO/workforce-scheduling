package repocontract

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Sites are compared exactly: the other case, a prefix and a padded site are other sites.
func rulesSitesCompareExactly(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "Wh-01", policyRules(1)))
	savePolicy(t, e, newPolicy(t, "wh-01", policyRules(2)))
	for site, notice := range map[shared.SiteCode]int{"Wh-01": 1, "wh-01": 2} {
		got, err := e.Rules.Get(ctx, site)
		must(t, err)
		if got.Site() != site || got.Rules().PublishNoticeDays != notice {
			t.Fatalf("Get(%q) = %+v", site, got.Snapshot())
		}
	}
	for _, miss := range []shared.SiteCode{"WH-01", "Wh-0", "Wh-01 ", "", shared.SiteCode(strings.Repeat("x", 64))} {
		if _, err := e.Rules.Get(ctx, miss); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q) = %v, want not found", miss, err)
		}
		if _, err := e.Rules.GetForUpdate(ctx, miss); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetForUpdate(%q) = %v, want not found", miss, err)
		}
	}
}

// siteBoundaries are sites at the limit of the rule, in bytewise order: 64 ASCII bytes, a short one, and
// 32 two-byte runes (64 bytes) that sort after every ASCII byte.
var siteBoundaries = []string{strings.Repeat("a", 64), "b", strings.Repeat("\u00e9", 32)}

// A site of 64 bytes, ASCII or 32 two-byte runes, is saved, read, listed and paged over in byte order.
func rulesSitesAtTheLimit(t *testing.T, e Env) {
	ctx := context.Background()
	for i, key := range siteBoundaries {
		p := newPolicy(t, shared.SiteCode(key), policyRules(i))
		savePolicy(t, e, p)
		got, err := e.Rules.Get(ctx, shared.SiteCode(key))
		must(t, err)
		if diff := policyDiff(got, p); diff != "" {
			t.Fatalf("the policy of a site of %d bytes did not come back whole: %s", len(key), diff)
		}
	}
	for _, limit := range []int{1, 2, 3} {
		if got := pageAllRules(t, e, limit); !reflect.DeepEqual(got, siteBoundaries) {
			t.Fatalf("limit %d paged %v", limit, got)
		}
	}
}

// Two spellings of one letter are two sites: the precomposed and the decomposed site are two
// policies, and the decomposed one sorts first (byte order). Nothing folds.
func rulesUnicodeSpellingsAreDistinct(t *testing.T, e Env) {
	ctx := context.Background()
	const nfc, nfd = "caf\u00e9-1", "cafe\u0301-1"
	for i, site := range []string{nfc, nfd} {
		savePolicy(t, e, newPolicy(t, shared.SiteCode(site), policyRules(i+1)))
	}
	for i, site := range []string{nfc, nfd} {
		got, err := e.Rules.Get(ctx, shared.SiteCode(site))
		must(t, err)
		if got.Site().String() != site || got.Rules().PublishNoticeDays != i+1 {
			t.Fatalf("%q came back as %+v", site, got.Snapshot())
		}
	}
	if got := pageAllRules(t, e, 1); !reflect.DeepEqual(got, []string{nfd, nfc}) {
		t.Fatalf("paged %q, want the decomposed site first (byte order)", got)
	}
}

func listRules(t *testing.T, e Env, f repository.RulePolicyFilter) []string {
	t.Helper()
	got, err := e.Rules.List(context.Background(), f)
	must(t, err)
	out := make([]string, 0, len(got))
	for _, p := range got {
		out = append(out, p.Site().String())
	}
	return out
}

// pageAllRules follows the keyset until a short page. A keyset that repeats a row never reaches a
// short page, so the walk fails after as many pages as there are rows plus two.
func pageAllRules(t *testing.T, e Env, limit int) []string {
	t.Helper()
	maxPages := len(listRules(t, e, repository.RulePolicyFilter{Limit: 1 << 20})) + 2
	var (
		out   []string
		after shared.SiteCode
	)
	for range maxPages {
		page := listRules(t, e, repository.RulePolicyFilter{After: after, Limit: limit})
		out = append(out, page...)
		if len(page) < limit {
			return out
		}
		after = shared.SiteCode(page[len(page)-1])
	}
	t.Fatalf("paging did not terminate after %d pages: %v", maxPages, out)
	return nil
}

var bytewiseSites = []string{"A1", "B2", "Z9", "a1", "aa", "b1", "é1"}

// Keyset paging serves the sites bytewise (upper case before lower case, a multi-byte letter last), one
// row once, whatever the page size.
func rulesPaging(t *testing.T, e Env) {
	for i, s := range []string{"b1", "A1", "é1", "Z9", "a1", "B2", "aa"} {
		savePolicy(t, e, newPolicy(t, shared.SiteCode(s), policyRules(i)))
	}
	for _, limit := range []int{1, 2, 3, 7, 50} {
		if got := pageAllRules(t, e, limit); !reflect.DeepEqual(got, bytewiseSites) {
			t.Fatalf("limit %d served %v, want %v", limit, got, bytewiseSites)
		}
	}
	// The boundary is strict and may be a site that is not stored.
	for after, want := range map[string][]string{"": bytewiseSites, "A1": bytewiseSites[1:], "A2": bytewiseSites[1:], "Z": bytewiseSites[2:], "é1": nil, "ÿ": nil} {
		got := listRules(t, e, repository.RulePolicyFilter{After: shared.SiteCode(after), Limit: 50})
		if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Fatalf("after %q = %v, want %v", after, got, want)
		}
	}
}

// A site inserted behind the cursor is not served twice and one inserted ahead of it is not skipped.
func rulesPagingWithInserts(t *testing.T, e Env) {
	for i, s := range []string{"B", "D", "F"} {
		savePolicy(t, e, newPolicy(t, shared.SiteCode(s), policyRules(i)))
	}
	first := listRules(t, e, repository.RulePolicyFilter{Limit: 2})
	if !reflect.DeepEqual(first, []string{"B", "D"}) {
		t.Fatalf("first page = %v", first)
	}
	savePolicy(t, e, newPolicy(t, "A", policyRules(5)))
	savePolicy(t, e, newPolicy(t, "E", policyRules(6)))
	if got := listRules(t, e, repository.RulePolicyFilter{After: "D", Limit: 5}); !reflect.DeepEqual(got, []string{"E", "F"}) {
		t.Fatalf("second page = %v", got)
	}
}

// A filter the repository cannot serve is ErrInvalidRulePolicyFilter, never an empty page.
func rulesInvalidFilters(t *testing.T, e Env) {
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(1)))
	for name, f := range map[string]repository.RulePolicyFilter{"no limit": {}, "negative limit": {Limit: -1}} {
		if _, err := e.Rules.List(context.Background(), f); !errors.Is(err, repository.ErrInvalidRulePolicyFilter) {
			t.Fatalf("%s: error = %v, want ErrInvalidRulePolicyFilter", name, err)
		}
	}
}
