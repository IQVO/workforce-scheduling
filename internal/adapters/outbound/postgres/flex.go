package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// FlexOfferRepo is the pgx-backed ports.FlexOfferRepo over flex_offers and flex_offer_acceptances (migration 0011).
type FlexOfferRepo struct {
	pool *pgxpool.Pool
}

// NewFlexOfferRepo constructs a FlexOfferRepo over pool.
func NewFlexOfferRepo(pool *pgxpool.Pool) *FlexOfferRepo { return &FlexOfferRepo{pool: pool} }

// oneOpenPerKey is the partial unique index that keeps a scheduled shift and path to one OPEN offer.
const oneOpenPerKey = "flex_offers_one_open_per_key"

// flexColumns is the column list every read selects, in the order scanFlex reads it.
const flexColumns = `id::text, site, scheduled_shift_id::text, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state,
	close_reason, version, opened_at, closed_at, updated_at`

const flexInsertColumns = `id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state,
	close_reason, version, opened_at, closed_at, updated_at`

// Save implements ports.FlexOfferRepo: an insert when expectedVersion is 0, else an update of the row still holding that version,
// and in both the heads the offer holds beyond the ones stored. An id that is stored on insert, a version that moved and a row
// that is not there on update are all flex.ErrConcurrentUpdate; a second OPEN offer of the key is flex.ErrOpenOfferExists. The
// insert is ON CONFLICT DO NOTHING on the id so that a lost race does not abort the transaction of the REST edge.
func (r *FlexOfferRepo) Save(ctx context.Context, o *flex.Offer, expectedVersion int64) error {
	snap := o.Snapshot()
	q := queryFor(ctx, r.pool)
	stored := 0
	var err error
	if expectedVersion == 0 {
		err = r.insert(ctx, q, snap)
	} else {
		stored, err = r.update(ctx, q, snap, expectedVersion)
	}
	if err != nil {
		return err
	}
	return r.addAcceptances(ctx, q, snap, stored)
}

func (r *FlexOfferRepo) insert(ctx context.Context, q querier, snap flex.Snapshot) error {
	tag, err := q.Exec(ctx, `INSERT INTO flex_offers (`+flexInsertColumns+`) VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		ON CONFLICT (id) DO NOTHING`,
		snap.Id, snap.Site, snap.ShiftId, snap.Path, snap.Kind, snap.Heads, len(snap.Acceptances), snap.Opens, snap.Closes, snap.Reason, snap.State,
		closeText(snap.CloseReason), snap.Version, snap.OpenedAt, stamp(snap.ClosedAt), snap.UpdatedAt)
	if err != nil {
		return flexSaveError(err, "insert", snap.Id)
	}
	if tag.RowsAffected() == 0 {
		return flex.ErrConcurrentUpdate
	}
	return nil
}

// update replaces the row still holding expectedVersion and returns how many heads it held. The old count of heads is read in the
// statement that updates, as the row it replaces: the heads beyond it are the new ones.
func (r *FlexOfferRepo) update(ctx context.Context, q querier, snap flex.Snapshot, expectedVersion int64) (int, error) {
	var stored int
	err := q.QueryRow(ctx, `WITH old AS (SELECT heads_accepted FROM flex_offers WHERE id = $1::uuid AND version = $8 FOR UPDATE),
		upd AS (UPDATE flex_offers SET heads_accepted = $2, state = $3, close_reason = $4, version = $5, closed_at = $6, updated_at = $7
			WHERE id = $1::uuid AND version = $8 RETURNING 1)
		SELECT old.heads_accepted FROM old, upd`,
		snap.Id, len(snap.Acceptances), snap.State, closeText(snap.CloseReason), snap.Version, stamp(snap.ClosedAt), snap.UpdatedAt, expectedVersion).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, flex.ErrConcurrentUpdate
	}
	if err != nil {
		return 0, flexSaveError(err, "update", snap.Id)
	}
	return stored, nil
}

// addAcceptances writes the heads beyond the first `stored` ones, with their positions. A second head of one associate is refused
// by the primary key, which the aggregate never lets through: the error is the data's, not a conflict to retry.
func (r *FlexOfferRepo) addAcceptances(ctx context.Context, q querier, snap flex.Snapshot, stored int) error {
	if len(snap.Acceptances) <= stored {
		return nil
	}
	who := make([]string, 0, len(snap.Acceptances)-stored)
	at := make([]time.Time, 0, cap(who))
	pos := make([]int32, 0, cap(who))
	for i, a := range snap.Acceptances[stored:] {
		who, at, pos = append(who, a.AssociateId), append(at, a.At), append(pos, int32(stored+i+1)) //nolint:gosec // a position is 1..100
	}
	if _, err := q.Exec(ctx, `INSERT INTO flex_offer_acceptances (flex_offer_id, associate_id, accepted_at, position)
		SELECT $1::uuid, u.who, u.at, u.pos FROM unnest($2::text[], $3::timestamptz[], $4::int[]) AS u(who, at, pos)`, snap.Id, who, at, pos); err != nil {
		return fmt.Errorf("insert the heads of flex offer %s: %w", snap.Id, err)
	}
	return nil
}

// flexSaveError maps the refusal of the one-open-offer index and wraps any other error with what was being written.
func flexSaveError(err error, what, id string) error {
	if violatedConstraint(err) == oneOpenPerKey {
		return flex.ErrOpenOfferExists
	}
	return fmt.Errorf("%s flex offer %s: %w", what, id, err)
}

func closeText(c string) *string {
	if c == "" {
		return nil
	}
	return &c
}

// Get implements ports.FlexOfferRepo: a plain read, no lock.
func (r *FlexOfferRepo) Get(ctx context.Context, id flex.Id) (*flex.Offer, error) {
	return r.read(ctx, id)
}

// GetForUpdate implements ports.FlexOfferRepo: the row is locked by a statement of its own and the offer is read by the next one, so
// a writer that waited for the lock reads the row and the heads as the winner left them.
func (r *FlexOfferRepo) GetForUpdate(ctx context.Context, id flex.Id) (*flex.Offer, error) {
	if !id.Valid() { // an id the uuid column cannot hold is a miss, not a database error
		return nil, fmt.Errorf("%w: flex offer %s", ports.ErrNotFound, id)
	}
	var locked string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT id::text FROM flex_offers WHERE id = $1::uuid FOR UPDATE`, id.String()).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: flex offer %s", ports.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("lock flex offer %s: %w", id, err)
	}
	return r.read(ctx, id)
}

// read loads an offer and its heads in ONE statement, so both come from one snapshot. Two statements would each take their own
// under READ COMMITTED, and a head accepted and committed between them (the row says 0 heads, the next statement finds one) is a
// torn offer. The heads are two arrays of the same subquery order, taken in the order they were accepted.
func (r *FlexOfferRepo) read(ctx context.Context, id flex.Id) (*flex.Offer, error) {
	if !id.Valid() {
		return nil, fmt.Errorf("%w: flex offer %s", ports.ErrNotFound, id)
	}
	var (
		who []string
		at  []time.Time
	)
	snap, err := scanFlex(queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+flexColumns+`,
		ARRAY(SELECT a.associate_id FROM flex_offer_acceptances a WHERE a.flex_offer_id = flex_offers.id ORDER BY a.position),
		ARRAY(SELECT a.accepted_at FROM flex_offer_acceptances a WHERE a.flex_offer_id = flex_offers.id ORDER BY a.position)
		FROM flex_offers WHERE id = $1::uuid`, id.String()), &who, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: flex offer %s", ports.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("read flex offer %s: %w", id, err)
	}
	for i := range who {
		snap.Acceptances = append(snap.Acceptances, flex.AcceptanceSnapshot{AssociateId: who[i], At: at[i].UTC()})
	}
	return restoreFlex(snap)
}

// acceptancesOf reads the heads of the offers, in the order they were taken.
func (r *FlexOfferRepo) acceptancesOf(ctx context.Context, q querier, ids []string) (map[string][]flex.AcceptanceSnapshot, error) {
	rows, err := q.Query(ctx, `SELECT flex_offer_id::text, associate_id, accepted_at FROM flex_offer_acceptances
		WHERE flex_offer_id = ANY($1::uuid[]) ORDER BY flex_offer_id, position`, ids)
	if err != nil {
		return nil, fmt.Errorf("read the heads of flex offers: %w", err)
	}
	defer rows.Close()
	out := map[string][]flex.AcceptanceSnapshot{}
	for rows.Next() {
		var id string
		var a flex.AcceptanceSnapshot
		if err := rows.Scan(&id, &a.AssociateId, &a.At); err != nil {
			return nil, fmt.Errorf("read the heads of flex offers: %w", err)
		}
		a.At = a.At.UTC()
		out[id] = append(out[id], a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the heads of flex offers: %w", err)
	}
	return out, nil
}

// flexRow is a snapshot and the count of heads the row says, which a listing serves without reading the heads.
type flexRow struct {
	flex.Snapshot
	accepted int
}

// scanFlex scans the columns of flexColumns and then the extra destinations, for the columns a read adds after them.
func scanFlex(row pgx.Row, extra ...any) (flexRow, error) {
	var (
		s      flexRow
		reason *string
		closed *time.Time
	)
	if err := row.Scan(append([]any{&s.Id, &s.Site, &s.ShiftId, &s.Path, &s.Kind, &s.Heads, &s.accepted, &s.Opens, &s.Closes, &s.Reason, &s.State, &reason, &s.Version,
		&s.OpenedAt, &closed, &s.UpdatedAt}, extra...)...); err != nil {
		return flexRow{}, err
	}
	s.Opens, s.Closes, s.OpenedAt, s.UpdatedAt = s.Opens.UTC(), s.Closes.UTC(), s.OpenedAt.UTC(), s.UpdatedAt.UTC()
	if reason != nil {
		s.CloseReason = *reason
	}
	if closed != nil {
		s.ClosedAt = closed.UTC()
	}
	return s, nil
}

// restoreFlex rebuilds the aggregate; a row that breaks an invariant the CHECK constraints do not cover (a site with a control
// character) or whose heads do not agree with its count is ErrInvalidSnapshot naming the offer, never a panic.
func restoreFlex(s flexRow) (*flex.Offer, error) {
	if len(s.Acceptances) != s.accepted {
		return nil, fmt.Errorf("restore flex offer %s: %w: the row counts %d heads and holds %d", s.Id, flex.ErrInvalidSnapshot, s.accepted, len(s.Acceptances))
	}
	o, err := flex.Restore(s.Snapshot)
	if err != nil {
		return nil, fmt.Errorf("restore flex offer %s: %w", s.Id, err)
	}
	return o, nil
}
