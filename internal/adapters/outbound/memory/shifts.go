package memory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// shiftRow is a shift as a database keeps it: the two instants in UTC and the zone offset of
// each beside them. A time.Time held as is would keep its location and hide a store that returns
// UTC; the row restores each instant with time.FixedZone(offset), the way the Postgres adapter must.
type shiftRow struct {
	snap                   calendar.ShiftSnapshot
	startOffset, endOffset int
}

func toRow(snap calendar.ShiftSnapshot) shiftRow {
	_, startOffset := snap.Start.Zone()
	_, endOffset := snap.End.Zone()
	snap.Start, snap.End = snap.Start.UTC(), snap.End.UTC()
	snap.Breaks = slices.Clone(snap.Breaks)
	return shiftRow{snap: snap, startOffset: startOffset, endOffset: endOffset}
}

func (r shiftRow) restore() (*calendar.ScheduledShift, error) {
	snap := r.snap
	snap.Start = snap.Start.In(time.FixedZone("", r.startOffset))
	snap.End = snap.End.In(time.FixedZone("", r.endOffset))
	snap.Breaks = slices.Clone(snap.Breaks)
	return calendar.RestoreShift(snap)
}

// Shifts returns the ports.ShiftRepo view of the store.
func (s *Store) Shifts() ports.ShiftRepo { return shifts{s} }

type shifts struct{ s *Store }

func (sh shifts) notFound(what string) error {
	return fmt.Errorf("%w: shift %s", ports.ErrNotFound, what)
}

// Save inserts when expected is 0 and updates when it is the stored version (calendar.ErrConcurrentUpdate
// otherwise); a second shift on the natural key of another is calendar.ErrShiftAlreadyScheduled.
func (sh shifts) Save(ctx context.Context, sft *calendar.ScheduledShift, expected int64) (err error) {
	row := toRow(sft.Snapshot())
	sh.s.locked(ctx, func() { err = sh.save(row, expected) })
	return err
}

func (sh shifts) save(row shiftRow, expected int64) error {
	cur, exists := sh.s.st.shifts[row.snap.Id]
	if (expected == 0 && exists) || (expected != 0 && (!exists || cur.snap.Version != expected)) {
		return calendar.ErrConcurrentUpdate
	}
	for id, other := range sh.s.st.shifts {
		if id != row.snap.Id && sameKey(other.snap, row.snap) {
			return calendar.ErrShiftAlreadyScheduled
		}
	}
	sh.s.st.shifts[row.snap.Id] = row
	return nil
}

func sameKey(a, b calendar.ShiftSnapshot) bool {
	return a.Site == b.Site && a.Date == b.Date && a.Code == b.Code
}

func (sh shifts) Get(ctx context.Context, id shared.ScheduledShiftId) (out *calendar.ScheduledShift, err error) {
	sh.s.locked(ctx, func() {
		row, ok := sh.s.st.shifts[id.String()]
		if !ok {
			err = sh.notFound(id.String())
			return
		}
		out, err = row.restore()
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (sh shifts) GetForUpdate(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error) {
	return sh.Get(ctx, id)
}

func (sh shifts) GetByNaturalKey(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode) (out *calendar.ScheduledShift, err error) {
	sh.s.locked(ctx, func() {
		err = sh.notFound(fmt.Sprintf("%s %s %s", site, date, code))
		for _, row := range sh.s.st.shifts {
			if row.snap.Site == site.String() && row.snap.Date == date.String() && row.snap.Code == code.String() {
				out, err = row.restore()
				return
			}
		}
	})
	return out, err
}

var errLimit = errors.New("memory: the limit of a shift listing must be positive")

func (sh shifts) List(ctx context.Context, f repository.ShiftFilter) ([]*calendar.ScheduledShift, error) {
	if f.Limit < 1 {
		return nil, errLimit
	}
	var rows []shiftRow
	sh.s.locked(ctx, func() {
		for _, row := range sh.s.st.shifts {
			if matches(row.snap, f) {
				rows = append(rows, row)
			}
		}
	})
	slices.SortFunc(rows, compareRows)
	out := make([]*calendar.ScheduledShift, 0, min(f.Limit, len(rows)))
	for _, row := range rows {
		if len(out) == f.Limit {
			break
		}
		if f.After != nil && !isAfter(row.snap, f.After) {
			continue
		}
		sft, err := row.restore()
		if err != nil {
			return nil, err
		}
		out = append(out, sft)
	}
	return out, nil
}

// matches applies the filter's narrowing fields; a zero field narrows nothing. Dates are
// compared as YYYY-MM-DD text, which orders as the calendar does.
func matches(s calendar.ShiftSnapshot, f repository.ShiftFilter) bool {
	return (f.Site == "" || s.Site == f.Site.String()) &&
		(f.Code == "" || s.Code == f.Code.String()) &&
		(f.Status == "" || s.Status == string(f.Status)) &&
		(f.From == (shared.LocalDate{}) || s.Date >= f.From.String()) &&
		(f.To == (shared.LocalDate{}) || s.Date <= f.To.String())
}

// compareRows orders by (date, start instant, id).
func compareRows(a, b shiftRow) int {
	return cmp.Or(
		cmp.Compare(a.snap.Date, b.snap.Date),
		a.snap.Start.Compare(b.snap.Start),
		cmp.Compare(a.snap.Id, b.snap.Id),
	)
}

// isAfter reports whether the row sorts strictly after the keyset position.
func isAfter(s calendar.ShiftSnapshot, after *repository.ShiftAfter) bool {
	return cmp.Or(
		cmp.Compare(s.Date, after.Date.String()),
		s.Start.Compare(after.Start),
		cmp.Compare(s.Id, after.Id.String()),
	) > 0
}
