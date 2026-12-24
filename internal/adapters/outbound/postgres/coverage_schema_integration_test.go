//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const insertPlanSQL = `INSERT INTO labour_plan_requirements (site, shift_id, path_id, scheduled_shift_id, planned_heads, hours, shift_start, heads_source, version, received_at)
	VALUES (@site, @shift, @path, @scheduled, @heads, @hours, @start, @source, @version, now())`

const insertCoverageSQL = `INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, last_gap_announced, version, updated_at)
	VALUES (@shift, @path, @site, @required, @rversion, @published, @draft, @gap, false, @announced, @version, now())`

const insertClaimSQL = `INSERT INTO consumed_events (consumer, event_id) VALUES (@consumer, @event)`

func planRow(over pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{"site": "WH1", "shift": "AM", "path": "PICK", "scheduled": coverageShift, "heads": 3, "hours": 8.0, "start": "2026-12-22T06:00:00Z", "source": "request", "version": 1}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func coverageRow(over pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{"shift": coverageShift, "path": "PICK", "site": "WH1", "required": 3, "rversion": 1, "published": 1, "draft": 0, "gap": 2, "announced": nil, "version": 1}
	for k, v := range over {
		row[k] = v
	}
	return row
}

// Every CHECK of the three tables refuses a row written by raw SQL, with the constraint that says why, and the
// boundary values of each are accepted.
func TestCoverageChecksRefuseBadRowsWrittenBySQL(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	long := strings.Repeat("S", 65)
	plans := []badRow{
		{"empty site", pgx.NamedArgs{"site": ""}, "labour_plan_requirements_site_check"},
		{"site of 65 bytes", pgx.NamedArgs{"site": long}, "labour_plan_requirements_site_check"},
		{"empty shift id", pgx.NamedArgs{"shift": ""}, "labour_plan_requirements_shift_check"},
		{"shift id of 33 two-byte runes", pgx.NamedArgs{"shift": strings.Repeat("é", 33)}, "labour_plan_requirements_shift_check"},
		{"empty path", pgx.NamedArgs{"path": ""}, "labour_plan_requirements_path_check"},
		{"path of 65 bytes", pgx.NamedArgs{"path": long}, "labour_plan_requirements_path_check"},
		{"negative heads", pgx.NamedArgs{"heads": -1}, "labour_plan_requirements_heads_check"},
		{"zero hours", pgx.NamedArgs{"hours": 0.0}, "labour_plan_requirements_hours_check"},
		{"negative hours", pgx.NamedArgs{"hours": -0.5}, "labour_plan_requirements_hours_check"},
		{"unknown heads source", pgx.NamedArgs{"source": "guess"}, "labour_plan_requirements_source_check"},
		{"upper case heads source", pgx.NamedArgs{"source": "REQUEST"}, "labour_plan_requirements_source_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "labour_plan_requirements_version_check"},
	}
	covs := []badRow{
		{"empty site", pgx.NamedArgs{"site": ""}, "coverage_site_check"},
		{"site of 65 bytes", pgx.NamedArgs{"site": long}, "coverage_site_check"},
		{"empty path", pgx.NamedArgs{"path": ""}, "coverage_path_check"},
		{"path of 65 bytes", pgx.NamedArgs{"path": long}, "coverage_path_check"},
		{"negative required heads", pgx.NamedArgs{"required": -1, "gap": 0}, "coverage_required_check"},
		{"negative required version", pgx.NamedArgs{"rversion": -1}, "coverage_required_version_check"},
		{"required heads without a plan version", pgx.NamedArgs{"rversion": 0}, "coverage_required_version_check"},
		{"negative published heads", pgx.NamedArgs{"published": -1, "gap": 4}, "coverage_published_check"},
		{"negative draft heads", pgx.NamedArgs{"draft": -1}, "coverage_draft_check"},
		{"a gap above the shortfall", pgx.NamedArgs{"gap": 3}, "coverage_gap_check"},
		{"a gap below the shortfall", pgx.NamedArgs{"gap": 1}, "coverage_gap_check"},
		{"a gap when over-covered", pgx.NamedArgs{"published": 5, "gap": 1}, "coverage_gap_check"},
		{"a negative last announced gap", pgx.NamedArgs{"announced": -1}, "coverage_announced_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "coverage_version_check"},
	}
	claims := []badRow{
		{"empty consumer", pgx.NamedArgs{"consumer": ""}, "consumed_events_consumer_check"},
		{"consumer of 65 bytes", pgx.NamedArgs{"consumer": long}, "consumed_events_consumer_check"},
		{"empty event id", pgx.NamedArgs{"event": ""}, "consumed_events_event_check"},
		{"event id of 257 bytes", pgx.NamedArgs{"event": strings.Repeat("e", 257)}, "consumed_events_event_check"},
	}
	for _, c := range plans {
		expectRefusal(ctx, t, pool, "plan: "+c.name, insertPlanSQL, planRow(c.row), checkViolation, c.constraint)
	}
	for _, c := range covs {
		expectRefusal(ctx, t, pool, "coverage: "+c.name, insertCoverageSQL, coverageRow(c.row), checkViolation, c.constraint)
	}
	for _, c := range claims {
		row := pgx.NamedArgs{"consumer": "labour-plan", "event": "e-1"}
		for k, v := range c.row {
			row[k] = v
		}
		expectRefusal(ctx, t, pool, "claim: "+c.name, insertClaimSQL, row, checkViolation, c.constraint)
	}
	for name, over := range map[string]pgx.NamedArgs{
		"site and path of 64 bytes": {"site": strings.Repeat("S", 64), "path": strings.Repeat("P", 64)},
		"zero heads":                {"shift": "Z0", "heads": 0},
		"a tiny number of hours":    {"shift": "Z1", "hours": 0.001},
		"a forecast":                {"shift": "Z2", "source": "forecast"},
		"a legacy plan":             {"shift": "Z3", "scheduled": nil, "start": nil},
	} {
		if _, err := pool.Exec(ctx, insertPlanSQL, planRow(over)); err != nil {
			t.Fatalf("plan %s must be accepted: %v", name, err)
		}
	}
	for name, over := range map[string]pgx.NamedArgs{
		"nothing required, nobody on it":       {"path": "A0", "required": 0, "rversion": 0, "published": 0, "gap": 0},
		"over-covered, no gap":                 {"path": "A1", "published": 5, "gap": 0},
		"a gap announced and since closed":     {"path": "A2", "gap": 2, "announced": 0},
		"an announced gap above the shortfall": {"path": "A3", "announced": 99},
	} {
		if _, err := pool.Exec(ctx, insertCoverageSQL, coverageRow(over)); err != nil {
			t.Fatalf("coverage %s must be accepted: %v", name, err)
		}
	}
}

// Every text key is byte-ordered whatever the collation of the database: the declaration is pinned on each column the
// listings sort by or compare on.
func TestTheKeysOfTheCoverageTablesAreCollatedByByte(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	for _, c := range []struct{ table, column string }{
		{"labour_plan_requirements", "site"}, {"labour_plan_requirements", "shift_id"}, {"labour_plan_requirements", "path_id"},
		{"coverage", "path_id"}, {"coverage", "site"}, {"consumed_events", "consumer"}, {"consumed_events", "event_id"},
	} {
		var got *string
		if err := conn.QueryRow(ctx, `SELECT collation_name FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, c.table, c.column).Scan(&got); err != nil || got == nil || *got != "C" {
			t.Fatalf("%s.%s collation = %v, %v; want C", c.table, c.column, got, err)
		}
	}
}
