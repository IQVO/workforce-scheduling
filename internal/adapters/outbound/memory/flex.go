package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// flexRow is an offer as a database keeps it: the snapshot with every instant in UTC (a timestamptz keeps the instant and not
// the zone it was written in) and its own copy of the acceptances.
type flexRow struct{ snap flex.Snapshot }

func toFlexRow(snap flex.Snapshot) flexRow {
	snap.Opens, snap.Closes = snap.Opens.UTC(), snap.Closes.UTC()
	snap.OpenedAt, snap.UpdatedAt = snap.OpenedAt.UTC(), snap.UpdatedAt.UTC()
	if !snap.ClosedAt.IsZero() {
		snap.ClosedAt = snap.ClosedAt.UTC()
	}
	snap.Acceptances = slices.Clone(snap.Acceptances)
	for i, a := range snap.Acceptances {
		snap.Acceptances[i].At = a.At.UTC()
	}
	return flexRow{snap: snap}
}

func (r flexRow) restore() (*flex.Offer, error) {
	snap := r.snap
	snap.Acceptances = slices.Clone(snap.Acceptances)
	return flex.Restore(snap)
}

// FlexOffers returns the ports.FlexOfferRepo view of the store.
func (s *Store) FlexOffers() ports.FlexOfferRepo { return flexOffers{s} }

type flexOffers struct{ s *Store }

// Save inserts when expected is 0 and updates when expected is the stored version; anything else, an id that is stored already
// or a missing row among them, is flex.ErrConcurrentUpdate. A second OPEN offer of one scheduled shift and path is
// flex.ErrOpenOfferExists: the twin enforces under its lock the rule the database enforces with a partial unique index.
func (r flexOffers) Save(ctx context.Context, o *flex.Offer, expected int64) (err error) {
	row := toFlexRow(o.Snapshot())
	r.s.locked(ctx, func() {
		cur, exists := r.s.st.flexOffers[row.snap.Id]
		if (expected == 0 && exists) || (expected != 0 && cur.snap.Version != expected) { // a missing row reads as version 0
			err = flex.ErrConcurrentUpdate
			return
		}
		if row.snap.State == string(flex.StateOpen) {
			for id, other := range r.s.st.flexOffers {
				if id != row.snap.Id && other.snap.State == string(flex.StateOpen) && other.snap.ShiftId == row.snap.ShiftId && other.snap.Path == row.snap.Path {
					err = flex.ErrOpenOfferExists
					return
				}
			}
		}
		r.s.st.flexOffers[row.snap.Id] = row
	})
	return err
}

func (r flexOffers) Get(ctx context.Context, id flex.Id) (out *flex.Offer, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.flexOffers[id.String()]
		if !ok {
			err = fmt.Errorf("%w: flex offer %s", ports.ErrNotFound, id)
			return
		}
		out, err = row.restore()
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (r flexOffers) GetForUpdate(ctx context.Context, id flex.Id) (*flex.Offer, error) {
	return r.Get(ctx, id)
}

// List returns the offers the filter keeps, without their acceptances, ordered by site, shift, path and id in byte order.
func (r flexOffers) List(ctx context.Context, f repository.FlexFilter) ([]repository.FlexSummary, error) {
	if f.Limit < 1 || (f.Kind != "" && !f.Kind.Valid()) || (f.State != "" && !f.State.Valid()) {
		return nil, repository.ErrInvalidFlexFilter
	}
	var rows []flex.Snapshot
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.flexOffers {
			if keepsFlex(f, row.snap) {
				rows = append(rows, row.snap)
			}
		}
	})
	slices.SortFunc(rows, cmpFlex)
	out := make([]repository.FlexSummary, 0, min(f.Limit, len(rows)))
	for _, snap := range rows[:min(f.Limit, len(rows))] {
		out = append(out, repository.FlexSummary{
			Id: flex.Id(snap.Id), Site: shared.SiteCode(snap.Site), Shift: shared.ScheduledShiftId(snap.ShiftId), Path: shared.QualificationName(snap.Path),
			Kind: flex.Kind(snap.Kind), Heads: snap.Heads, HeadsAccepted: len(snap.Acceptances), Opens: snap.Opens, Closes: snap.Closes,
			Reason: flex.Reason(snap.Reason), State: flex.State(snap.State), CloseReason: flex.CloseReason(snap.CloseReason), Version: snap.Version,
			OpenedAt: snap.OpenedAt, ClosedAt: snap.ClosedAt, UpdatedAt: snap.UpdatedAt,
		})
	}
	return out, nil
}

func cmpFlex(a, b flex.Snapshot) int {
	return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.ShiftId, b.ShiftId), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Id, b.Id))
}

// keepsFlex reports whether the row passes every filter, the cursor included.
func keepsFlex(f repository.FlexFilter, s flex.Snapshot) bool {
	switch {
	case f.Site != "" && s.Site != f.Site.String(), f.Shift != "" && s.ShiftId != f.Shift.String(), f.Path != "" && s.Path != f.Path.String():
		return false
	case f.Kind != "" && s.Kind != string(f.Kind), f.State != "" && s.State != string(f.State):
		return false
	case f.After != nil:
		after := flex.Snapshot{Site: f.After.Site.String(), ShiftId: f.After.Shift.String(), Path: f.After.Path.String(), Id: f.After.Id.String()}
		return cmpFlex(s, after) > 0
	}
	return true
}

// LockOpen returns the OPEN offers of the keys in the order of (shift, path, id). A unit of work holds the whole store, so
// nothing is locked.
func (r flexOffers) LockOpen(ctx context.Context, keys []flex.Key) ([]*flex.Offer, error) {
	return r.open(ctx, func(s flex.Snapshot) bool {
		return slices.Contains(keys, flex.Key{Shift: shared.ScheduledShiftId(s.ShiftId), Path: shared.QualificationName(s.Path)})
	})
}

// LockOpenOfShift returns the OPEN offers of every path of the shift.
func (r flexOffers) LockOpenOfShift(ctx context.Context, shift shared.ScheduledShiftId) ([]*flex.Offer, error) {
	return r.open(ctx, func(s flex.Snapshot) bool { return s.ShiftId == shift.String() })
}

func (r flexOffers) open(ctx context.Context, want func(flex.Snapshot) bool) (out []*flex.Offer, err error) {
	var rows []flex.Snapshot
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.flexOffers {
			if row.snap.State == string(flex.StateOpen) && want(row.snap) {
				rows = append(rows, row.snap)
			}
		}
	})
	slices.SortFunc(rows, func(a, b flex.Snapshot) int {
		return cmp.Or(cmp.Compare(a.ShiftId, b.ShiftId), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Id, b.Id))
	})
	for _, snap := range rows {
		snap.Acceptances = slices.Clone(snap.Acceptances)
		o, rerr := flex.Restore(snap)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, o)
	}
	return out, nil
}

// ShareCoverage reads the coverage row of the key; the twin holds the whole store for a unit of work, so nothing is held.
func (r flexOffers) ShareCoverage(ctx context.Context, key flex.Key) (flex.Coverage, error) {
	got, err := r.Coverage(ctx, []flex.Key{key})
	return got[key], err
}

// Coverage reads the coverage rows of the keys; a key with no row is not Known.
func (r flexOffers) Coverage(ctx context.Context, keys []flex.Key) (map[flex.Key]flex.Coverage, error) {
	out := make(map[flex.Key]flex.Coverage, len(keys))
	r.s.locked(ctx, func() {
		for _, k := range keys {
			if row, ok := r.s.st.coverage[coverageKeyOf(k)]; ok {
				out[k] = flex.Coverage{Known: row.RequiredVersion > 0, SiteMismatch: row.SiteMismatch, Required: row.Required, Published: row.Published}
			}
		}
	})
	return out, nil
}

// FlexSchedules returns the ports.FlexSchedules view of the store.
func (s *Store) FlexSchedules() ports.FlexSchedules { return flexSchedules{s} }

type flexSchedules struct{ s *Store }

// ShareShift reads the shift; the twin has no row locks (one mutex orders every unit of work).
func (f flexSchedules) ShareShift(ctx context.Context, id shared.ScheduledShiftId) (schedule.ShiftFact, bool, error) {
	facts, err := f.s.Roster().Shifts(ctx, []shared.ScheduledShiftId{id})
	if err != nil {
		return schedule.ShiftFact{}, false, err
	}
	fact, ok := facts[id]
	return fact, ok, nil
}

// ScheduleCovering returns the key of the schedule of the site whose period holds the day.
func (f flexSchedules) ScheduleCovering(ctx context.Context, site shared.SiteCode, day shared.LocalDate) (key schedule.ScheduleKey, found bool, err error) {
	f.s.locked(ctx, func() {
		for _, row := range f.s.st.schedules {
			if row.snap.Site != site.String() {
				continue
			}
			from, e1 := shared.ParseLocalDate(row.snap.From)
			to, e2 := shared.ParseLocalDate(row.snap.To)
			if e1 != nil || e2 != nil {
				err = fmt.Errorf("a stored schedule has no period: %w", cmp.Or(e1, e2))
				return
			}
			if k := (schedule.ScheduleKey{Site: site, From: from, To: to}); k.Contains(day) {
				key, found = k, true
				return
			}
		}
	})
	return key, found, err
}

func coverageKeyOf(k flex.Key) coverage.Key { return coverage.Key{Shift: k.Shift, Path: k.Path} }
