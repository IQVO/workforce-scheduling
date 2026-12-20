package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Names of the constraints a refused insert is told apart by (migration 0001).
const (
	shiftPrimaryKey = "scheduled_shifts_pkey"
	shiftNaturalKey = "scheduled_shifts_natural_key"
)

// ShiftRepo is the pgx-backed ports.ShiftRepo over scheduled_shifts.
type ShiftRepo struct {
	pool *pgxpool.Pool
}

// NewShiftRepo constructs a ShiftRepo over pool.
func NewShiftRepo(pool *pgxpool.Pool) *ShiftRepo { return &ShiftRepo{pool: pool} }

// shiftColumns selects the date as text built by to_char, so the read does not depend on the
// session's DateStyle, and leaves the instants to pgx, which reads them as UTC. The id gets its
// own output name: a bare ORDER BY id would sort by the text column instead of the uuid and
// could not use the index.
const shiftColumns = `id::text AS id_text, site, to_char(shift_date, 'YYYY-MM-DD'), code, start_at, end_at, start_offset_seconds, end_offset_seconds,
	breaks, status, cancel_reason, pattern_version, version`

// Instants are stored as timestamptz, which keeps microseconds. The whole-minute rule of the domain
// (a window and its breaks are whole minutes) is what makes that lossless: if it is ever relaxed
// below the microsecond, this adapter must be revisited before it is.

// Save implements ports.ShiftRepo: an insert when expectedVersion is 0, else an update of the
// row still holding that version. An id that exists, a version that moved or a row that is not
// there is calendar.ErrConcurrentUpdate; a second shift on a natural key is
// calendar.ErrShiftAlreadyScheduled, whether the first is cancelled or not.
func (r *ShiftRepo) Save(ctx context.Context, s *calendar.ScheduledShift, expectedVersion int64) error {
	snap := s.Snapshot()
	breaks, err := encodeBreaks(snap.Breaks)
	if err != nil {
		return err
	}
	_, startOffset := snap.Start.Zone()
	_, endOffset := snap.End.Zone()
	q := queryFor(ctx, r.pool)
	if expectedVersion == 0 {
		_, err = q.Exec(ctx, `INSERT INTO scheduled_shifts (id, site, shift_date, code, start_at, end_at, start_offset_seconds, end_offset_seconds,
				breaks, status, cancel_reason, pattern_version, version)
			VALUES ($1::uuid, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			snap.Id, snap.Site, snap.Date, snap.Code, snap.Start, snap.End, startOffset, endOffset, breaks, snap.Status, snap.CancelReason, snap.PatternVersion, snap.Version)
		return mapShiftWrite(err, snap, "insert")
	}
	tag, err := q.Exec(ctx, `UPDATE scheduled_shifts SET start_at = $2, end_at = $3, start_offset_seconds = $4, end_offset_seconds = $5,
			breaks = $6, status = $7, cancel_reason = $8, pattern_version = $9, version = $10, updated_at = now()
		WHERE id = $1::uuid AND version = $11`,
		snap.Id, snap.Start, snap.End, startOffset, endOffset, breaks, snap.Status, snap.CancelReason, snap.PatternVersion, snap.Version, expectedVersion)
	if err != nil {
		return mapShiftWrite(err, snap, "update")
	}
	if tag.RowsAffected() == 0 {
		return calendar.ErrConcurrentUpdate
	}
	return nil
}

// mapShiftWrite turns the unique violations of a shift write into the sentinels of the port.
func mapShiftWrite(err error, snap calendar.ShiftSnapshot, verb string) error {
	switch violatedConstraint(err) {
	case "":
		if err != nil {
			return fmt.Errorf("%s shift %s: %w", verb, snap.Id, err)
		}
		return nil
	case shiftPrimaryKey:
		return calendar.ErrConcurrentUpdate
	case shiftNaturalKey:
		return calendar.ErrShiftAlreadyScheduled
	default:
		return fmt.Errorf("%s shift %s: %w", verb, snap.Id, err)
	}
}

// Get implements ports.ShiftRepo.
func (r *ShiftRepo) Get(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error) {
	return r.getByID(ctx, id, "")
}

// GetForUpdate implements ports.ShiftRepo: the row is locked until the unit of work ends.
func (r *ShiftRepo) GetForUpdate(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error) {
	return r.getByID(ctx, id, " FOR UPDATE")
}

func (r *ShiftRepo) getByID(ctx context.Context, id shared.ScheduledShiftId, lock string) (*calendar.ScheduledShift, error) {
	if !id.Valid() { // an id the uuid column cannot hold is a miss, not a database error
		return nil, fmt.Errorf("%w: shift %s", ports.ErrNotFound, id)
	}
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+shiftColumns+` FROM scheduled_shifts WHERE id = $1::uuid`+lock, id.String())
	return restoreOne(row, id.String())
}

// GetByNaturalKey implements ports.ShiftRepo.
func (r *ShiftRepo) GetByNaturalKey(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode) (*calendar.ScheduledShift, error) {
	row := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT `+shiftColumns+` FROM scheduled_shifts WHERE site = $1 AND shift_date = $2::date AND code = $3`,
		site.String(), date.String(), code.String())
	return restoreOne(row, fmt.Sprintf("%s %s %s", site, date, code))
}

func restoreOne(row pgx.Row, what string) (*calendar.ScheduledShift, error) {
	snap, err := scanShift(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: shift %s", ports.ErrNotFound, what)
	}
	if err != nil {
		return nil, fmt.Errorf("read shift %s: %w", what, err)
	}
	return restoreShift(snap)
}

func scanShift(row pgx.Row) (calendar.ShiftSnapshot, error) {
	var (
		snap                   calendar.ShiftSnapshot
		start, end             time.Time
		startOffset, endOffset int32
		breaks                 []byte
	)
	if err := row.Scan(&snap.Id, &snap.Site, &snap.Date, &snap.Code, &start, &end, &startOffset, &endOffset,
		&breaks, &snap.Status, &snap.CancelReason, &snap.PatternVersion, &snap.Version); err != nil {
		return calendar.ShiftSnapshot{}, err
	}
	// The column holds the instant only: each one goes back into the offset stored beside it.
	snap.Start = start.UTC().In(time.FixedZone("", int(startOffset)))
	snap.End = end.UTC().In(time.FixedZone("", int(endOffset)))
	var err error
	if snap.Breaks, err = decodeBreaks(breaks); err != nil {
		return calendar.ShiftSnapshot{}, fmt.Errorf("shift %s: %w", snap.Id, err)
	}
	return snap, nil
}

// restoreShift rebuilds the aggregate; a row that breaks an invariant (an offset that puts the
// start on another date, say) is ErrInvalidSnapshot naming the shift, never a panic.
func restoreShift(snap calendar.ShiftSnapshot) (*calendar.ScheduledShift, error) {
	s, err := calendar.RestoreShift(snap)
	if err != nil {
		return nil, fmt.Errorf("restore shift %s: %w", snap.Id, err)
	}
	return s, nil
}
