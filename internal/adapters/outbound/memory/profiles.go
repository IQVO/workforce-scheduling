package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// profileRow is a profile as a database keeps it: the snapshot with both instants in UTC (a
// timestamptz keeps the instant and not the zone it was written in).
type profileRow struct{ snap profile.Snapshot }

func toProfileRow(snap profile.Snapshot) profileRow {
	snap.RegisteredAt, snap.UpdatedAt = snap.RegisteredAt.UTC(), snap.UpdatedAt.UTC()
	snap.Qualifications = slices.Clone(snap.Qualifications)
	return profileRow{snap: snap}
}

func (r profileRow) restore() (*profile.WorkProfile, error) {
	snap := r.snap
	snap.Qualifications = slices.Clone(snap.Qualifications)
	return profile.Restore(snap)
}

// Profiles returns the ports.ProfileRepo view of the store.
func (s *Store) Profiles() ports.ProfileRepo { return profiles{s} }

type profiles struct{ s *Store }

// Save inserts when expected is 0 (profile.ErrProfileExists when one is stored) and updates when
// expected is the stored version (profile.ErrConcurrentUpdate otherwise, and for no stored profile).
func (r profiles) Save(ctx context.Context, p *profile.WorkProfile, expected int64) (err error) {
	row := toProfileRow(p.Snapshot())
	r.s.locked(ctx, func() { err = r.save(row, expected) })
	return err
}

func (r profiles) save(row profileRow, expected int64) error {
	cur, exists := r.s.st.profiles[row.snap.AssociateId]
	switch {
	case expected == 0 && exists:
		return profile.ErrProfileExists
	case expected != 0 && cur.snap.Version != expected: // a missing row reads as version 0
		return profile.ErrConcurrentUpdate
	}
	r.s.st.profiles[row.snap.AssociateId] = row
	return nil
}

func (r profiles) Get(ctx context.Context, id shared.AssociateId) (out *profile.WorkProfile, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.profiles[id.String()]
		if !ok {
			err = fmt.Errorf("%w: work profile %s", ports.ErrNotFound, id)
			return
		}
		out, err = row.restore()
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (r profiles) GetForUpdate(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	return r.Get(ctx, id)
}

// GetMany returns the stored profiles among the ids; an id with no profile adds nothing.
func (r profiles) GetMany(ctx context.Context, ids []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	out := make(map[shared.AssociateId]*profile.WorkProfile, len(ids))
	var err error
	r.s.locked(ctx, func() {
		for _, id := range ids {
			row, ok := r.s.st.profiles[id.String()]
			if !ok || out[id] != nil {
				continue
			}
			if out[id], err = row.restore(); err != nil {
				return
			}
		}
	})
	return out, err
}

func (r profiles) List(ctx context.Context, f repository.ProfileFilter) ([]*profile.WorkProfile, error) {
	if f.Limit < 1 || (f.QualifiedFor == "") != f.On.IsZero() {
		return nil, repository.ErrInvalidProfileFilter
	}
	var rows []profileRow
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.profiles {
			if matchesProfile(row.snap, f) && strings.Compare(row.snap.AssociateId, f.After.String()) > 0 {
				rows = append(rows, row)
			}
		}
	})
	slices.SortFunc(rows, func(a, b profileRow) int { return cmp.Compare(a.snap.AssociateId, b.snap.AssociateId) })
	out := make([]*profile.WorkProfile, 0, min(f.Limit, len(rows)))
	for _, row := range rows[:min(f.Limit, len(rows))] {
		p, err := row.restore()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// matchesProfile applies the filter's narrowing fields; a zero field narrows nothing. A qualification
// is held on the day when the day is in [valid from, valid until], compared as YYYY-MM-DD text.
func matchesProfile(s profile.Snapshot, f repository.ProfileFilter) bool {
	if (f.Site != "" && s.HomeSite != f.Site.String()) || (f.Employment != "" && s.Employment != string(f.Employment)) {
		return false
	}
	if f.QualifiedFor == "" {
		return true
	}
	on := f.On.String()
	return slices.ContainsFunc(s.Qualifications, func(q profile.QualificationSnapshot) bool {
		return q.Name == f.QualifiedFor.String() && q.ValidFrom <= on && (q.ValidUntil == "" || on <= q.ValidUntil)
	})
}
