//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const insertRulesSQL = `INSERT INTO work_rule_policies (site, max_shift_minutes, min_rest_minutes, max_weekly_minutes, max_consecutive_days,
		publish_notice_days, version, defined_at, updated_at)
	VALUES (@site, @shift, @rest, @weekly, @days, @notice, @version, @defined::timestamptz, @updated::timestamptz)`

func rulesRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"site": "WH1", "shift": 600, "rest": 660, "weekly": 2880, "days": 6, "notice": 14, "version": 1,
		"defined": "2026-12-01T12:00:00Z", "updated": "2026-12-01T12:00:00Z",
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

// Migration 0005 on its own: one step down removes the work rule table and leaves the earlier tables and
// their rows alone, and one step up brings it back with its key.
func TestMigration0005StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	conn, ctx := connect(t, dsn)
	if _, err := conn.Exec(ctx, insertRulesSQL, rulesRow(nil)); err != nil {
		t.Fatal(err)
	}
	// changed because: migrations 0006 and 0007 are applied on top of 0005, so the test first goes down to version 5.
	if err := m.Migrate(5); err != nil {
		t.Fatalf("down to 5: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("one step down: %v", err)
	}
	if tableExists(ctx, t, conn, "work_rule_policies") {
		t.Fatal("work_rule_policies survived its down migration")
	}
	for _, table := range []string{"shift_patterns", "scheduled_shifts", "idempotency_keys", "outbox_events", "work_profiles", "work_profile_qualifications"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0005", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	var def string
	if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'work_rule_policies_pkey'`).Scan(&def); err != nil || !strings.HasSuffix(def, "(site)") {
		t.Fatalf("primary key = %q, %v", def, err)
	}
	var rows int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM work_rule_policies`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows after the table was recreated, %v", rows, err)
	}
}

// The declared collation of the site is pinned: the test image is alpine, whose libc sorts bytes whatever the
// declaration says, so a green contract run proves nothing about it.
func TestTheSiteOfTheWorkRuleTableIsCollatedByByteAndTheInstantsAreTimestamptz(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	var got *string
	if err := conn.QueryRow(ctx, `SELECT collation_name FROM information_schema.columns WHERE table_name = 'work_rule_policies' AND column_name = 'site'`).Scan(&got); err != nil || got == nil || *got != "C" {
		t.Fatalf("work_rule_policies.site collation = %v, %v; want C", got, err)
	}
	for _, c := range []struct{ column, dataType string }{
		{"defined_at", "timestamp with time zone"}, {"updated_at", "timestamp with time zone"}, {"version", "bigint"},
		{"max_shift_minutes", "integer"}, {"min_rest_minutes", "integer"}, {"max_weekly_minutes", "integer"},
		{"max_consecutive_days", "integer"}, {"publish_notice_days", "integer"},
	} {
		var dt string
		if err := conn.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_name = 'work_rule_policies' AND column_name = $1`, c.column).Scan(&dt); err != nil || dt != c.dataType {
			t.Fatalf("work_rule_policies.%s is %q, %v; want %s", c.column, dt, err, c.dataType)
		}
	}
}

func rulesChecks() []badRow {
	return []badRow{
		{"empty site", pgx.NamedArgs{"site": ""}, "work_rule_policies_site_check"},
		{"site of 65 bytes", pgx.NamedArgs{"site": strings.Repeat("S", 65)}, "work_rule_policies_site_check"},
		{"site of 33 two-byte runes", pgx.NamedArgs{"site": strings.Repeat("é", 33)}, "work_rule_policies_site_check"},
		{"shift of 59", pgx.NamedArgs{"shift": 59, "weekly": 2880}, "work_rule_policies_max_shift_check"},
		{"shift of 961", pgx.NamedArgs{"shift": 961}, "work_rule_policies_max_shift_check"},
		{"rest of -1", pgx.NamedArgs{"rest": -1}, "work_rule_policies_min_rest_check"},
		{"rest of 2881", pgx.NamedArgs{"rest": 2881}, "work_rule_policies_min_rest_check"},
		{"weekly of 59", pgx.NamedArgs{"weekly": 59, "shift": 60}, "work_rule_policies_max_weekly_check"},
		{"weekly of 10081", pgx.NamedArgs{"weekly": 10081}, "work_rule_policies_max_weekly_check"},
		{"days of 0", pgx.NamedArgs{"days": 0}, "work_rule_policies_max_consecutive_check"},
		{"days of 32", pgx.NamedArgs{"days": 32}, "work_rule_policies_max_consecutive_check"},
		{"notice of -1", pgx.NamedArgs{"notice": -1}, "work_rule_policies_publish_notice_check"},
		{"notice of 61", pgx.NamedArgs{"notice": 61}, "work_rule_policies_publish_notice_check"},
		{"weekly below the shift", pgx.NamedArgs{"shift": 600, "weekly": 599}, "work_rule_policies_weekly_holds_shift_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "work_rule_policies_version_check"},
		{"updated before defined", pgx.NamedArgs{"updated": "2026-12-01T11:59:59Z"}, "work_rule_policies_instants_check"},
	}
}

// Every CHECK of the table refuses a row written by raw SQL, with the constraint that says why, and the
// boundary values of each are accepted.
func TestWorkRuleChecksRefuseBadRowsWrittenBySQL(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertRulesSQL, rulesRow(nil)); err != nil {
		t.Fatalf("the baseline row must be accepted: %v", err)
	}
	for _, c := range rulesChecks() {
		row := rulesRow(c.row)
		if _, ok := c.row["site"]; !ok {
			row["site"] = "WH2"
		}
		expectRefusal(ctx, t, pool, c.name, insertRulesSQL, row, checkViolation, c.constraint)
	}
	expectRefusal(ctx, t, pool, "same site", insertRulesSQL, rulesRow(nil), uniqueViolation, "work_rule_policies_pkey")
	accepted := map[string]pgx.NamedArgs{
		"the lowest of every value":   {"site": "L", "shift": 60, "rest": 0, "weekly": 60, "days": 1, "notice": 0},
		"the highest of every value":  {"site": "H", "shift": 960, "rest": 2880, "weekly": 10080, "days": 31, "notice": 60},
		"weekly equal to the shift":   {"site": "E", "shift": 600, "weekly": 600},
		"updated at the very instant": {"site": "I", "updated": "2026-12-01T12:00:00Z"},
		"site of 64 bytes":            {"site": strings.Repeat("S", 64)},
		"site of 32 two-byte runes":   {"site": strings.Repeat("é", 32)},
		"a site that differs in case": {"site": "wh1"},
	}
	for name, row := range accepted {
		if _, err := pool.Exec(ctx, insertRulesSQL, rulesRow(row)); err != nil {
			t.Fatalf("%s must be accepted: %v", name, err)
		}
	}
}

// A row the CHECK constraints let through but the aggregate refuses is ErrInvalidSnapshot naming the site, on
// every read path, and never a panic.
func TestAWorkRulePolicyThatBreaksAnInvariantTheChecksDoNotCoverIsAnInvalidSnapshot(t *testing.T) {
	for _, c := range []struct{ name, set, key string }{
		{"a site with a control character", `UPDATE work_rule_policies SET site = E'W\tH1'`, "W\tH1"},
		{"a site with surrounding blanks", `UPDATE work_rule_policies SET site = ' WH1'`, " WH1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			pool := pgtest.NewPool(t)
			if _, err := pool.Exec(ctx, insertRulesSQL, rulesRow(nil)); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, c.set); err != nil {
				t.Fatal(err)
			}
			_, err := postgres.NewRulePolicyRepo(pool).List(ctx, repository.RulePolicyFilter{Limit: 10})
			if !errors.Is(err, rules.ErrInvalidSnapshot) || !strings.Contains(err.Error(), c.key) {
				t.Fatalf("List = %v, want ErrInvalidSnapshot naming the site", err)
			}
		})
	}
}

// A site no row can hold is a miss, not a database error.
func TestASiteNoRowCanHoldIsAMissForTheWorkRules(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewRulePolicyRepo(pgtest.NewPool(t))
	for name, site := range map[string]shared.SiteCode{
		"a NUL byte": "a\x00b", "invalid UTF-8": "a\xffb", "empty": "", "a control character": "a\tb",
	} {
		if _, err := repo.Get(ctx, site); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%s: Get = %v, want ErrNotFound", name, err)
		}
		if _, err := repo.GetForUpdate(ctx, site); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%s: GetForUpdate = %v, want ErrNotFound", name, err)
		}
	}
}

// rulesWired is the rules use cases over the Postgres adapters, with the real outbox writer.
type rulesWired struct {
	pool *pgxpool.Pool
	sink *recordingSink
	svc  *usecases.RulesService
}

func newRulesWired(t *testing.T) *rulesWired {
	t.Helper()
	pool := pgtest.NewPool(t)
	sink := newRecordingSink(t, pool)
	return &rulesWired{pool: pool, sink: sink, svc: usecases.NewRulesService(usecases.RulesDeps{
		Rules: postgres.NewRulePolicyRepo(pool), UoW: watched(t, pool), Clock: memory.NewFixedClock(now), Events: sink,
	})}
}

func ruleCmd(site string, shift int) usecases.SetWorkRulesCmd {
	return usecases.SetWorkRulesCmd{Site: site, MaxShiftMinutes: shift, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}
}

// waitForLockWaiter polls pg_stat_activity until a backend is waiting on a lock behind a query of the
// pattern, and returns false when ended is signalled first. It consumes the one value of ended, so a caller that
// gets false must not receive from the same channel again: it fails by assertion at once. It is the observable the
// tests wait on: no fixed pause stands for "the second unit has reached the lock".
func waitForLockWaiter(ctx context.Context, t *testing.T, pool *pgxpool.Pool, pattern string, ended <-chan error) bool {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE $1`, pattern).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return true
		}
		select {
		case <-ended:
			return false
		case <-ctx.Done():
			t.Fatal("neither a waiter on the row lock nor the end of the second unit was seen")
		case <-tick.C:
		}
	}
}

// GetForUpdate takes the row lock of the site: a second unit of work that asks for the same site waits until
// the first ends (seen as a backend waiting on a lock, not guessed from a pause), one that asks for another
// site does not wait, and a plain read does not wait either. A missing lock fails fast: the second unit
// returns while the first still holds the row.
func TestGetForUpdateBlocksAWriterOfTheSameSiteUntilTheUnitEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	w := newRulesWired(t)
	for _, s := range []string{"WH1", "WH2"} {
		if _, _, err := w.svc.SetWorkRules(ctx, ruleCmd(s, 600)); err != nil {
			t.Fatal(err)
		}
	}
	repo := postgres.NewRulePolicyRepo(w.pool)
	uow := postgres.NewUnitOfWork(w.pool)
	holding, release := make(chan struct{}), make(chan struct{})
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	var releaseOnce sync.Once
	// Every exit lets the first unit end: the pool cannot close while it holds a connection.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	go func() {
		firstDone <- uow.Do(ctx, func(ctx context.Context) error {
			if _, err := repo.GetForUpdate(ctx, "WH1"); err != nil {
				return err
			}
			close(holding)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	}()
	select {
	case <-holding:
	case err := <-firstDone:
		t.Fatalf("the first unit ended before it held the lock: %v", err)
	}
	go func() {
		secondDone <- uow.Do(ctx, func(ctx context.Context) error { _, err := repo.GetForUpdate(ctx, "WH1"); return err })
	}()
	secondEnded := make(chan error, 1)
	go func() { secondEnded <- <-secondDone; close(secondEnded) }()
	if !waitForLockWaiter(ctx, t, w.pool, "%FOR UPDATE%", secondEnded) {
		t.Fatal("the second GetForUpdate of the same site returned while the first unit held the lock: the row is not locked")
	}
	if err := uow.Do(ctx, func(ctx context.Context) error { _, err := repo.GetForUpdate(ctx, "WH2"); return err }); err != nil {
		t.Fatalf("another site must not wait: %v", err)
	}
	if _, err := repo.Get(ctx, "WH1"); err != nil {
		t.Fatalf("Get while the row is locked: %v", err)
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-firstDone; err != nil {
		t.Fatalf("first unit: %v", err)
	}
	if err := <-secondEnded; err != nil {
		t.Fatalf("second unit: %v", err)
	}
}

// The keyset compares and orders by bytes by itself: the query names the "C" collation again, so the page boundary is
// a byte comparison even if the column were declared with a collation of its own (ICU root, which
// sorts a1, A1, aa, b1, B2). The column is changed here to prove the query does not lean on it.
func TestTheListOrdersByBytesWhateverTheCollationOfTheColumn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, `ALTER TABLE work_rule_policies ALTER COLUMN site TYPE TEXT COLLATE "und-x-icu"`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"b1", "A1", "aa", "B2", "a1"} {
		if _, err := pool.Exec(ctx, insertRulesSQL, rulesRow(pgx.NamedArgs{"site": s})); err != nil {
			t.Fatal(err)
		}
	}
	repo := postgres.NewRulePolicyRepo(pool)
	var got []string
	var after shared.SiteCode
	for range 6 {
		page, err := repo.List(ctx, repository.RulePolicyFilter{After: after, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, p := range page {
			got = append(got, p.Site().String())
		}
		after = page[len(page)-1].Site()
	}
	if want := []string{"A1", "B2", "a1", "aa", "b1"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("paged %v, want the byte order %v", got, want)
	}
}

// A first insert of a site that exists is ErrPolicyExists and leaves the transaction usable: the use case then reads
// the winner's row again in the same unit (the REST edge's idempotency unit owns the transaction), which a unique
// violation would have aborted.
func TestALostFirstInsertLeavesTheTransactionUsable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	w := newRulesWired(t)
	if _, _, err := w.svc.SetWorkRules(ctx, ruleCmd("WH1", 600)); err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewRulePolicyRepo(w.pool)
	site, err := shared.NewSiteCode("WH1")
	if err != nil {
		t.Fatal(err)
	}
	other, err := rules.Define(site, rules.Rules{MaxShiftMinutes: 480, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.NewUnitOfWork(w.pool).Do(ctx, func(ctx context.Context) error {
		if err := repo.Save(ctx, other, 0); !errors.Is(err, rules.ErrPolicyExists) {
			return fmt.Errorf("a second insert of the site: %v, want ErrPolicyExists", err)
		}
		got, err := repo.GetForUpdate(ctx, "WH1")
		if err != nil {
			return fmt.Errorf("a read in the same transaction after the lost insert: %w", err)
		}
		if got.MaxShiftMinutes() != 600 {
			return fmt.Errorf("the lost insert overwrote the winner's row: %d", got.MaxShiftMinutes())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Two requests that define the same site for the first time: no row exists to lock, so the primary key
// orders them. Exactly one creates it; every other runs after it as a change over the winner's row (a request is
// a full replacement), so none is refused and none is a database error: the values differ, so every request is
// effective, the version equals the number of writers and each version has its event.
func TestConcurrentFirstDefinitionsOfOneSiteAreOneCreationAndTheRestChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for round := range 5 {
		w := newRulesWired(t)
		const writers = 6
		errs, created := make([]error, writers), make([]bool, writers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, created[i], errs[i] = w.svc.SetWorkRules(ctx, ruleCmd("WH1", 60+i))
			}()
		}
		close(start)
		wg.Wait()
		winners := 0
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d writer %d: %v, want a creation or a change", round, i, err)
			}
			if created[i] {
				winners++
			}
		}
		got, err := postgres.NewRulePolicyRepo(w.pool).Get(ctx, "WH1")
		if err != nil {
			t.Fatal(err)
		}
		evs := w.sink.names(t)
		if winners != 1 || pgtest.Count(t, w.pool, "work_rule_policies") != 1 || int(got.Version()) != writers || len(evs) != writers {
			t.Fatalf("round %d: %d creations, %d rows, version %v, %d events; want 1, 1, %d, %d", round, winners,
				pgtest.Count(t, w.pool, "work_rule_policies"), got.Version(), len(evs), writers, writers)
		}
	}
}

// Writers that change a site that exists are serialised by the row lock: none is refused, the versions run
// without a gap and every one has its event.
func TestConcurrentChangesOfOneSiteAreSerialisedByTheRowLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	w := newRulesWired(t)
	if _, _, err := w.svc.SetWorkRules(ctx, ruleCmd("WH1", 600)); err != nil {
		t.Fatal(err)
	}
	const writers = 8
	errs := make([]error, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, errs[i] = w.svc.SetWorkRules(ctx, ruleCmd("WH1", 100+i))
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	got, err := postgres.NewRulePolicyRepo(w.pool).Get(ctx, "WH1")
	if err != nil || got.Version() != writers+1 {
		t.Fatalf("final policy = %+v, %v; want version %d", got, err, writers+1)
	}
	var versions []string
	for _, e := range w.sink.events(t) {
		versions = append(versions, fmt.Sprint(e.Version))
	}
	if want := "1 2 3 4 5 6 7 8 9"; strings.Join(versions, " ") != want {
		t.Fatalf("event versions = %v, want %s: the outbox order is the order of the commits", versions, want)
	}
}

// The policy and its event commit together or not at all: a unit of work that sets the rules and then fails
// leaves no row and no outbox row, and a refused command (no change) adds no event.
func TestAPolicyAndItsEventCommitTogetherOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	w := newRulesWired(t)
	boom := errors.New("boom")
	uow := postgres.NewUnitOfWork(w.pool)
	err := uow.Do(ctx, func(ctx context.Context) error {
		if _, _, err := w.svc.SetWorkRules(ctx, ruleCmd("WH1", 600)); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || pgtest.Count(t, w.pool, "work_rule_policies") != 0 || len(w.sink.names(t)) != 0 {
		t.Fatalf("a rolled-back unit left %d rows and %d events (%v)", pgtest.Count(t, w.pool, "work_rule_policies"), len(w.sink.names(t)), err)
	}
	if _, created, err := w.svc.SetWorkRules(ctx, ruleCmd("WH1", 600)); err != nil || !created {
		t.Fatalf("define: %v created=%v", err, created)
	}
	if _, _, err := w.svc.SetWorkRules(ctx, ruleCmd("WH1", 600)); !errors.Is(err, rules.ErrNoChange) {
		t.Fatalf("no change: %v", err)
	}
	if names := w.sink.names(t); len(names) != 1 || names[0] != "WorkRulePolicyChanged" {
		t.Fatalf("events = %v, want one WorkRulePolicyChanged", names)
	}
}

const insertRegularSQL = `INSERT INTO work_rule_policies (site, max_shift_minutes, min_rest_minutes, max_weekly_minutes, max_consecutive_days,
		publish_notice_days, regular_shift_minutes, version, defined_at, updated_at)
	VALUES (@site, @shift, @rest, @weekly, @days, @notice, @regular, @version, @defined::timestamptz, @updated::timestamptz)`

// The CHECK of the optional regular shift mirrors the domain: NULL, or from 60 up to the longest shift of the same row.
func TestTheRegularShiftColumnRefusesWhatTheDomainRefuses(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	row := func(site string, shift int, regular any) pgx.NamedArgs {
		r := rulesRow(pgx.NamedArgs{"site": site, "shift": shift})
		r["regular"] = regular
		return r
	}
	for name, r := range map[string]pgx.NamedArgs{"below an hour": row("A", 600, 59), "zero is stored as null, never 0": row("B", 600, 0), "above the longest shift": row("C", 600, 601), "negative": row("D", 600, -60)} {
		expectRefusal(ctx, t, pool, name, insertRegularSQL, r, checkViolation, "work_rule_policies_regular_shift_check")
	}
	for name, r := range map[string]pgx.NamedArgs{"none": row("E", 600, nil), "an hour": row("F", 600, 60), "equal to the longest shift": row("G", 600, 600), "the calendar ceiling": row("H", 960, 960)} {
		if _, err := pool.Exec(ctx, insertRegularSQL, r); err != nil {
			t.Fatalf("%s must be accepted: %v", name, err)
		}
	}
}

// Migration 0012 on its own: a row written before it keeps NULL (no regular shift), one step down removes the column and keeps the
// row, and one step up brings the column back as NULL.
func TestMigration0012AddsAndRemovesTheRegularShiftWithoutTouchingTheRows(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	conn, ctx := connect(t, dsn)
	if _, err := conn.Exec(ctx, insertRegularSQL, func() pgx.NamedArgs { r := rulesRow(nil); r["regular"] = 480; return r }()); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(11); err != nil {
		t.Fatalf("down to 11: %v", err)
	}
	var shift int
	if err := conn.QueryRow(ctx, `SELECT max_shift_minutes FROM work_rule_policies WHERE site = 'WH1'`).Scan(&shift); err != nil || shift != 600 {
		t.Fatalf("the row after the down step: %d, %v", shift, err)
	}
	var cols int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'work_rule_policies' AND column_name = 'regular_shift_minutes'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("the column survived its down migration: %d, %v", cols, err)
	}
	if err := m.Migrate(12); err != nil {
		t.Fatalf("up to 12: %v", err)
	}
	var regular *int
	if err := conn.QueryRow(ctx, `SELECT regular_shift_minutes FROM work_rule_policies WHERE site = 'WH1'`).Scan(&regular); err != nil || regular != nil {
		t.Fatalf("a row from before the column reads %v, %v: want NULL", regular, err)
	}
}
