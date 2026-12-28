package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RulePolicyRepo is the pgx-backed ports.RulePolicyRepo over work_rule_policies.
type RulePolicyRepo struct {
	pool *pgxpool.Pool
}

// NewRulePolicyRepo constructs a RulePolicyRepo over pool.
func NewRulePolicyRepo(pool *pgxpool.Pool) *RulePolicyRepo { return &RulePolicyRepo{pool: pool} }

// rulePolicyColumns is the column list every read selects, in the order scanRulePolicy reads it.
const rulePolicyColumns = `site, max_shift_minutes, min_rest_minutes, max_weekly_minutes, max_consecutive_days, publish_notice_days,
	regular_shift_minutes, version, defined_at, updated_at`

// Save implements ports.RulePolicyRepo: an insert when expectedVersion is 0, else an update of the row
// still holding that version. A stored site on insert is rules.ErrPolicyExists; a version that moved, or a
// row that is not there, on update is rules.ErrConcurrentUpdate. The instants are stored as given:
// timestamptz keeps microseconds.
//
// The insert is ON CONFLICT DO NOTHING, not a unique violation caught afterwards: a violation aborts the
// transaction, and the use case answers a lost first definition by reading the winner's row again in the SAME
// transaction (the REST edge's idempotency unit owns it), which an aborted one would refuse. A concurrent
// insert of the same site waits for the other's commit and then does nothing.
func (r *RulePolicyRepo) Save(ctx context.Context, p *rules.WorkRulePolicy, expectedVersion int64) error {
	snap := p.Snapshot()
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		tag, err := q.Exec(ctx, `INSERT INTO work_rule_policies (`+rulePolicyColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (site) DO NOTHING`,
			snap.Site, snap.MaxShiftMinutes, snap.MinRestMinutes, snap.MaxWeeklyMinutes, snap.MaxConsecutiveDays, snap.PublishNoticeDays,
			nullIfZero(snap.RegularShiftMinutes), snap.Version, snap.DefinedAt, snap.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert work rule policy %s: %w", snap.Site, err)
		}
		if tag.RowsAffected() == 0 {
			return rules.ErrPolicyExists
		}
		return nil
	}
	tag, err := q.Exec(ctx, `UPDATE work_rule_policies SET max_shift_minutes = $2, min_rest_minutes = $3, max_weekly_minutes = $4,
			max_consecutive_days = $5, publish_notice_days = $6, regular_shift_minutes = $10, version = $7, updated_at = $8
		WHERE site = $1 AND version = $9`,
		snap.Site, snap.MaxShiftMinutes, snap.MinRestMinutes, snap.MaxWeeklyMinutes, snap.MaxConsecutiveDays, snap.PublishNoticeDays,
		snap.Version, snap.UpdatedAt, expectedVersion, nullIfZero(snap.RegularShiftMinutes))
	if err != nil {
		return fmt.Errorf("update work rule policy %s: %w", snap.Site, err)
	}
	if tag.RowsAffected() == 0 {
		return rules.ErrConcurrentUpdate
	}
	return nil
}

// Get implements ports.RulePolicyRepo: a plain read, no lock.
func (r *RulePolicyRepo) Get(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return r.read(ctx, site, "")
}

// GetForUpdate implements ports.RulePolicyRepo: the row is locked until the unit of work ends.
func (r *RulePolicyRepo) GetForUpdate(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return r.read(ctx, site, " FOR UPDATE")
}

func (r *RulePolicyRepo) read(ctx context.Context, site shared.SiteCode, lock string) (*rules.WorkRulePolicy, error) {
	if !site.Valid() { // a site no row can hold (a NUL byte, invalid UTF-8) is a miss, not a database error
		return nil, fmt.Errorf("%w: work rules of site %s", ports.ErrNotFound, site)
	}
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+rulePolicyColumns+` FROM work_rule_policies WHERE site = $1`+lock, site.String())
	snap, err := scanRulePolicy(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: work rules of site %s", ports.ErrNotFound, site)
	}
	if err != nil {
		return nil, fmt.Errorf("read work rule policy %s: %w", site, err)
	}
	return restoreRulePolicy(snap)
}

// List implements ports.RulePolicyRepo: at most f.Limit policies ordered by site in byte order and
// strictly after f.After. The comparison and the order name the "C" collation again, so the page boundary
// is a byte comparison whatever the column is declared as (the migration also pins it).
func (r *RulePolicyRepo) List(ctx context.Context, f repository.RulePolicyFilter) ([]*rules.WorkRulePolicy, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidRulePolicyFilter
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT `+rulePolicyColumns+` FROM work_rule_policies
		WHERE ($1 = '' OR site COLLATE "C" > $1) ORDER BY site COLLATE "C" LIMIT $2`, f.After.String(), f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list work rule policies: %w", err)
	}
	defer rows.Close()
	out := make([]*rules.WorkRulePolicy, 0, min(f.Limit, 128))
	for rows.Next() {
		snap, err := scanRulePolicy(rows)
		if err != nil {
			return nil, fmt.Errorf("read work rule policies: %w", err)
		}
		p, err := restoreRulePolicy(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list work rule policies: %w", err)
	}
	return out, nil
}

func scanRulePolicy(row pgx.Row) (rules.Snapshot, error) {
	var snap rules.Snapshot
	var regular *int
	if err := row.Scan(&snap.Site, &snap.MaxShiftMinutes, &snap.MinRestMinutes, &snap.MaxWeeklyMinutes, &snap.MaxConsecutiveDays,
		&snap.PublishNoticeDays, &regular, &snap.Version, &snap.DefinedAt, &snap.UpdatedAt); err != nil {
		return rules.Snapshot{}, err
	}
	if regular != nil {
		snap.RegularShiftMinutes = *regular
	}
	snap.DefinedAt, snap.UpdatedAt = snap.DefinedAt.UTC(), snap.UpdatedAt.UTC()
	return snap, nil
}

// restoreRulePolicy rebuilds the aggregate; a row that breaks an invariant the CHECK constraints do not
// cover (a site with a control character) is ErrInvalidSnapshot naming the site, never a panic.
func restoreRulePolicy(snap rules.Snapshot) (*rules.WorkRulePolicy, error) {
	p, err := rules.Restore(snap)
	if err != nil {
		return nil, fmt.Errorf("restore work rule policy %s: %w", snap.Site, err)
	}
	return p, nil
}

// nullIfZero stores a value the policy may not define as NULL: the aggregate's zero is "none".
func nullIfZero(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}
