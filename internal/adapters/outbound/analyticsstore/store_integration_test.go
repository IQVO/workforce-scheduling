//go:build integration

package analyticsstore_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const shiftA = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000001")

var day = shared.LocalDate{Year: 2027, Month: 1, Day: 4}

func ev(id string) repository.KPIEvent {
	return repository.KPIEvent{ID: id, Type: "com.warehouse.wms.workforce-scheduling.test.Event", Time: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
}

// The analytical migrations go up, down and up again, and the down removes exactly what the up made.
func TestTheAnalyticalMigrationsGoUpDownAndUp(t *testing.T) {
	db := newAnalyticalDB(t)
	ctx := context.Background()
	count := func() int {
		var n int
		if err := db.writer.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name LIKE 'kpi\_%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// eight tables of the projection and the one that records the migrations
	if got := count(); got != 9 {
		t.Fatalf("the up migration made %d kpi_ tables, want 9", got)
	}
	m, err := analyticsstore.Migrator(db.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Down(); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after the down migration %d kpi_ tables remain, want only the record of the migrations", got)
	}
	if err := m.Up(); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 9 {
		t.Fatalf("after up again %d tables, want 9", got)
	}
}

// The reader's pool refuses every write, even one the database role would allow.
func TestTheReaderPoolRefusesAWrite(t *testing.T) {
	db := newAnalyticalDB(t)
	_, err := db.reader.Exec(context.Background(), `INSERT INTO kpi_consumed_events (event_id, event_type, event_time) VALUES ('x', 'y', now())`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
		t.Fatalf("a write through the read-only pool = %v, want SQLSTATE 25006 (read-only transaction)", err)
	}
}

// Whatever the projection is told about an associate, no table holds the id: every column of every row of every table is
// read as text and none holds it (the property that makes "a report exposes an associate" impossible, not just untested).
func TestNoTableHoldsAnAssociateId(t *testing.T) {
	db := newAnalyticalDB(t)
	p := analyticsstore.NewProjection(db.writer)
	ctx := context.Background()
	secrets := []shared.AssociateId{"EMP-4711-ZORAN", "EMP-4712-AMARA"}
	late := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	mustApply := func(id string, f kpi.Fact) {
		t.Helper()
		if _, err := p.Apply(ctx, ev(id), f); err != nil {
			t.Fatal(err)
		}
	}
	mustApply("s", kpi.ShiftFact{Shift: shiftA, Site: "WH1", Date: day, Code: "S1", Version: 1})
	for i, a := range secrets {
		mustApply(fmt.Sprintf("a%d", i), kpi.AssignmentFact{Site: "WH1", Shift: shiftA, Associate: a, Present: true, Late: true, Start: late, End: late.Add(8 * time.Hour), Version: 2})
		mustApply(fmt.Sprintf("m%d", i), kpi.MissFact{Site: "WH1", Shift: shiftA, Associate: a, Outcome: kpi.OutcomeNoShow, Version: 3})
	}
	seen := 0
	for _, table := range tablesOf(t, db.writer) {
		for _, line := range dumpOf(t, db.writer, table) {
			seen++
			for _, a := range secrets {
				if strings.Contains(line, a.String()) {
					t.Errorf("table %s holds an associate id: %s", table, line)
				}
			}
		}
	}
	if seen < 6 {
		t.Fatalf("the sensor read %d rows: it is not looking at the data", seen)
	}
}

// tablesOf lists the tables of the database.
func tablesOf(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	return tables
}

// dumpOf reads every row of a table as the text of the whole row, every column in it.
func dumpOf(t *testing.T, pool *pgxpool.Pool, table string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), fmt.Sprintf(`SELECT t::text FROM %s t`, table))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return lines
}

// The tables hold their own rules beside the domain's: a row the domain would never build is refused by a CHECK.
func TestTheTablesRefuseWhatTheDomainWouldNeverBuild(t *testing.T) {
	db := newAnalyticalDB(t)
	// a row the domain would never build, to reach the CHECK of the table through the writer's own statement path
	_, err := db.writer.Exec(context.Background(), `INSERT INTO kpi_coverage (scheduled_shift_id, path_id, site, required_heads, published_heads, version) VALUES ('a', 'b', 'c', -1, 0, 1)`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("a negative head count = %v, want a check violation", err)
	}
}

// Eight consumers of one event id: exactly one applies it, none fails.
func TestOneEventIdIsAppliedOnceWhoeverRacesForIt(t *testing.T) {
	db := newAnalyticalDB(t)
	p := analyticsstore.NewProjection(db.writer)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var mu sync.Mutex
	applied := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, err := p.Apply(context.Background(), ev("one"), kpi.ShiftFact{Shift: shiftA, Site: "WH1", Date: day, Code: "S1", Version: 1})
			if err != nil {
				t.Error(err)
			}
			if ok {
				mu.Lock()
				applied++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if applied != 1 {
		t.Fatalf("%d of 8 racers applied the same event id, want exactly 1", applied)
	}
}

// Versions of one shift applied at once, each under its own id, end at the highest whatever the interleaving.
func TestTheHighestVersionWinsWhateverTheInterleaving(t *testing.T) {
	db := newAnalyticalDB(t)
	p := analyticsstore.NewProjection(db.writer)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for v := int64(1); v <= 12; v++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f := kpi.ShiftFact{Shift: shiftA, Site: "WH1", Date: day.AddDays(int(v)), Code: "S1", Cancelled: v%2 == 0, Version: v}
			if _, err := p.Apply(context.Background(), ev(fmt.Sprintf("v%d", v)), f); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	var version int64
	var date time.Time
	var cancelled bool
	if err := db.writer.QueryRow(context.Background(), `SELECT version, shift_date, cancelled FROM kpi_shifts WHERE scheduled_shift_id = $1`, shiftA.String()).Scan(&version, &date, &cancelled); err != nil {
		t.Fatal(err)
	}
	if version != 12 || date.Day() != day.AddDays(12).Day || !cancelled {
		t.Fatalf("the shift ended at version %d on %s cancelled=%v, want the state of version 12", version, date.Format("2006-01-02"), cancelled)
	}
}
