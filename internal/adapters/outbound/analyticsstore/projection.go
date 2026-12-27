package analyticsstore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// Projection is the writer of the KPI projection: the Postgres ports.KPIProjection.
type Projection struct{ pool *pgxpool.Pool }

var _ ports.KPIProjection = (*Projection)(nil)

// NewProjection returns the writer over a pool opened with NewPool.
func NewProjection(pool *pgxpool.Pool) *Projection { return &Projection{pool: pool} }

const claimSQL = `INSERT INTO kpi_consumed_events (event_id, event_type, event_time) VALUES ($1, $2, $3) ON CONFLICT (event_id) DO NOTHING`

// Apply implements ports.KPIProjection: the claim of the event id and the version-guarded write of its fact are ONE
// transaction, so a failure leaves neither and the redelivery is applied again.
func (p *Projection) Apply(ctx context.Context, ev repository.KPIEvent, fact kpi.Fact) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, claimSQL, ev.ID, ev.Type, ev.Time)
	if err != nil {
		return false, classify(err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := applyFact(ctx, tx, ev, fact); err != nil {
		return false, classify(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// The statements that fold a fact in: each inserts the key and, when it is held, replaces it only for a higher version.
const (
	upsertShiftSQL = `INSERT INTO kpi_shifts (scheduled_shift_id, site, shift_date, shift_code, cancelled, version) VALUES ($1, $2, $3::date, $4, $5, $6)
		ON CONFLICT (scheduled_shift_id) DO UPDATE SET site = EXCLUDED.site, shift_date = EXCLUDED.shift_date, shift_code = EXCLUDED.shift_code,
			cancelled = EXCLUDED.cancelled, version = EXCLUDED.version WHERE kpi_shifts.version < EXCLUDED.version`
	upsertCoverageSQL = `INSERT INTO kpi_coverage (scheduled_shift_id, path_id, site, required_heads, published_heads, version) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (scheduled_shift_id, path_id) DO UPDATE SET site = EXCLUDED.site, required_heads = EXCLUDED.required_heads,
			published_heads = EXCLUDED.published_heads, version = EXCLUDED.version WHERE kpi_coverage.version < EXCLUDED.version`
	// upsertAssignmentSQL reads the regular shift of the site in the statement that writes the row: the policy in effect when the
	// assignment is projected, never the one a report is asked under.
	upsertAssignmentSQL = `INSERT INTO kpi_assignments (scheduled_shift_id, associate_ref, present, shift_start, assign_version, shift_minutes, regular_minutes)
		VALUES ($1, $2, $3, $4, $5, $6, (SELECT regular_shift_minutes FROM kpi_work_rules WHERE site = $7))
		ON CONFLICT (scheduled_shift_id, associate_ref) DO UPDATE SET present = EXCLUDED.present, shift_start = EXCLUDED.shift_start,
			assign_version = EXCLUDED.assign_version, shift_minutes = EXCLUDED.shift_minutes, regular_minutes = EXCLUDED.regular_minutes
		WHERE kpi_assignments.assign_version < EXCLUDED.assign_version`
	upsertWorkRuleSQL = `INSERT INTO kpi_work_rules (site, regular_shift_minutes, version) VALUES ($1, NULLIF($2::int, 0), $3)
		ON CONFLICT (site) DO UPDATE SET regular_shift_minutes = EXCLUDED.regular_shift_minutes, version = EXCLUDED.version
		WHERE kpi_work_rules.version < EXCLUDED.version`
	upsertGapSQL = `INSERT INTO kpi_coverage_gaps (scheduled_shift_id, path_id, site, gap_heads, version) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (scheduled_shift_id, path_id) DO UPDATE SET site = EXCLUDED.site, gap_heads = EXCLUDED.gap_heads, version = EXCLUDED.version
		WHERE kpi_coverage_gaps.version < EXCLUDED.version`
	upsertMissSQL = `INSERT INTO kpi_assignments (scheduled_shift_id, associate_ref, miss_outcome, miss_version) VALUES ($1, $2, $3, $4)
		ON CONFLICT (scheduled_shift_id, associate_ref) DO UPDATE SET miss_outcome = EXCLUDED.miss_outcome,
			miss_version = EXCLUDED.miss_version WHERE kpi_assignments.miss_version < EXCLUDED.miss_version`
	insertLateChangeSQL = `INSERT INTO kpi_late_changes (event_id, scheduled_shift_id, kind) VALUES ($1, $2, $3) ON CONFLICT (event_id) DO NOTHING`
	upsertOfferSQL      = `INSERT INTO kpi_flex_offers (flex_offer_id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, close_reason, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (flex_offer_id) DO UPDATE SET site = EXCLUDED.site, scheduled_shift_id = EXCLUDED.scheduled_shift_id, path_id = EXCLUDED.path_id,
			kind = EXCLUDED.kind, heads_offered = EXCLUDED.heads_offered, heads_accepted = EXCLUDED.heads_accepted,
			close_reason = EXCLUDED.close_reason, version = EXCLUDED.version WHERE kpi_flex_offers.version < EXCLUDED.version`
)

func applyFact(ctx context.Context, tx pgx.Tx, ev repository.KPIEvent, fact kpi.Fact) error {
	var err error
	switch f := fact.(type) {
	case kpi.ShiftFact:
		_, err = tx.Exec(ctx, upsertShiftSQL, f.Shift.String(), f.Site.String(), f.Date.String(), f.Code.String(), f.Cancelled, f.Version)
	case kpi.CoverageFact:
		_, err = tx.Exec(ctx, upsertCoverageSQL, f.Shift.String(), f.Path.String(), f.Site.String(), f.Required, f.Published, f.Version)
	case kpi.GapFact:
		_, err = tx.Exec(ctx, upsertGapSQL, f.Shift.String(), f.Path.String(), f.Site.String(), f.Gap, f.Version)
	case kpi.WorkRuleFact:
		_, err = tx.Exec(ctx, upsertWorkRuleSQL, f.Site.String(), f.Regular, f.Version)
	case kpi.AssignmentFact:
		err = applyAssignment(ctx, tx, ev, f)
	case kpi.MissFact:
		_, err = tx.Exec(ctx, upsertMissSQL, f.Shift.String(), kpi.AssociateRef(f.Associate), string(f.Outcome), f.Version)
	case kpi.OfferFact:
		_, err = tx.Exec(ctx, upsertOfferSQL, f.Offer, f.Site.String(), f.Shift.String(), f.Path.String(), string(f.Kind), f.Offered, f.Accepted, closeReason(f), f.Version)
	default:
		err = fmt.Errorf("%w: no fold for %T", kpi.ErrInvalidFact, fact)
	}
	return err
}

func applyAssignment(ctx context.Context, tx pgx.Tx, ev repository.KPIEvent, f kpi.AssignmentFact) error {
	if _, err := tx.Exec(ctx, upsertAssignmentSQL, f.Shift.String(), kpi.AssociateRef(f.Associate), f.Present, f.Start, f.Version, f.Minutes(), f.Site.String()); err != nil {
		return err
	}
	if kind, late := f.LateChange(); late {
		_, err := tx.Exec(ctx, insertLateChangeSQL, ev.ID, f.Shift.String(), string(kind))
		return err
	}
	return nil
}

// closeReason is the reason of a closed offer and NULL for an open one.
func closeReason(f kpi.OfferFact) *string {
	if !f.Closed {
		return nil
	}
	return &f.Reason
}
