package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ProposalReader is the pgx-backed ports.ProposalReader: the reads a proposal is computed from. Each method is ONE bounded
// statement (a LIMIT, an index that leads with the site, a parameter for every value) whatever the number of associates
// or shifts the tables hold; none of them locks.
type ProposalReader struct {
	pool *pgxpool.Pool
}

// NewProposalReader constructs a ProposalReader over pool.
func NewProposalReader(pool *pgxpool.Pool) *ProposalReader { return &ProposalReader{pool: pool} }

func invalidProposalQuery(site shared.SiteCode, from, to shared.LocalDate, limit int) bool {
	return limit < 1 || !site.Valid() || !from.Valid() || !to.Valid() || to.Before(from)
}

func pathNames(paths []shared.QualificationName) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p.Valid() {
			out = append(out, p.String())
		}
	}
	return out
}

// SchedulesOverlapping implements ports.ProposalReader. The predicate is the one of the exclusion constraint of the schedules
// (the site and a closed range of days), so the index that keeps two schedules from overlapping serves it.
func (r *ProposalReader) SchedulesOverlapping(ctx context.Context, site shared.SiteCode, from, to shared.LocalDate, limit int) ([]schedule.ScheduleKey, error) {
	if invalidProposalQuery(site, from, to, limit) {
		return nil, repository.ErrInvalidProposalQuery
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT to_char(from_date, 'YYYY-MM-DD'), to_char(to_date, 'YYYY-MM-DD') FROM work_schedules
		WHERE site = $1 AND daterange(from_date, to_date, '[]') && daterange($2::date, $3::date, '[]')
		ORDER BY from_date LIMIT $4`, site.String(), from.String(), to.String(), limit)
	if err != nil {
		return nil, fmt.Errorf("read the schedules of a proposal window: %w", err)
	}
	defer rows.Close()
	var out []schedule.ScheduleKey
	for rows.Next() {
		var first, last string
		if err := rows.Scan(&first, &last); err != nil {
			return nil, fmt.Errorf("read the schedules of a proposal window: %w", err)
		}
		key, err := keyFrom(site.String(), first, last)
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the schedules of a proposal window: %w", err)
	}
	return out, nil
}

// OpenGaps implements ports.ProposalReader. The shifts of the site in the days come off the keyset index of the calendar, in
// the order the answer is wanted in, and each one finds its coverage rows by their primary key: the lateral subquery, which has
// an ORDER BY of its own so the planner cannot flatten it into a join of its own choosing, is what makes the read cost the shifts
// of the window and not the rows of the coverage. The heads of the draft and of the published rosters are both taken off the
// required heads. The ORDER BY names the columns of the tables, so the order is the one of the index and not of the text the
// select list turns them into.
func (r *ProposalReader) OpenGaps(ctx context.Context, q repository.GapQuery) ([]proposal.Gap, error) {
	if invalidProposalQuery(q.Site, q.From, q.To, q.Limit) {
		return nil, repository.ErrInvalidProposalQuery
	}
	args := []any{q.Site.String(), q.From.String(), q.To.String()}
	where := []string{"c.scheduled_shift_id = s.id", "NOT c.site_mismatch", "c.required_heads > c.published_heads + c.draft_heads"}
	if len(q.Paths) > 0 {
		args = append(args, pathNames(q.Paths))
		where = append(where, "c.path_id = ANY($"+strconv.Itoa(len(args))+"::text[])")
	}
	args = append(args, q.Limit)
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT c.scheduled_shift_id::text, c.path_id, c.missing
		FROM scheduled_shifts s CROSS JOIN LATERAL (
			SELECT c.scheduled_shift_id, c.path_id, c.required_heads - c.published_heads - c.draft_heads AS missing FROM coverage c
			WHERE `+strings.Join(where, " AND ")+` ORDER BY c.path_id) c
		WHERE s.site = $1 AND s.shift_date BETWEEN $2::date AND $3::date AND s.status <> 'CANCELLED'
		ORDER BY s.shift_date, s.start_at, s.id, c.path_id LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("read the open gaps of a proposal: %w", err)
	}
	defer rows.Close()
	var out []proposal.Gap
	for rows.Next() {
		var shift, path string
		var missing int
		if err := rows.Scan(&shift, &path, &missing); err != nil {
			return nil, fmt.Errorf("read the open gaps of a proposal: %w", err)
		}
		out = append(out, proposal.Gap{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path), Missing: missing})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the open gaps of a proposal: %w", err)
	}
	return out, nil
}

// Candidates implements ports.ProposalReader: the associates based at the site who hold one of the paths on a day of the
// window, in the order of the primary key, one more than the limit so a cut is known. The qualification is looked up by the
// primary key of its own table for each profile the site's index delivers, in order, and the statement stops at the limit. A
// second, constant statement answers whether the site has any associate when the first found none.
func (r *ProposalReader) Candidates(ctx context.Context, q repository.CandidateQuery) (repository.CandidatePool, error) {
	if invalidProposalQuery(q.Site, q.From, q.To, q.Limit) {
		return repository.CandidatePool{}, repository.ErrInvalidProposalQuery
	}
	args := []any{q.Site.String()}
	where := []string{"p.home_site = $1"}
	if len(q.Paths) > 0 {
		args = append(args, pathNames(q.Paths), q.To.String(), q.From.String())
		where = append(where, `EXISTS (SELECT 1 FROM work_profile_qualifications w WHERE w.associate_id = p.associate_id AND w.name = ANY($2::text[])
			AND w.valid_from <= $3::date AND (w.valid_until IS NULL OR w.valid_until >= $4::date))`)
	}
	args = append(args, q.Limit+1)
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT p.associate_id FROM work_profiles p WHERE `+strings.Join(where, " AND ")+
		` ORDER BY p.associate_id LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return repository.CandidatePool{}, fmt.Errorf("read the candidates of a proposal: %w", err)
	}
	defer rows.Close()
	var pool repository.CandidatePool
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return repository.CandidatePool{}, fmt.Errorf("read the candidates of a proposal: %w", err)
		}
		pool.Associates = append(pool.Associates, shared.AssociateId(id))
	}
	if err := rows.Err(); err != nil {
		return repository.CandidatePool{}, fmt.Errorf("read the candidates of a proposal: %w", err)
	}
	rows.Close()
	if pool.Cut = len(pool.Associates) > q.Limit; pool.Cut {
		pool.Associates = pool.Associates[:q.Limit]
	}
	if pool.SiteHasAssociates = len(pool.Associates) > 0; !pool.SiteHasAssociates {
		err = queryFor(ctx, r.pool).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_profiles WHERE home_site = $1)`, q.Site.String()).Scan(&pool.SiteHasAssociates)
		if err != nil {
			return repository.CandidatePool{}, fmt.Errorf("read the candidates of a proposal: %w", err)
		}
	}
	return pool, nil
}

// Minutes implements ports.ProposalReader: ONE statement over the ids, however many, served by the index of the assignments by
// associate and day. The whole minutes of each assignment are summed, as the roster's own window reckons them.
func (r *ProposalReader) Minutes(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate) (map[shared.AssociateId]int, error) {
	if len(associates) > repository.MaxMinutesAssociates || !from.Valid() || !to.Valid() || to.Before(from) {
		return nil, repository.ErrInvalidProposalQuery
	}
	out := map[shared.AssociateId]int{}
	if len(associates) == 0 {
		return out, nil
	}
	ids := make([]string, len(associates))
	for i, a := range associates {
		ids[i] = a.String()
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT associate_id, sum(floor(extract(epoch FROM (shift_end - shift_start)) / 60))::bigint
		FROM work_schedule_assignments
		WHERE associate_id = ANY($1::text[]) AND shift_date BETWEEN $2::date AND $3::date
		GROUP BY associate_id`, ids, from.String(), to.String())
	if err != nil {
		return nil, fmt.Errorf("read the minutes of the candidates of a proposal: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var minutes int64
		if err := rows.Scan(&id, &minutes); err != nil {
			return nil, fmt.Errorf("read the minutes of the candidates of a proposal: %w", err)
		}
		out[shared.AssociateId(id)] = int(minutes)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the minutes of the candidates of a proposal: %w", err)
	}
	return out, nil
}
