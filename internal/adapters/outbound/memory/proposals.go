package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ReadSnapshot implements ports.ReadSnapshot: a unit of work of the twin holds the whole store, so every read inside it sees
// one state. It writes nothing, so nothing is restored.
func (s *Store) ReadSnapshot(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.Do(ctx, fn)
}

// ProposalReader returns the ports.ProposalReader view of the store.
func (s *Store) ProposalReader() ports.ProposalReader { return proposalReader{s} }

type proposalReader struct{ s *Store }

func (p proposalReader) SchedulesOverlapping(ctx context.Context, site shared.SiteCode, from, to shared.LocalDate, limit int) ([]schedule.ScheduleKey, error) {
	if limit < 1 || !site.Valid() || !from.Valid() || !to.Valid() || to.Before(from) {
		return nil, repository.ErrInvalidProposalQuery
	}
	var out []schedule.ScheduleKey
	var err error
	p.s.locked(ctx, func() {
		for _, row := range p.s.st.schedules {
			if row.snap.Site != site.String() {
				continue
			}
			var first, last shared.LocalDate
			if first, err = shared.ParseLocalDate(row.snap.From); err != nil {
				return
			}
			if last, err = shared.ParseLocalDate(row.snap.To); err != nil {
				return
			}
			if !first.After(to) && !last.Before(from) {
				out = append(out, schedule.ScheduleKey{Site: site, From: first, To: last})
			}
		}
	})
	slices.SortFunc(out, func(a, b schedule.ScheduleKey) int { return cmp.Compare(a.From.String(), b.From.String()) })
	return out[:min(limit, len(out))], err
}

type openGap struct {
	gap   proposal.Gap
	date  string
	start int64
}

func (p proposalReader) OpenGaps(ctx context.Context, q repository.GapQuery) ([]proposal.Gap, error) {
	if q.Limit < 1 || !q.Site.Valid() || !q.From.Valid() || !q.To.Valid() || q.To.Before(q.From) {
		return nil, repository.ErrInvalidProposalQuery
	}
	var found []openGap
	p.s.locked(ctx, func() {
		for key, row := range p.s.st.coverage {
			if g, ok := p.s.openGapOf(q, key, row); ok {
				found = append(found, g)
			}
		}
	})
	slices.SortFunc(found, func(a, b openGap) int {
		return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(a.start, b.start), cmp.Compare(a.gap.Shift, b.gap.Shift), cmp.Compare(a.gap.Path, b.gap.Path))
	})
	out := make([]proposal.Gap, 0, min(q.Limit, len(found)))
	for _, g := range found[:min(q.Limit, len(found))] {
		out = append(out, g.gap)
	}
	return out, nil
}

// openGapOf is the row of the coverage as a gap of the query, or false: the shift is the site's, starts in the window and is
// not cancelled, the plan is the site's, the path is wanted and the required heads exceed the heads of both rosters.
func (s *Store) openGapOf(q repository.GapQuery, key coverage.Key, row coverage.Row) (openGap, bool) {
	sh, ok := s.st.shifts[key.Shift.String()]
	if !ok || sh.snap.Site != q.Site.String() || sh.snap.Status == string(calendar.ShiftStatusCancelled) || row.SiteMismatch {
		return openGap{}, false
	}
	if sh.snap.Date < q.From.String() || sh.snap.Date > q.To.String() {
		return openGap{}, false
	}
	if len(q.Paths) > 0 && !slices.Contains(q.Paths, key.Path) {
		return openGap{}, false
	}
	missing := row.Required - row.Published - row.Draft
	if missing <= 0 {
		return openGap{}, false
	}
	return openGap{gap: proposal.Gap{Shift: key.Shift, Path: key.Path, Missing: missing}, date: sh.snap.Date, start: sh.snap.Start.UnixNano()}, true
}

func (p proposalReader) Candidates(ctx context.Context, q repository.CandidateQuery) (repository.CandidatePool, error) {
	if q.Limit < 1 || !q.Site.Valid() || !q.From.Valid() || !q.To.Valid() || q.To.Before(q.From) {
		return repository.CandidatePool{}, repository.ErrInvalidProposalQuery
	}
	var ids []string
	var pool repository.CandidatePool
	p.s.locked(ctx, func() {
		for id, row := range p.s.st.profiles {
			if row.snap.HomeSite != q.Site.String() {
				continue
			}
			pool.SiteHasAssociates = true
			if len(q.Paths) == 0 || slices.ContainsFunc(row.snap.Qualifications, func(qu profile.QualificationSnapshot) bool {
				return slices.Contains(q.Paths, shared.QualificationName(qu.Name)) && qu.ValidFrom <= q.To.String() && (qu.ValidUntil == "" || qu.ValidUntil >= q.From.String())
			}) {
				ids = append(ids, id)
			}
		}
	})
	slices.Sort(ids)
	pool.Cut = len(ids) > q.Limit
	for _, id := range ids[:min(q.Limit, len(ids))] {
		pool.Associates = append(pool.Associates, shared.AssociateId(id))
	}
	return pool, nil
}

func (p proposalReader) Minutes(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate) (map[shared.AssociateId]int, error) {
	if len(associates) > repository.MaxMinutesAssociates || !from.Valid() || !to.Valid() || to.Before(from) {
		return nil, repository.ErrInvalidProposalQuery
	}
	want := make(map[string]bool, len(associates))
	for _, a := range associates {
		want[a.String()] = true
	}
	out := map[shared.AssociateId]int{}
	var err error
	p.s.locked(ctx, func() {
		for _, row := range p.s.st.schedules {
			if err = addMinutes(out, want, row.snap.Assignments, from, to); err != nil {
				return
			}
		}
	})
	return out, err
}

// addMinutes adds the whole minutes of the assignments of the wanted associates that start on a day of the range.
func addMinutes(out map[shared.AssociateId]int, want map[string]bool, assignments []schedule.AssignmentSnapshot, from, to shared.LocalDate) error {
	for _, a := range assignments {
		if !want[a.AssociateId] {
			continue
		}
		date, err := shared.ParseLocalDate(a.Date)
		if err != nil {
			return err
		}
		if !date.Before(from) && !date.After(to) {
			out[shared.AssociateId(a.AssociateId)] += int(a.ShiftEnd.Sub(a.ShiftStart) / time.Minute)
		}
	}
	return nil
}
