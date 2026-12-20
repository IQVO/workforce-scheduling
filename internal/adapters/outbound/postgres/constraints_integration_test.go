//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// The CHECK constraints are the last line behind the domain: a row written by raw SQL (another
// tool, an old image, a mistake) that breaks a cheap invariant is refused by the database.

const (
	checkViolation  = "23514"
	uniqueViolation = "23505"
)

const insertShiftSQL = `INSERT INTO scheduled_shifts (id, site, shift_date, code, start_at, end_at, start_offset_seconds, end_offset_seconds,
		breaks, status, cancel_reason, pattern_version, version)
	VALUES (@id::uuid, @site, @shift_date::date, @code, @start_at::timestamptz, @end_at::timestamptz, @start_offset, @end_offset,
		@breaks::jsonb, @status, @cancel_reason, @pattern_version, @version)`

func shiftRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"id": "0194f3c2-7b1a-7c3e-8a5d-000000000001", "site": "WH1", "shift_date": "2026-12-21", "code": "S1",
		"start_at": "2026-12-21T08:00:00Z", "end_at": "2026-12-21T16:00:00Z", "start_offset": 0, "end_offset": 0,
		"breaks": "[]", "status": "SCHEDULED", "cancel_reason": "", "pattern_version": 1, "version": 1,
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

const insertPatternSQL = `INSERT INTO shift_patterns (site, code, name, zone, weekdays, start_time, end_time, crosses_midnight, breaks, status, version)
	VALUES (@site, @code, @name, @zone, @weekdays::smallint[], @start_time, @end_time, @crosses, @breaks::jsonb, @status, @version)`

func patternRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"site": "WH1", "code": "S1", "name": "Day", "zone": "UTC", "weekdays": "{1,2}", "start_time": "06:00", "end_time": "14:00",
		"crosses": false, "breaks": "[]", "status": "ACTIVE", "version": 1,
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

type badRow struct {
	name       string
	row        pgx.NamedArgs
	constraint string
}

func shiftChecks() []badRow {
	const fiveBreaks = `[{"offset_minutes":0,"minutes":5,"paid":true},{"offset_minutes":10,"minutes":5,"paid":true},{"offset_minutes":20,"minutes":5,"paid":true},{"offset_minutes":30,"minutes":5,"paid":true},{"offset_minutes":40,"minutes":5,"paid":true}]`
	return []badRow{
		{"end equal to start", pgx.NamedArgs{"end_at": "2026-12-21T08:00:00Z"}, "scheduled_shifts_window_check"},
		{"end before start", pgx.NamedArgs{"end_at": "2026-12-21T07:00:00Z"}, "scheduled_shifts_window_check"},
		{"unknown status", pgx.NamedArgs{"status": "DONE"}, "scheduled_shifts_status_check"},
		{"reason on a scheduled shift", pgx.NamedArgs{"cancel_reason": "SITE_CLOSED"}, "scheduled_shifts_cancel_reason_check"},
		{"cancelled without a reason", pgx.NamedArgs{"status": "CANCELLED", "version": 2}, "scheduled_shifts_cancel_reason_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "scheduled_shifts_version_check"},
		{"negative pattern version", pgx.NamedArgs{"pattern_version": -1}, "scheduled_shifts_pattern_version_check"},
		{"blank site", pgx.NamedArgs{"site": ""}, "scheduled_shifts_site_check"},
		{"empty code", pgx.NamedArgs{"code": ""}, "scheduled_shifts_code_check"},
		{"code of 33 characters", pgx.NamedArgs{"code": strings.Repeat("A", 33)}, "scheduled_shifts_code_check"},
		{"offset of more than a day", pgx.NamedArgs{"start_offset": 90000}, "scheduled_shifts_offsets_check"},
		{"breaks that are not an array", pgx.NamedArgs{"breaks": `{"minutes":5}`}, "scheduled_shifts_breaks_check"},
		{"five breaks", pgx.NamedArgs{"breaks": fiveBreaks}, "scheduled_shifts_breaks_check"},
	}
}

func patternChecks() []badRow {
	return []badRow{
		{"unknown status", pgx.NamedArgs{"status": "PAUSED"}, "shift_patterns_status_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "shift_patterns_version_check"},
		{"no weekday", pgx.NamedArgs{"weekdays": "{}"}, "shift_patterns_weekdays_check"},
		{"weekday 7", pgx.NamedArgs{"weekdays": "{1,7}"}, "shift_patterns_weekdays_check"},
		{"eight weekdays", pgx.NamedArgs{"weekdays": "{0,1,2,3,4,5,6,0}"}, "shift_patterns_weekdays_check"},
		{"start 24:00", pgx.NamedArgs{"start_time": "24:00"}, "shift_patterns_start_time_check"},
		{"end without the zero", pgx.NamedArgs{"end_time": "6:00"}, "shift_patterns_end_time_check"},
		{"empty name", pgx.NamedArgs{"name": ""}, "shift_patterns_name_check"},
		{"name of 61 characters", pgx.NamedArgs{"name": strings.Repeat("n", 61)}, "shift_patterns_name_check"},
		{"blank site", pgx.NamedArgs{"site": ""}, "shift_patterns_site_check"},
		{"code of 33 characters", pgx.NamedArgs{"code": strings.Repeat("A", 33)}, "shift_patterns_code_check"},
		{"breaks that are not an array", pgx.NamedArgs{"breaks": `"none"`}, "shift_patterns_breaks_check"},
	}
}

func expectRefusal(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name, sql string, row pgx.NamedArgs, code, constraint string) {
	t.Helper()
	_, err := pool.Exec(ctx, sql, row)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: the row was accepted, or failed some other way: %v", name, err)
	}
	if pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("%s: refused with %s %q, want %s %q", name, pgErr.Code, pgErr.ConstraintName, code, constraint)
	}
}

func TestChecksRefuseBadRowsWrittenBySQL(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertShiftSQL, shiftRow(nil)); err != nil {
		t.Fatalf("the baseline shift row must be accepted: %v", err)
	}
	if _, err := pool.Exec(ctx, insertPatternSQL, patternRow(nil)); err != nil {
		t.Fatalf("the baseline pattern row must be accepted: %v", err)
	}
	for _, c := range shiftChecks() {
		row := shiftRow(c.row)
		row["id"], row["code"] = "0194f3c2-7b1a-7c3e-8a5d-000000000002", firstNonEmpty(c.row, "code", "S2")
		expectRefusal(ctx, t, pool, "shift: "+c.name, insertShiftSQL, row, checkViolation, c.constraint)
	}
	for _, c := range patternChecks() {
		row := patternRow(c.row)
		row["code"] = firstNonEmpty(c.row, "code", "S2")
		expectRefusal(ctx, t, pool, "pattern: "+c.name, insertPatternSQL, row, checkViolation, c.constraint)
	}
}

// firstNonEmpty returns the string the case set for the key (even a blank one), else fallback.
func firstNonEmpty(overrides pgx.NamedArgs, key, fallback string) string {
	if v, ok := overrides[key].(string); ok {
		return v
	}
	return fallback
}

func TestKeysRefuseDuplicatesWrittenBySQL(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertShiftSQL, shiftRow(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, insertPatternSQL, patternRow(nil)); err != nil {
		t.Fatal(err)
	}
	expectRefusal(ctx, t, pool, "same id", insertShiftSQL, shiftRow(pgx.NamedArgs{"code": "S2"}), uniqueViolation, "scheduled_shifts_pkey")
	expectRefusal(ctx, t, pool, "same natural key", insertShiftSQL,
		shiftRow(pgx.NamedArgs{"id": "0194f3c2-7b1a-7c3e-8a5d-000000000002"}), uniqueViolation, "scheduled_shifts_natural_key")
	expectRefusal(ctx, t, pool, "same pattern key", insertPatternSQL, patternRow(nil), uniqueViolation, "shift_patterns_pkey")
	// A cancelled shift keeps its row, so it keeps its natural key.
	if _, err := pool.Exec(ctx, `UPDATE scheduled_shifts SET status = 'CANCELLED', cancel_reason = 'SITE_CLOSED', version = 2`); err != nil {
		t.Fatal(err)
	}
	expectRefusal(ctx, t, pool, "key of a cancelled shift", insertShiftSQL,
		shiftRow(pgx.NamedArgs{"id": "0194f3c2-7b1a-7c3e-8a5d-000000000003"}), uniqueViolation, "scheduled_shifts_natural_key")
	// The same code on another site or another date is another key.
	for _, other := range []pgx.NamedArgs{{"site": "WH2"}, {"shift_date": "2026-12-22", "start_at": "2026-12-22T08:00:00Z", "end_at": "2026-12-22T16:00:00Z"}} {
		other["id"] = "0194f3c2-7b1a-7c3e-8a5d-000000000004"
		if _, err := pool.Exec(ctx, insertShiftSQL, shiftRow(other)); err != nil {
			t.Fatalf("another key %v: %v", other, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM scheduled_shifts WHERE id = '0194f3c2-7b1a-7c3e-8a5d-000000000004'`); err != nil {
			t.Fatal(err)
		}
	}
}
