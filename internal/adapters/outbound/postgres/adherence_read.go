package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// AdherenceReader is the pgx-backed ports.AdherenceReader over schedule_adherence and attendance_records.
type AdherenceReader struct {
	pool *pgxpool.Pool
}

// NewAdherenceReader constructs an AdherenceReader over pool.
func NewAdherenceReader(pool *pgxpool.Pool) *AdherenceReader { return &AdherenceReader{pool: pool} }

// adherenceEntryColumns is a row with the flag of its shift: the calendar's status is joined at the time of the read, by
// the primary key of the shift, and a shift the database does not hold is not cancelled.
const (
	adherenceEntryColumns = adherenceColumns + `, COALESCE(s.status = 'CANCELLED', false)`
	adherenceEntryFrom    = ` FROM schedule_adherence a LEFT JOIN scheduled_shifts s ON s.id = a.scheduled_shift_id`
)

// Get implements ports.AdherenceReader.
func (r *AdherenceReader) Get(ctx context.Context, key adherence.Key) (repository.AdherenceEntry, error) {
	var cancelled bool
	row, err := scanAdherence(queryFor(ctx, r.pool).QueryRow(ctx,
		`SELECT `+adherenceEntryColumns+adherenceEntryFrom+` WHERE a.scheduled_shift_id = $1::uuid AND a.associate_id = $2`, key.Shift.String(), key.Associate.String()), &cancelled)
	if isNoRows(err) {
		return repository.AdherenceEntry{}, fmt.Errorf("%w: adherence of %s for %s", ports.ErrNotFound, key.Shift, key.Associate)
	}
	return repository.AdherenceEntry{Row: row, ShiftCancelled: cancelled}, err
}

// List implements ports.AdherenceReader. The statement is built from constant predicates, one per field the filter sets,
// each a plain comparison on an indexed column, with every value bound as a parameter: the keyset comparison is a row
// comparison on the (site, scheduled shift, associate) index. The ORDER BY names the table's columns: the shift is
// selected as text, and a bare name in an ORDER BY means the output column, which would sort the text and give up the
// order of the index.
func (r *AdherenceReader) List(ctx context.Context, f repository.AdherenceFilter) ([]repository.AdherenceEntry, error) {
	if f.Limit < 1 || (f.Status != "" && !f.Status.Valid()) || (!f.From.IsZero() && !f.To.IsZero() && f.To.Before(f.From)) {
		return nil, repository.ErrInvalidAdherenceFilter
	}
	where, args := adherencePredicates(f)
	args = append(args, f.Limit)
	sql := `SELECT ` + adherenceEntryColumns + adherenceEntryFrom + whereClause(where) +
		` ORDER BY a.site, a.scheduled_shift_id, a.associate_id LIMIT $` + strconv.Itoa(len(args))
	rows, err := queryFor(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []repository.AdherenceEntry
	for rows.Next() {
		var cancelled bool
		row, err := scanAdherence(rows, &cancelled)
		if err != nil {
			return nil, err
		}
		out = append(out, repository.AdherenceEntry{Row: row, ShiftCancelled: cancelled})
	}
	return out, classifyStoreError(rows.Err())
}

// Unmatched implements ports.AdherenceReader: the stored facts that name no site, in the byte order of their id, from the
// partial index that holds exactly them.
func (r *AdherenceReader) Unmatched(ctx context.Context, f repository.UnmatchedAttendanceFilter) ([]repository.UnmatchedAttendance, error) {
	if f.Limit < 1 {
		return nil, repository.ErrInvalidAdherenceFilter
	}
	rows, err := queryFor(ctx, r.pool).Query(ctx, `SELECT event_id, associate_id, kind, occurred_at, received_at FROM attendance_records
		WHERE site IS NULL AND event_id > $1 ORDER BY event_id LIMIT $2`, f.After, f.Limit)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	var out []repository.UnmatchedAttendance
	for rows.Next() {
		var u repository.UnmatchedAttendance
		var who, kind string
		if err := rows.Scan(&u.ID, &who, &kind, &u.At, &u.ReceivedAt); err != nil {
			return nil, fmt.Errorf("read an attendance fact: %w", err)
		}
		u.Associate, u.Kind, u.At, u.ReceivedAt = shared.AssociateId(who), adherence.Kind(kind), u.At.UTC(), u.ReceivedAt.UTC()
		out = append(out, u)
	}
	return out, classifyStoreError(rows.Err())
}

// CountUnmatched implements ports.AdherenceReader.
func (r *AdherenceReader) CountUnmatched(ctx context.Context) (int, error) {
	var n int
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT count(*) FROM attendance_records WHERE site IS NULL`).Scan(&n)
	return n, err
}

// adherencePredicates is the WHERE of the listing: one constant predicate per field the filter sets, every value bound as a
// parameter.
func adherencePredicates(f repository.AdherenceFilter) (where []string, args []any) {
	bind := func(predicate string, value any) {
		args = append(args, value)
		where = append(where, strings.Replace(predicate, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if f.Site != "" {
		bind("a.site = ?", f.Site.String())
	}
	if f.Associate != "" {
		bind("a.associate_id = ?", f.Associate.String())
	}
	if f.Shift != "" {
		bind("a.scheduled_shift_id = ?::uuid", f.Shift.String())
	}
	if f.Status != "" {
		bind("a.status = ?", string(f.Status))
	}
	if !f.From.IsZero() {
		bind("a.shift_date >= ?::date", f.From.String())
	}
	if !f.To.IsZero() {
		bind("a.shift_date <= ?::date", f.To.String())
	}
	if f.After != nil {
		args = append(args, f.After.Site.String(), f.After.Key.Shift.String(), f.After.Key.Associate.String())
		n := len(args)
		where = append(where, fmt.Sprintf("(a.site, a.scheduled_shift_id, a.associate_id) > ($%d, $%d::uuid, $%d)", n-2, n-1, n))
	}
	return where, args
}
