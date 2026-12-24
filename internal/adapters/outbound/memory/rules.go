package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// rulesRow is a policy as a database keeps it: the snapshot with both instants in UTC (a
// timestamptz keeps the instant and not the zone it was written in).
type rulesRow struct{ snap rules.Snapshot }

func toRulesRow(snap rules.Snapshot) rulesRow {
	snap.DefinedAt, snap.UpdatedAt = snap.DefinedAt.UTC(), snap.UpdatedAt.UTC()
	return rulesRow{snap: snap}
}

// RulePolicies returns the ports.RulePolicyRepo view of the store.
func (s *Store) RulePolicies() ports.RulePolicyRepo { return rulePolicies{s} }

type rulePolicies struct{ s *Store }

// Save inserts when expected is 0 (rules.ErrPolicyExists when one is stored) and updates when
// expected is the stored version (rules.ErrConcurrentUpdate otherwise, and for no stored policy).
func (r rulePolicies) Save(ctx context.Context, p *rules.WorkRulePolicy, expected int64) (err error) {
	row := toRulesRow(p.Snapshot())
	r.s.locked(ctx, func() { err = r.save(row, expected) })
	return err
}

func (r rulePolicies) save(row rulesRow, expected int64) error {
	cur, exists := r.s.st.rules[row.snap.Site]
	switch {
	case expected == 0 && exists:
		return rules.ErrPolicyExists
	case expected != 0 && cur.snap.Version != expected: // a missing row reads as version 0
		return rules.ErrConcurrentUpdate
	}
	r.s.st.rules[row.snap.Site] = row
	return nil
}

func (r rulePolicies) Get(ctx context.Context, site shared.SiteCode) (out *rules.WorkRulePolicy, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.rules[site.String()]
		if !ok {
			err = fmt.Errorf("%w: work rules of site %s", ports.ErrNotFound, site)
			return
		}
		out, err = rules.Restore(row.snap)
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (r rulePolicies) GetForUpdate(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return r.Get(ctx, site)
}

func (r rulePolicies) List(ctx context.Context, f repository.RulePolicyFilter) ([]*rules.WorkRulePolicy, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidRulePolicyFilter
	}
	var found []rulesRow
	r.s.locked(ctx, func() {
		for site, row := range r.s.st.rules {
			if site > f.After.String() {
				found = append(found, row)
			}
		}
	})
	slices.SortFunc(found, func(a, b rulesRow) int { return cmp.Compare(a.snap.Site, b.snap.Site) })
	out := make([]*rules.WorkRulePolicy, 0, min(f.Limit, len(found)))
	for _, row := range found[:min(f.Limit, len(found))] {
		p, err := rules.Restore(row.snap)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
