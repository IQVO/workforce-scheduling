package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// AdherenceReader returns the ports.AdherenceReader view of the store.
func (s *Store) AdherenceReader() ports.AdherenceReader { return adherenceReader{s} }

type adherenceReader struct{ s *Store }

func (r adherenceReader) Get(ctx context.Context, key adherence.Key) (e repository.AdherenceEntry, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.adherence[key]
		if !ok {
			err = fmt.Errorf("%w: adherence of %s", ports.ErrNotFound, key.Shift)
			return
		}
		e = repository.AdherenceEntry{Row: row, ShiftCancelled: r.s.cancelled(key.Shift)}
	})
	return e, err
}

func (r adherenceReader) List(ctx context.Context, f repository.AdherenceFilter) ([]repository.AdherenceEntry, error) {
	if f.Limit < 1 || (f.Status != "" && !f.Status.Valid()) || (!f.From.IsZero() && !f.To.IsZero() && f.To.Before(f.From)) {
		return nil, repository.ErrInvalidAdherenceFilter
	}
	var rows []repository.AdherenceEntry
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.adherence {
			if matchesAdherence(row, f) {
				rows = append(rows, repository.AdherenceEntry{Row: row, ShiftCancelled: r.s.cancelled(row.Shift)})
			}
		}
	})
	slices.SortFunc(rows, func(a, b repository.AdherenceEntry) int { return cmpAdherence(a.Row, b.Row) })
	return rows[:min(f.Limit, len(rows))], nil
}

func cmpAdherence(a, b adherence.Row) int {
	return cmp.Or(strings.Compare(a.Site.String(), b.Site.String()), a.Compare(b.Key))
}

func matchesAdherence(r adherence.Row, f repository.AdherenceFilter) bool {
	if (f.Site != "" && r.Site != f.Site) || (f.Associate != "" && r.Associate != f.Associate) || (f.Shift != "" && r.Shift != f.Shift) {
		return false
	}
	if (f.Status != "" && r.Status != f.Status) || (!f.From.IsZero() && r.Day.Before(f.From)) || (!f.To.IsZero() && r.Day.After(f.To)) {
		return false
	}
	if f.After == nil {
		return true
	}
	return cmpAdherence(r, adherence.Row{Site: f.After.Site, Key: f.After.Key}) > 0
}

func (r adherenceReader) Unmatched(ctx context.Context, f repository.UnmatchedAttendanceFilter) ([]repository.UnmatchedAttendance, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidAdherenceFilter
	}
	var out []repository.UnmatchedAttendance
	r.s.locked(ctx, func() {
		for id, row := range r.s.st.attendance {
			if !row.rec.Matched() && id > f.After {
				out = append(out, repository.UnmatchedAttendance{Record: row.rec, ReceivedAt: row.receivedAt})
			}
		}
	})
	slices.SortFunc(out, func(a, b repository.UnmatchedAttendance) int { return strings.Compare(a.ID, b.ID) })
	return out[:min(f.Limit, len(out))], nil
}

func (r adherenceReader) CountUnmatched(ctx context.Context) (n int, err error) {
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.attendance {
			if !row.rec.Matched() {
				n++
			}
		}
	})
	return n, nil
}
