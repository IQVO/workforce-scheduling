package repocontract

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunRulePolicyRepoContract runs the contract of ports.RulePolicyRepo against fresh implementations.
// Run calls it, so every adapter of the port passes it.
func RunRulePolicyRepoContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"rules-miss": rulesMiss, "rules-round-trip": rulesRoundTrip, "rules-both-bounds": rulesBothBounds,
		"rules-duplicate-insert": rulesDuplicateInsert, "rules-version-guard": rulesVersionGuard,
		"rules-lost-update": rulesLostUpdate, "rules-two-commands-over-the-loaded-version": rulesTwoCommands,
		"rules-changes-persist": rulesChangesPersist, "rules-instants-keep-microseconds": rulesInstantsKeepMicroseconds,
		"rules-sites-compare-exactly": rulesSitesCompareExactly, "rules-sites-at-the-limit": rulesSitesAtTheLimit,
		"rules-unicode-spellings-are-distinct": rulesUnicodeSpellingsAreDistinct, "rules-paging": rulesPaging,
		"rules-paging-with-inserts": rulesPagingWithInserts, "rules-invalid-filters": rulesInvalidFilters,
		"rules-unit-of-work-rollback": rulesRollback, "rules-concurrent-same-site": rulesConcurrentSameSite,
		"rules-concurrent-stale-updates": rulesConcurrentStale, "rules-concurrent-locked-updates": rulesConcurrentLocked,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

// policyRules is the n-th distinct valid set of values: n moves the notice days.
func policyRules(n int) rules.Rules {
	return rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: n % 61}
}

func newPolicy(t *testing.T, siteCode shared.SiteCode, r rules.Rules) *rules.WorkRulePolicy {
	t.Helper()
	p, err := rules.Define(siteCode, r, created)
	must(t, err)
	return p
}

func savePolicy(t *testing.T, e Env, p *rules.WorkRulePolicy) {
	t.Helper()
	must(t, e.Rules.Save(context.Background(), p, 0))
}

// changeAndSave replaces the values of a policy the store holds at its current version and saves it
// over that version, as a use case does.
func changeAndSave(t *testing.T, e Env, p *rules.WorkRulePolicy, r rules.Rules, at time.Time) {
	t.Helper()
	loaded := int64(p.Version())
	must(t, p.Change(r, at))
	must(t, e.Rules.Save(context.Background(), p, loaded))
}

// policyDiff describes how two policies differ, "" when they are the same. The instants are compared
// as instants: a store that keeps UTC loses the zone, not the moment.
func policyDiff(got, want *rules.WorkRulePolicy) string {
	g, w := got.Snapshot(), want.Snapshot()
	if !g.DefinedAt.Equal(w.DefinedAt) || !g.UpdatedAt.Equal(w.UpdatedAt) {
		return fmt.Sprintf("instants %v %v vs %v %v", g.DefinedAt, g.UpdatedAt, w.DefinedAt, w.UpdatedAt)
	}
	g.DefinedAt, g.UpdatedAt, w.DefinedAt, w.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if !reflect.DeepEqual(g, w) {
		return fmt.Sprintf("%+v vs %+v", g, w)
	}
	return ""
}

func rulesMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.Rules.Get(ctx, "WH1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing policy: %v", err)
	}
	if _, err := e.Rules.GetForUpdate(ctx, "WH1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of a missing policy: %v", err)
	}
	if got, err := e.Rules.List(ctx, repository.RulePolicyFilter{Limit: 5}); err != nil || len(got) != 0 {
		t.Fatalf("List of an empty store = %v, %v", got, err)
	}
}

// A saved policy comes back whole, version and both instants, nothing pending. The definition time
// carries a zone offset the store may drop.
func rulesRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	local := time.FixedZone("", 5*3600+1800)
	p, err := rules.Define("WH1", rules.Rules{MaxShiftMinutes: 480, MinRestMinutes: 600, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7}, created.In(local))
	must(t, err)
	savePolicy(t, e, p)
	changeAndSave(t, e, p, policyRules(3), created.Add(2*time.Hour).In(local))
	savePolicy(t, e, newPolicy(t, "WH2", policyRules(9)))
	for _, site := range []shared.SiteCode{"WH1", "WH2"} {
		byGet, err := e.Rules.Get(ctx, site)
		must(t, err)
		locked, err := e.Rules.GetForUpdate(ctx, site)
		must(t, err)
		want := p
		if site == "WH2" {
			want = newPolicy(t, "WH2", policyRules(9))
		}
		listed, err := e.Rules.List(ctx, repository.RulePolicyFilter{Limit: 5})
		must(t, err)
		if len(listed) != 2 {
			t.Fatalf("List = %d policies", len(listed))
		}
		for _, got := range []*rules.WorkRulePolicy{byGet, locked, listed[int(site[2]-'1')]} {
			if diff := policyDiff(got, want); diff != "" {
				t.Fatalf("stored policy differs: %s", diff)
			}
			if pending := got.PullEvents(); len(pending) != 0 {
				t.Fatalf("a loaded policy carries %d pending events", len(pending))
			}
		}
	}
}

// Every one of the five values at its lowest and at its highest comes back as written, from Get,
// GetForUpdate and the listing: a column that narrows a value fails.
func rulesBothBounds(t *testing.T, e Env) {
	ctx := context.Background()
	lowest := rules.Rules{MaxShiftMinutes: 60, MinRestMinutes: 0, MaxWeeklyMinutes: 60, MaxConsecutiveDays: 1, PublishNoticeDays: 0}
	highest := rules.Rules{MaxShiftMinutes: 960, MinRestMinutes: 2880, MaxWeeklyMinutes: 10080, MaxConsecutiveDays: 31, PublishNoticeDays: 60}
	for site, r := range map[shared.SiteCode]rules.Rules{"LOW": lowest, "HIGH": highest} {
		savePolicy(t, e, newPolicy(t, site, r))
	}
	for site, r := range map[shared.SiteCode]rules.Rules{"LOW": lowest, "HIGH": highest} {
		got, err := e.Rules.Get(ctx, site)
		must(t, err)
		locked, err := e.Rules.GetForUpdate(ctx, site)
		must(t, err)
		if got.Rules() != r || locked.Rules() != r {
			t.Fatalf("%s came back as %+v and %+v, want %+v", site, got.Rules(), locked.Rules(), r)
		}
	}
	listed, err := e.Rules.List(ctx, repository.RulePolicyFilter{Limit: 10})
	must(t, err)
	if len(listed) != 2 || listed[0].Site() != "HIGH" || listed[0].Rules() != highest || listed[1].Rules() != lowest {
		t.Fatalf("listing = %+v", listed)
	}
}

// A second insert of a site never overwrites; the refusal is ErrPolicyExists.
func rulesDuplicateInsert(t *testing.T, e Env) {
	ctx := context.Background()
	first := newPolicy(t, "WH1", policyRules(1))
	savePolicy(t, e, first)
	other := newPolicy(t, "WH1", policyRules(2))
	if err := e.Rules.Save(ctx, other, 0); !errors.Is(err, rules.ErrPolicyExists) {
		t.Fatalf("a second insert of the same site: %v", err)
	}
	if err := e.Rules.Save(ctx, first, 0); !errors.Is(err, rules.ErrPolicyExists) {
		t.Fatalf("an insert of the stored policy again: %v", err)
	}
	kept, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if diff := policyDiff(kept, first); diff != "" {
		t.Fatalf("a refused insert changed the stored policy: %s", diff)
	}
}

// An update applies only over the version the caller loaded: a stale loser and a policy that was
// never stored are ErrConcurrentUpdate and none changes the stored row.
func rulesVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(1)))
	first, err := e.Rules.GetForUpdate(ctx, "WH1")
	must(t, err)
	second, err := e.Rules.GetForUpdate(ctx, "WH1")
	must(t, err)
	must(t, first.Change(policyRules(2), created.Add(time.Hour)))
	must(t, e.Rules.Save(ctx, first, 1))
	must(t, second.Change(policyRules(3), created.Add(time.Hour)))
	if err := e.Rules.Save(ctx, second, 1); !errors.Is(err, rules.ErrConcurrentUpdate) {
		t.Fatalf("a stale update: %v", err)
	}
	ghost := newPolicy(t, "WH9", policyRules(1))
	must(t, ghost.Change(policyRules(2), created.Add(time.Hour)))
	if err := e.Rules.Save(ctx, ghost, 1); !errors.Is(err, rules.ErrConcurrentUpdate) {
		t.Fatalf("an update of a policy that was never stored: %v", err)
	}
	if _, err := e.Rules.Get(ctx, "WH9"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a refused update stored the policy: %v", err)
	}
	if err := e.Rules.Save(ctx, first, 3); !errors.Is(err, rules.ErrConcurrentUpdate) {
		t.Fatalf("an update over a version that was never stored: %v", err)
	}
	stored, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if stored.Version() != 2 || stored.Rules() != policyRules(2) {
		t.Fatalf("a refused update changed the stored policy: %+v", stored.Snapshot())
	}
}

// A policy that took two commands since it was loaded is saved over the version it loaded: the stored
// version is the aggregate's, two ahead.
func rulesTwoCommands(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(1)))
	p, err := e.Rules.GetForUpdate(ctx, "WH1")
	must(t, err)
	must(t, p.Change(policyRules(2), created.Add(time.Hour)))
	must(t, p.Change(policyRules(3), created.Add(2*time.Hour)))
	must(t, e.Rules.Save(ctx, p, 1))
	got, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if diff := policyDiff(got, p); diff != "" || got.Version() != 3 {
		t.Fatalf("stored policy differs (version %d): %s", got.Version(), diff)
	}
}

// A policy that took two commands since it was loaded is refused over a row another writer moved by
// exactly one version: its own version minus one equals the stored one, and the other writer's change
// must not be lost.
func rulesLostUpdate(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(1)))
	slow, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	fast, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	must(t, fast.Change(policyRules(40), created.Add(time.Hour)))
	must(t, e.Rules.Save(ctx, fast, 1))
	must(t, slow.Change(policyRules(2), created.Add(time.Hour)))
	must(t, slow.Change(policyRules(3), created.Add(2*time.Hour)))
	if err := e.Rules.Save(ctx, slow, 1); !errors.Is(err, rules.ErrConcurrentUpdate) {
		t.Fatalf("a two-command policy over a row another writer moved: %v", err)
	}
	got, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if got.Version() != 2 || got.Rules() != policyRules(40) {
		t.Fatalf("the other writer's change was lost: %+v", got.Snapshot())
	}
}

// Each change reaches the store, one value at a time.
func rulesChangesPersist(t *testing.T, e Env) {
	ctx := context.Background()
	p := newPolicy(t, "WH1", policyRules(1))
	savePolicy(t, e, p)
	steps := []func(*rules.Rules){
		func(r *rules.Rules) { r.MaxShiftMinutes = 540 }, func(r *rules.Rules) { r.MinRestMinutes = 0 },
		func(r *rules.Rules) { r.MaxWeeklyMinutes = 2400 }, func(r *rules.Rules) { r.MaxConsecutiveDays = 31 },
		func(r *rules.Rules) { r.PublishNoticeDays = 60 },
	}
	next := p.Rules()
	for n, step := range steps {
		step(&next)
		changeAndSave(t, e, p, next, created.Add(time.Duration(n+1)*time.Hour))
		got, err := e.Rules.Get(ctx, "WH1")
		must(t, err)
		if diff := policyDiff(got, p); diff != "" || got.Version() != shared.Version(2+n) || got.Rules() != next {
			t.Fatalf("step %d was not stored as saved (version %d): %s", n, got.Version(), diff)
		}
	}
}

// Instants keep their microseconds, in any zone: a column that rounds to the millisecond or the second
// fails. The aggregate keeps what the clock gives; a store keeps at least microseconds.
func rulesInstantsKeepMicroseconds(t *testing.T, e Env) {
	ctx := context.Background()
	defined := created.Add(123456 * time.Microsecond).In(time.FixedZone("", -3*3600))
	p, err := rules.Define("WH1", policyRules(1), defined)
	must(t, err)
	savePolicy(t, e, p)
	later := defined.Add(24*time.Hour + 654321*time.Microsecond).UTC()
	loaded, err := e.Rules.GetForUpdate(ctx, "WH1")
	must(t, err)
	must(t, loaded.Change(policyRules(2), later))
	must(t, e.Rules.Save(ctx, loaded, 1))
	for _, read := range []func() (*rules.WorkRulePolicy, error){
		func() (*rules.WorkRulePolicy, error) { return e.Rules.Get(ctx, "WH1") },
		func() (*rules.WorkRulePolicy, error) {
			l, err := e.Rules.List(ctx, repository.RulePolicyFilter{Limit: 5})
			if err != nil || len(l) != 1 {
				t.Fatalf("List = %v, %v", l, err)
			}
			return l[0], nil
		},
	} {
		got, err := read()
		must(t, err)
		if !got.DefinedAt().Equal(defined) || !got.UpdatedAt().Equal(later) {
			t.Fatalf("instants %s and %s, want %s and %s", got.DefinedAt().Format(time.RFC3339Nano), got.UpdatedAt().Format(time.RFC3339Nano),
				defined.Format(time.RFC3339Nano), later.Format(time.RFC3339Nano))
		}
		// A timestamptz keeps the instant, not the zone it was written in: a store hands it back in UTC, whatever
		// zone the process, the session or the writer is in.
		if got.DefinedAt().Location() != time.UTC || got.UpdatedAt().Location() != time.UTC {
			t.Fatalf("instants read back in %v and %v, want UTC", got.DefinedAt().Location(), got.UpdatedAt().Location())
		}
	}
}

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

// A unit of work that fails after a save leaves no policy behind, and one that commits keeps it.
func rulesRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Rules.Save(ctx, newPolicy(t, "WH1", policyRules(1)), 0))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if _, err := e.Rules.Get(ctx, "WH1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back policy is stored: %v", err)
	}
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		return e.Rules.Save(ctx, newPolicy(t, "WH1", policyRules(1)), 0)
	}))
	// A later unit that updates it and fails leaves it as the earlier unit committed it.
	err = e.UoW.Do(ctx, func(ctx context.Context) error {
		p, err := e.Rules.GetForUpdate(ctx, "WH1")
		must(t, err)
		must(t, p.Change(policyRules(30), created.Add(time.Hour)))
		must(t, e.Rules.Save(ctx, p, 1))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	kept, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if kept.Version() != 1 || kept.Rules() != policyRules(1) {
		t.Fatalf("the rolled-back update is stored: %+v", kept.Snapshot())
	}
}

// Writers racing to insert one site: exactly one wins, the rest are refused with ErrPolicyExists, and one
// row remains.
func rulesConcurrentSameSite(t *testing.T, e Env) {
	ctx := context.Background()
	candidates := make([]*rules.WorkRulePolicy, writers)
	for i := range candidates {
		candidates[i] = newPolicy(t, "WH1", policyRules(i))
	}
	errs := race(writers, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error { return e.Rules.Save(ctx, candidates[i], 0) })
	})
	if won := countWinners(t, errs, rules.ErrPolicyExists); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

// Writers that all loaded version 1 and then save: one wins, the others get ErrConcurrentUpdate.
func rulesConcurrentStale(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(0)))
	loaded := make([]*rules.WorkRulePolicy, writers)
	for i := range loaded {
		p, err := e.Rules.Get(ctx, "WH1")
		must(t, err)
		must(t, p.Change(policyRules(i+1), created.Add(time.Hour)))
		loaded[i] = p
	}
	errs := race(writers, func(i int) error { return e.Rules.Save(ctx, loaded[i], 1) })
	if won := countWinners(t, errs, rules.ErrConcurrentUpdate); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
	if got, err := e.Rules.Get(ctx, "WH1"); err != nil || got.Version() != 2 {
		t.Fatalf("stored policy = %+v, %v; want version 2", got, err)
	}
}

// Writers that load the policy with GetForUpdate inside a unit of work are serialised: none is refused
// and each sees what the one before it saved.
func rulesConcurrentLocked(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(0)))
	const n = 6
	errs := race(n, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			p, err := e.Rules.GetForUpdate(ctx, "WH1")
			if err != nil {
				return err
			}
			loaded := int64(p.Version())
			if err := p.Change(policyRules(i+1), created.Add(time.Duration(i+1)*time.Minute)); err != nil {
				return err
			}
			return e.Rules.Save(ctx, p, loaded)
		})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a locked update was refused: %v", err)
		}
	}
	if got, err := e.Rules.Get(ctx, "WH1"); err != nil || got.Version() != n+1 {
		t.Fatalf("final policy = %+v, %v; want version %d", got, err, n+1)
	}
}
