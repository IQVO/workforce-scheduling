package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// timeOffRow is a request as a database keeps it: the snapshot with every instant in UTC (a timestamptz keeps the instant
// and not the zone it was written in).
type timeOffRow struct{ snap timeoff.Snapshot }

func toTimeOffRow(snap timeoff.Snapshot) timeOffRow {
	snap.WindowStart, snap.WindowEnd = snap.WindowStart.UTC(), snap.WindowEnd.UTC()
	snap.RequestedAt, snap.UpdatedAt = snap.RequestedAt.UTC(), snap.UpdatedAt.UTC()
	for _, at := range []*time.Time{&snap.ApprovedAt, &snap.DeclinedAt, &snap.CancelledAt} {
		if !at.IsZero() {
			*at = at.UTC()
		}
	}
	return timeOffRow{snap: snap}
}

// TimeOff returns the ports.TimeOffRepo view of the store.
func (s *Store) TimeOff() ports.TimeOffRepo { return timeOffs{s} }

type timeOffs struct{ s *Store }

// Save inserts when expected is 0 and updates when expected is the stored version; anything else, an id that is stored
// already or a missing row among them, is timeoff.ErrConcurrentUpdate.
func (r timeOffs) Save(ctx context.Context, req *timeoff.Request, expected int64) (err error) {
	row := toTimeOffRow(req.Snapshot())
	r.s.locked(ctx, func() {
		cur, exists := r.s.st.timeoffs[row.snap.Id]
		if (expected == 0 && exists) || (expected != 0 && cur.snap.Version != expected) { // a missing row reads as version 0
			err = timeoff.ErrConcurrentUpdate
			return
		}
		r.s.st.timeoffs[row.snap.Id] = row
	})
	return err
}

func (r timeOffs) Get(ctx context.Context, id timeoff.Id) (out *timeoff.Request, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.timeoffs[id.String()]
		if !ok {
			err = fmt.Errorf("%w: time off request %s", ports.ErrNotFound, id)
			return
		}
		out, err = timeoff.Restore(row.snap)
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (r timeOffs) GetForUpdate(ctx context.Context, id timeoff.Id) (*timeoff.Request, error) {
	return r.Get(ctx, id)
}

// List returns the requests the filter keeps, ordered by site, associate and id in byte order, after the cursor.
func (r timeOffs) List(ctx context.Context, f repository.TimeOffFilter) ([]*timeoff.Request, error) {
	if f.Limit < 1 || (f.State != "" && !f.State.Valid()) || (!f.From.IsZero() && !f.To.IsZero() && !f.To.After(f.From)) {
		return nil, repository.ErrInvalidTimeOffFilter
	}
	var rows []timeoff.Snapshot
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.timeoffs {
			if keeps(f, row.snap) {
				rows = append(rows, row.snap)
			}
		}
	})
	slices.SortFunc(rows, func(a, b timeoff.Snapshot) int {
		return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.AssociateId, b.AssociateId), cmp.Compare(a.Id, b.Id))
	})
	var out []*timeoff.Request
	for _, snap := range rows {
		if len(out) == f.Limit {
			break
		}
		req, err := timeoff.Restore(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, nil
}

// keeps reports whether the row passes every filter, the cursor included.
func keeps(f repository.TimeOffFilter, s timeoff.Snapshot) bool {
	switch {
	case f.Site != "" && s.Site != f.Site.String(), f.Associate != "" && s.AssociateId != f.Associate.String():
		return false
	case f.State != "" && s.State != string(f.State):
		return false
	case !f.From.IsZero() && !s.WindowEnd.After(f.From), !f.To.IsZero() && !s.WindowStart.Before(f.To):
		return false
	case f.After != nil:
		return cmp.Or(cmp.Compare(s.Site, f.After.Site.String()), cmp.Compare(s.AssociateId, f.After.Associate.String()), cmp.Compare(s.Id, f.After.Id.String())) > 0
	}
	return true
}
