package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// profilePrimaryKey is the constraint a second insert of one associate violates (migration 0004).
const profilePrimaryKey = "work_profiles_pkey"

// ProfileRepo is the pgx-backed ports.ProfileRepo over work_profiles and work_profile_qualifications.
type ProfileRepo struct {
	pool *pgxpool.Pool
}

// NewProfileRepo constructs a ProfileRepo over pool.
func NewProfileRepo(pool *pgxpool.Pool) *ProfileRepo { return &ProfileRepo{pool: pool} }

// profileColumns selects the profile and ALL of its qualifications, as one JSON array sorted by name in
// byte order, in ONE statement: a reader sees one snapshot of the row and its qualifications. The days
// are text built by to_char, so the read does not depend on the session's DateStyle; the instants are
// left to pgx.
const profileColumns = `p.associate_id, p.home_site, p.employment, p.contracted_weekly_minutes, to_char(p.engagement_ends_on, 'YYYY-MM-DD'),
	p.version, p.registered_at, p.updated_at,
	COALESCE((SELECT jsonb_agg(jsonb_build_object('name', q.name, 'valid_from', to_char(q.valid_from, 'YYYY-MM-DD'),
			'valid_until', to_char(q.valid_until, 'YYYY-MM-DD')) ORDER BY q.name)
		FROM work_profile_qualifications q WHERE q.associate_id = p.associate_id), '[]'::jsonb)`

// Save implements ports.ProfileRepo: an insert when expectedVersion is 0, else an update of the row still
// holding that version. A stored associate on insert is profile.ErrProfileExists; a version that moved, or
// a row that is not there, on update is profile.ErrConcurrentUpdate. The qualification rows are replaced in
// the same transaction (the unit of work the caller runs in), after the profile row is written, so a
// refused update touches none of them. The instants are stored as given: timestamptz keeps microseconds.
func (r *ProfileRepo) Save(ctx context.Context, p *profile.WorkProfile, expectedVersion int64) error {
	snap := p.Snapshot()
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		_, err := q.Exec(ctx, `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, engagement_ends_on,
				version, registered_at, updated_at)
			VALUES ($1, $2, $3, $4, NULLIF($5, '')::date, $6, $7, $8)`,
			snap.AssociateId, snap.HomeSite, snap.Employment, snap.ContractedWeeklyMinutes, snap.EngagementEndsOn, snap.Version, snap.RegisteredAt, snap.UpdatedAt)
		if err := mapProfileInsert(err, snap.AssociateId); err != nil {
			return err
		}
		return insertQualifications(ctx, q, snap)
	}
	tag, err := q.Exec(ctx, `UPDATE work_profiles SET home_site = $2, employment = $3, contracted_weekly_minutes = $4,
			engagement_ends_on = NULLIF($5, '')::date, version = $6, updated_at = $7
		WHERE associate_id = $1 AND version = $8`,
		snap.AssociateId, snap.HomeSite, snap.Employment, snap.ContractedWeeklyMinutes, snap.EngagementEndsOn, snap.Version, snap.UpdatedAt, expectedVersion)
	if err != nil {
		return fmt.Errorf("update work profile %s: %w", snap.AssociateId, err)
	}
	if tag.RowsAffected() == 0 {
		return profile.ErrConcurrentUpdate
	}
	if _, err := q.Exec(ctx, `DELETE FROM work_profile_qualifications WHERE associate_id = $1`, snap.AssociateId); err != nil {
		return fmt.Errorf("replace the qualifications of work profile %s: %w", snap.AssociateId, err)
	}
	return insertQualifications(ctx, q, snap)
}

// mapProfileInsert turns the unique violation of the insert into the sentinel of the port.
func mapProfileInsert(err error, id string) error {
	switch violatedConstraint(err) {
	case "":
		if err != nil {
			return fmt.Errorf("insert work profile %s: %w", id, err)
		}
		return nil
	case profilePrimaryKey:
		return profile.ErrProfileExists
	default:
		return fmt.Errorf("insert work profile %s: %w", id, err)
	}
}

// insertQualifications writes every qualification of the snapshot in one statement.
func insertQualifications(ctx context.Context, q querier, snap profile.Snapshot) error {
	if len(snap.Qualifications) == 0 {
		return nil
	}
	names := make([]string, 0, len(snap.Qualifications))
	from := make([]string, 0, len(snap.Qualifications))
	until := make([]string, 0, len(snap.Qualifications))
	for _, s := range snap.Qualifications {
		names, from, until = append(names, s.Name), append(from, s.ValidFrom), append(until, s.ValidUntil)
	}
	_, err := q.Exec(ctx, `INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until)
		SELECT $1, t.name, t.valid_from::date, NULLIF(t.valid_until, '')::date
		FROM unnest($2::text[], $3::text[], $4::text[]) AS t(name, valid_from, valid_until)`, snap.AssociateId, names, from, until)
	if err != nil {
		return fmt.Errorf("insert the qualifications of work profile %s: %w", snap.AssociateId, err)
	}
	return nil
}

// Get implements ports.ProfileRepo.
func (r *ProfileRepo) Get(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	return r.getByID(ctx, id)
}

// GetForUpdate implements ports.ProfileRepo: the profile row is locked until the unit of work ends. The
// lock is taken by a statement of its own and the profile is read by the next one. In one statement a
// writer that waited for the lock would read the profile row as the winner left it, and the qualification
// rows, which that statement does not lock, as they were when it began: a profile with the version of
// the winner and the qualifications of before it, so the writer's save would drop what the winner
// granted. A statement that starts after the lock is granted sees everything the winner committed.
func (r *ProfileRepo) GetForUpdate(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	if !id.Valid() {
		return nil, fmt.Errorf("%w: work profile %s", ports.ErrNotFound, id)
	}
	var locked string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT associate_id FROM work_profiles WHERE associate_id = $1 FOR UPDATE`, id.String()).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: work profile %s", ports.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("lock work profile %s: %w", id, err)
	}
	return r.getByID(ctx, id)
}

// GetMany implements ports.ProfileRepo: one statement reads every profile among the ids with all of its
// qualifications, whatever the number of ids. An id no row can hold is left out of the statement instead of failing it.
func (r *ProfileRepo) GetMany(ctx context.Context, ids []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		if id.Valid() {
			keys = append(keys, id.String())
		}
	}
	out := make(map[shared.AssociateId]*profile.WorkProfile, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT `+profileColumns+` FROM work_profiles p WHERE p.associate_id = ANY($1::text[])`, keys)
	if err != nil {
		return nil, fmt.Errorf("read work profiles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		snap, err := scanProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("read work profiles: %w", err)
		}
		p, err := restoreProfile(snap)
		if err != nil {
			return nil, err
		}
		out[shared.AssociateId(snap.AssociateId)] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read work profiles: %w", err)
	}
	return out, nil
}

func (r *ProfileRepo) getByID(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	if !id.Valid() { // an id no row can hold (a NUL byte, invalid UTF-8) is a miss, not a database error
		return nil, fmt.Errorf("%w: work profile %s", ports.ErrNotFound, id)
	}
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+profileColumns+` FROM work_profiles p WHERE p.associate_id = $1`, id.String())
	snap, err := scanProfile(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: work profile %s", ports.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("read work profile %s: %w", id, err)
	}
	return restoreProfile(snap)
}

// qualificationJSON is the shape of one qualification inside the aggregated column.
type qualificationJSON struct {
	Name       string  `json:"name"`
	ValidFrom  string  `json:"valid_from"`
	ValidUntil *string `json:"valid_until"`
}

func scanProfile(row pgx.Row) (profile.Snapshot, error) {
	var (
		snap  profile.Snapshot
		end   *string
		quals []byte
	)
	if err := row.Scan(&snap.AssociateId, &snap.HomeSite, &snap.Employment, &snap.ContractedWeeklyMinutes, &end,
		&snap.Version, &snap.RegisteredAt, &snap.UpdatedAt, &quals); err != nil {
		return profile.Snapshot{}, err
	}
	if end != nil {
		snap.EngagementEndsOn = *end
	}
	snap.RegisteredAt, snap.UpdatedAt = snap.RegisteredAt.UTC(), snap.UpdatedAt.UTC()
	var in []qualificationJSON
	if err := json.Unmarshal(quals, &in); err != nil {
		return profile.Snapshot{}, fmt.Errorf("%w: work profile %s: qualifications: %w", profile.ErrInvalidSnapshot, snap.AssociateId, err)
	}
	snap.Qualifications = make([]profile.QualificationSnapshot, 0, len(in))
	for _, q := range in {
		qs := profile.QualificationSnapshot{Name: q.Name, ValidFrom: q.ValidFrom}
		if q.ValidUntil != nil {
			qs.ValidUntil = *q.ValidUntil
		}
		snap.Qualifications = append(snap.Qualifications, qs)
	}
	return snap, nil
}

// restoreProfile rebuilds the aggregate; a row that breaks an invariant the CHECK constraints do not
// cover (an id with surrounding blanks, a name with a control character, 65 qualifications) is
// ErrInvalidSnapshot naming the associate, never a panic.
func restoreProfile(snap profile.Snapshot) (*profile.WorkProfile, error) {
	p, err := profile.Restore(snap)
	if err != nil {
		return nil, fmt.Errorf("restore work profile %s: %w", snap.AssociateId, err)
	}
	return p, nil
}
