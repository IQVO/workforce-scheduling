package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// requirementColumns reads a stored plan back; an absent scheduled shift and an absent shift start read as the empty
// string and as NULL.
const requirementColumns = `site, shift_id, path_id, COALESCE(scheduled_shift_id::text, ''), planned_heads, hours, shift_start, heads_source, version`

// RequirementRepo is the pgx-backed ports.RequirementCopy over labour_plan_requirements (migration 0008): the local
// copy of the labour plans of warehouse-planning. Every statement joins the unit of work carried in ctx, so the
// consumer's claim, the plan and the recompute of the coverage it feeds commit together.
type RequirementRepo struct {
	pool *pgxpool.Pool
}

// NewRequirementRepo constructs a RequirementRepo over pool.
func NewRequirementRepo(pool *pgxpool.Pool) *RequirementRepo { return &RequirementRepo{pool: pool} }

// GetForUpdate implements ports.RequirementCopy. It takes an advisory lock on the plan key first, until the end of
// the transaction, because a row lock cannot hold a key that is not stored yet: two consumers of one new plan
// would both read nothing and the second to write could not tell which shift the first had named.
func (r *RequirementRepo) GetForUpdate(ctx context.Context, key coverage.PlanKey) (coverage.Requirement, bool, error) {
	q := queryFor(ctx, r.pool)
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('labour_plan:' || $1, 0))`, key.String()); err != nil {
		return coverage.Requirement{}, false, fmt.Errorf("lock labour plan %s: %w", key, err)
	}
	req, err := scanRequirement(q.QueryRow(ctx, `SELECT `+requirementColumns+` FROM labour_plan_requirements WHERE site = $1 AND shift_id = $2 AND path_id = $3`,
		key.Site.String(), key.ShiftId, key.Path.String()))
	if errors.Is(err, pgx.ErrNoRows) {
		return coverage.Requirement{}, false, nil
	}
	if err != nil {
		return coverage.Requirement{}, false, fmt.Errorf("read labour plan %s: %w", key, err)
	}
	return req, true, nil
}

func scanRequirement(row pgx.Row) (coverage.Requirement, error) {
	var r coverage.Requirement
	var site, path, shift, source string
	var start *time.Time
	if err := row.Scan(&site, &r.Key.ShiftId, &path, &shift, &r.PlannedHeads, &r.Hours, &start, &source, &r.Version); err != nil {
		return coverage.Requirement{}, err
	}
	r.Key.Site, r.Key.Path, r.ScheduledShift, r.HeadsSource = shared.SiteCode(site), shared.QualificationName(path), shared.ScheduledShiftId(shift), coverage.HeadsSource(source)
	if start != nil {
		r.ShiftStart = start.UTC()
	}
	return r, nil
}

// Save implements ports.RequirementCopy. The WHERE clause is the version guard enforced in the store: an existing
// row is replaced only by a strictly greater version, so an equal or older write is a no-op even when two writers race
// past the caller's own check; changed is false then. A refusal by the data itself wraps ports.ErrStoreRejected.
func (r *RequirementRepo) Save(ctx context.Context, req coverage.Requirement, receivedAt time.Time) (bool, error) {
	var start *time.Time
	if !req.ShiftStart.IsZero() {
		start = &req.ShiftStart
	}
	tag, err := queryFor(ctx, r.pool).Exec(ctx, `
		INSERT INTO labour_plan_requirements (site, shift_id, path_id, scheduled_shift_id, planned_heads, hours, shift_start, heads_source, version, received_at)
		VALUES ($1, $2, $3, NULLIF($4::text, '')::uuid, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (site, shift_id, path_id) DO UPDATE SET
			scheduled_shift_id = EXCLUDED.scheduled_shift_id, planned_heads = EXCLUDED.planned_heads, hours = EXCLUDED.hours,
			shift_start = EXCLUDED.shift_start, heads_source = EXCLUDED.heads_source, version = EXCLUDED.version, received_at = EXCLUDED.received_at
		WHERE labour_plan_requirements.version < EXCLUDED.version`,
		req.Key.Site.String(), req.Key.ShiftId, req.Key.Path.String(), req.ScheduledShift.String(), req.PlannedHeads, req.Hours, start,
		string(req.HeadsSource), req.Version, receivedAt.UTC())
	if err != nil {
		return false, classifyStoreError(err)
	}
	return tag.RowsAffected() > 0, nil
}

// classifyStoreError marks an error the data caused (SQLSTATE class 22, data exception, or 23, integrity constraint
// violation) with ports.ErrStoreRejected so a consumer parks the message at once. Any other error is returned as it
// is: a lost connection, a timeout or a failover is the environment's and the message must be retried, never parked.
func classifyStoreError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && len(pgErr.Code) >= 2 && (pgErr.Code[:2] == "22" || pgErr.Code[:2] == "23") {
		return fmt.Errorf("%w: %w", ports.ErrStoreRejected, err)
	}
	return err
}

// ConsumedEventsRepo is the pgx-backed ports.ConsumedEvents over consumed_events (migration 0008).
type ConsumedEventsRepo struct {
	pool *pgxpool.Pool
}

// NewConsumedEventsRepo constructs the claim store over pool.
func NewConsumedEventsRepo(pool *pgxpool.Pool) *ConsumedEventsRepo {
	return &ConsumedEventsRepo{pool: pool}
}

// Claim implements ports.ConsumedEvents: it records the id for the consumer if absent and reports whether this call
// recorded it. A claim of an id another transaction has not committed yet waits for it.
func (c *ConsumedEventsRepo) Claim(ctx context.Context, consumer, eventId string) (bool, error) {
	tag, err := queryFor(ctx, c.pool).Exec(ctx,
		`INSERT INTO consumed_events (consumer, event_id) VALUES ($1, $2) ON CONFLICT (consumer, event_id) DO NOTHING`, consumer, eventId)
	if err != nil {
		return false, classifyStoreError(err)
	}
	return tag.RowsAffected() > 0, nil
}
