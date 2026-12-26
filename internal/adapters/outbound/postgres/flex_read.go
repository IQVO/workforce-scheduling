package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// lockOpenOrder is the order every statement that locks open offers takes them in: the shift, then the path in byte order, then the
// id. The sort sits below the lock, so a caller that locks a set locks it in this order, and two callers never wait for each other
// in a circle (ADR 0019). The columns are named with the table: the select list turns the ids into text under the same names, and a
// bare name in an ORDER BY is the OUTPUT column first, which would sort by the text of the id and let no index serve the order.
const lockOpenOrder = ` ORDER BY flex_offers.scheduled_shift_id, flex_offers.path_id COLLATE "C", flex_offers.id FOR UPDATE`

// LockOpen implements ports.FlexOfferRepo: the OPEN offers of the keys, locked in one statement in the byte order of their keys.
func (r *FlexOfferRepo) LockOpen(ctx context.Context, keys []flex.Key) ([]*flex.Offer, error) {
	shifts, paths := make([]string, 0, len(keys)), make([]string, 0, len(keys))
	for _, k := range keys {
		if k.Shift.Valid() && k.Path.Valid() { // a key no row can hold names nothing
			shifts, paths = append(shifts, k.Shift.String()), append(paths, k.Path.String())
		}
	}
	if len(shifts) == 0 {
		return nil, nil
	}
	return r.lockOpen(ctx, `SELECT `+flexColumns+` FROM flex_offers WHERE state = 'OPEN'
		AND (scheduled_shift_id, path_id) IN (SELECT t.shift::uuid, t.path FROM unnest($1::text[], $2::text[]) AS t(shift, path))`+lockOpenOrder, shifts, paths)
}

// LockOpenOfShift implements ports.FlexOfferRepo: the OPEN offers of every path of the shift, locked in the same order.
func (r *FlexOfferRepo) LockOpenOfShift(ctx context.Context, shift shared.ScheduledShiftId) ([]*flex.Offer, error) {
	if !shift.Valid() {
		return nil, nil
	}
	return r.lockOpen(ctx, `SELECT `+flexColumns+` FROM flex_offers WHERE state = 'OPEN' AND scheduled_shift_id = $1::uuid`+lockOpenOrder, shift.String())
}

func (r *FlexOfferRepo) lockOpen(ctx context.Context, sql string, args ...any) ([]*flex.Offer, error) {
	q := queryFor(ctx, r.pool)
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("lock the open flex offers: %w", err)
	}
	var snaps []flexRow
	for rows.Next() {
		snap, err := scanFlex(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("read the open flex offers: %w", err)
		}
		snaps = append(snaps, snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock the open flex offers: %w", err)
	}
	if len(snaps) == 0 {
		return nil, nil
	}
	ids := make([]string, len(snaps))
	for i, s := range snaps {
		ids[i] = s.Id
	}
	heads, err := r.acceptancesOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*flex.Offer, 0, len(snaps))
	for _, s := range snaps {
		s.Acceptances = heads[s.Id]
		o, err := restoreFlex(s)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// ShareCoverage implements ports.FlexOfferRepo: the coverage row of the key, held in SHARE mode until the end of the transaction.
func (r *FlexOfferRepo) ShareCoverage(ctx context.Context, key flex.Key) (flex.Coverage, error) {
	if !key.Shift.Valid() || !key.Path.Valid() {
		return flex.Coverage{}, nil
	}
	var c flex.Coverage
	var version int64
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT required_version, site_mismatch, required_heads, published_heads FROM coverage
		WHERE scheduled_shift_id = $1::uuid AND path_id = $2 FOR SHARE`, key.Shift.String(), key.Path.String()).Scan(&version, &c.SiteMismatch, &c.Required, &c.Published)
	if errors.Is(err, pgx.ErrNoRows) {
		return flex.Coverage{}, nil
	}
	if err != nil {
		return flex.Coverage{}, fmt.Errorf("read the coverage of a flex offer: %w", err)
	}
	c.Known = version > 0
	return c, nil
}

// Coverage implements ports.FlexOfferRepo: the coverage rows of the keys, read without a lock.
func (r *FlexOfferRepo) Coverage(ctx context.Context, keys []flex.Key) (map[flex.Key]flex.Coverage, error) {
	out := make(map[flex.Key]flex.Coverage, len(keys))
	shifts, paths := make([]string, 0, len(keys)), make([]string, 0, len(keys))
	for _, k := range keys {
		if k.Shift.Valid() && k.Path.Valid() {
			shifts, paths = append(shifts, k.Shift.String()), append(paths, k.Path.String())
		}
	}
	if len(shifts) == 0 {
		return out, nil
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT c.scheduled_shift_id::text, c.path_id, c.required_version, c.site_mismatch, c.required_heads, c.published_heads
		FROM coverage c WHERE (c.scheduled_shift_id, c.path_id) IN (SELECT t.shift::uuid, t.path FROM unnest($1::text[], $2::text[]) AS t(shift, path))`, shifts, paths)
	if err != nil {
		return nil, fmt.Errorf("read the coverage of flex offers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var shift, path string
		var version int64
		var c flex.Coverage
		if err := rows.Scan(&shift, &path, &version, &c.SiteMismatch, &c.Required, &c.Published); err != nil {
			return nil, fmt.Errorf("read the coverage of flex offers: %w", err)
		}
		c.Known = version > 0
		out[flex.Key{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path)}] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the coverage of flex offers: %w", err)
	}
	return out, nil
}

// List implements ports.FlexOfferRepo: at most f.Limit offers matching the filter, without their heads, ordered by (site,
// scheduled shift, path, id) in byte order and strictly after f.After.
func (r *FlexOfferRepo) List(ctx context.Context, f repository.FlexFilter) ([]repository.FlexSummary, error) {
	if f.Limit < 1 || (f.Kind != "" && !f.Kind.Valid()) || (f.State != "" && !f.State.Valid()) {
		return nil, repository.ErrInvalidFlexFilter
	}
	sql, args := flexListQuery(f)
	rows, err := queryFor(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list flex offers: %w", err)
	}
	defer rows.Close()
	out := make([]repository.FlexSummary, 0, min(f.Limit, 128))
	for rows.Next() {
		snap, err := scanFlex(rows)
		if err != nil {
			return nil, fmt.Errorf("read flex offers: %w", err)
		}
		out = append(out, repository.FlexSummary{
			Id: flex.Id(snap.Id), Site: shared.SiteCode(snap.Site), Shift: shared.ScheduledShiftId(snap.ShiftId), Path: shared.QualificationName(snap.Path),
			Kind: flex.Kind(snap.Kind), Heads: snap.Heads, HeadsAccepted: snap.accepted, Opens: snap.Opens, Closes: snap.Closes, Reason: flex.Reason(snap.Reason),
			State: flex.State(snap.State), CloseReason: flex.CloseReason(snap.CloseReason), Version: snap.Version, OpenedAt: snap.OpenedAt, ClosedAt: snap.ClosedAt,
			UpdatedAt: snap.UpdatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list flex offers: %w", err)
	}
	return out, nil
}

// flexListOrder is the order of the listing, with the columns named with the table for the reason lockOpenOrder gives: the select
// list has `id::text` and `scheduled_shift_id::text`, and a bare `id` in the ORDER BY would be those texts.
const flexListOrder = `flex_offers.site COLLATE "C", flex_offers.scheduled_shift_id, flex_offers.path_id COLLATE "C", flex_offers.id`

// flexListQuery builds the listing from constant predicates, one per field the filter sets, with every value bound as a parameter.
// The key comparison and the order name the "C" collation again, so the page boundary is a byte comparison whatever the column
// is declared as (the migration also pins it).
func flexListQuery(f repository.FlexFilter) (string, []any) {
	var (
		where []string
		args  []any
	)
	bind := func(predicate string, values ...any) {
		for _, v := range values {
			args = append(args, v)
			predicate = strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where = append(where, predicate)
	}
	if f.Site != "" {
		bind("site = ?", f.Site.String())
	}
	if f.Shift != "" {
		bind("scheduled_shift_id = ?::uuid", f.Shift.String())
	}
	if f.Path != "" {
		bind("path_id = ?", f.Path.String())
	}
	if f.Kind != "" {
		bind("kind = ?", string(f.Kind))
	}
	if f.State != "" {
		bind("state = ?", string(f.State))
	}
	if f.After != nil {
		bind(`(site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id) > (?, ?::uuid, ?, ?::uuid)`, f.After.Site.String(), f.After.Shift.String(), f.After.Path.String(), f.After.Id.String())
	}
	sql := `SELECT ` + flexColumns + ` FROM flex_offers`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, ` AND `)
	}
	args = append(args, f.Limit)
	return sql + ` ORDER BY ` + flexListOrder + ` LIMIT $` + strconv.Itoa(len(args)), args
}
