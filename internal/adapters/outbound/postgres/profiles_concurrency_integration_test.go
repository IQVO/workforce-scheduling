//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// profileWired is the profile use cases over the Postgres adapters, with the real outbox writer.
type profileWired struct {
	pool *pgxpool.Pool
	sink *recordingSink
	svc  *usecases.ProfileService
}

func newProfileWired(t *testing.T) *profileWired {
	t.Helper()
	pool := pgtest.NewPool(t)
	sink := newRecordingSink(t, pool)
	return &profileWired{pool: pool, sink: sink, svc: usecases.NewProfileService(usecases.ProfileDeps{
		Profiles: postgres.NewProfileRepo(pool), UoW: watched(t, pool), Clock: memory.NewFixedClock(now), Events: sink,
	})}
}

func (w *profileWired) register(t *testing.T, id string) {
	t.Helper()
	_, err := w.svc.RegisterProfile(context.Background(), usecases.RegisterProfileCmd{
		AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func allowedProfileRefusal(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return false
	}
	return err == nil || errors.Is(err, profile.ErrConcurrentUpdate) || errors.Is(err, profile.ErrProfileExists)
}

// Two requests that register the same associate for the first time: the profile row does not exist yet, so
// no row lock orders them and the primary key does. Exactly one registers; the other is
// ErrProfileExists (never a database error), and exactly one profile and no event of the loser exists.
func TestTwoConcurrentFirstRegistrationsOfOneAssociateAreOneProfile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for round := range 5 {
		w := newProfileWired(t)
		const writers = 6
		errs := make([]error, writers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = w.svc.RegisterProfile(ctx, usecases.RegisterProfileCmd{
					AssociateId: "A-1", ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: fmt.Sprintf("WH%d", i), Employment: "EMPLOYEE", ContractedWeeklyMinutes: 60 * i},
				})
			}()
		}
		close(start)
		wg.Wait()
		winners := 0
		for i, err := range errs {
			switch {
			case err == nil:
				winners++
			case !errors.Is(err, profile.ErrProfileExists) || !allowedProfileRefusal(err):
				t.Fatalf("round %d writer %d: %v, want nil or ErrProfileExists", round, i, err)
			}
		}
		if winners != 1 || pgtest.Count(t, w.pool, "work_profiles") != 1 {
			t.Fatalf("round %d: %d winners and %d rows, want exactly one of each", round, winners, pgtest.Count(t, w.pool, "work_profiles"))
		}
	}
}

// Writers that all loaded the same version race to save over it, without the row lock: in each round
// exactly one wins, the others are ErrConcurrentUpdate and leave no qualification row behind, and the
// version of the row is the number of winning rounds plus one.
func TestLostUpdatesAreRefusedAndExactlyOneWriterWinsPerVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := pgtest.NewPool(t)
	repo := postgres.NewProfileRepo(pool)
	p0, err := profile.Register(now, "A-1", profile.Contract{HomeSite: "WH1", Employment: profile.Employee, WeeklyMinutes: 2400})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, p0, 0); err != nil {
		t.Fatal(err)
	}
	const rounds = 6
	for round := range rounds {
		raceOverOneVersion(ctx, t, pool, round, 8)
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_profile_qualifications`).Scan(&n); err != nil || n != round+1 {
			t.Fatalf("round %d: %d qualification rows, %v; want %d (a loser must leave none)", round, n, err, round+1)
		}
	}
	got, err := repo.Get(ctx, "A-1")
	if err != nil || got.Version() != rounds+1 || len(got.Qualifications()) != rounds {
		t.Fatalf("final profile: version %v with %d qualifications, %v; want version %d with %d", got.Version(), len(got.Qualifications()), err, rounds+1, rounds)
	}
}

// raceOverOneVersion loads the profile once per writer, has every writer grant its own qualification and
// save over the loaded version at the same moment, and fails unless exactly one of them wins.
func raceOverOneVersion(ctx context.Context, t *testing.T, pool *pgxpool.Pool, round, writers int) {
	t.Helper()
	repo, uow := postgres.NewProfileRepo(pool), watched(t, pool)
	today := shared.LocalDate{Year: 2026, Month: 12, Day: 20}
	loaded := make([]*profile.WorkProfile, writers)
	for i := range writers {
		var err error
		if loaded[i], err = repo.Get(ctx, "A-1"); err != nil {
			t.Fatal(err)
		}
		name := shared.QualificationName(fmt.Sprintf("r%d-w%d", round, i))
		if err := loaded[i].GrantQualification(now, today, profile.Qualification{Name: name, ValidFrom: today}); err != nil {
			t.Fatal(err)
		}
	}
	expected := int64(loaded[0].Version()) - 1 // the grant above moved the copy by one
	errs := make([]error, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = uow.Do(ctx, func(ctx context.Context) error { return repo.Save(ctx, loaded[i], expected) })
		}()
	}
	close(start)
	wg.Wait()
	wins := 0
	for i, err := range errs {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, profile.ErrConcurrentUpdate) || !allowedProfileRefusal(err):
			t.Fatalf("round %d writer %d: %v, want nil or ErrConcurrentUpdate", round, i, err)
		}
	}
	if wins != 1 {
		t.Fatalf("round %d: %d writers won over version %d, want exactly one", round, wins, expected)
	}
}

// GetForUpdate takes the row lock of the profile: a second unit of work that asks for the same profile
// waits until the first ends, and one that asks for another profile does not wait.
func TestGetForUpdateBlocksAWriterOfTheSameProfileUntilTheUnitEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	w := newProfileWired(t)
	w.register(t, "A-1")
	w.register(t, "A-2")
	repo := postgres.NewProfileRepo(w.pool)
	uow := postgres.NewUnitOfWork(w.pool)
	holding, release, secondDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	firstDone := make(chan error, 1)
	var releaseOnce sync.Once
	// A failed assertion must still let the first unit end: the pool cannot close while it holds a connection.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	go func() {
		firstDone <- uow.Do(ctx, func(ctx context.Context) error {
			if _, err := repo.GetForUpdate(ctx, "A-1"); err != nil {
				return err
			}
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	go func() {
		secondDone <- uow.Do(ctx, func(ctx context.Context) error { _, err := repo.GetForUpdate(ctx, "A-1"); return err })
	}()
	other := uow.Do(ctx, func(ctx context.Context) error { _, err := repo.GetForUpdate(ctx, "A-2"); return err })
	if other != nil {
		t.Fatalf("another profile must not wait: %v", other)
	}
	select {
	case err := <-secondDone:
		t.Fatalf("the second GetForUpdate of the same profile returned (%v) while the first unit held the lock", err)
	case <-time.After(700 * time.Millisecond):
	}
	// A plain read does not wait on the lock.
	if _, err := repo.Get(ctx, "A-1"); err != nil {
		t.Fatalf("Get while the row is locked: %v", err)
	}
	releaseOnce.Do(func() { close(release) })
	for name, ch := range map[string]chan error{"first": firstDone, "second": secondDone} {
		if err := <-ch; err != nil {
			t.Fatalf("%s unit: %v", name, err)
		}
	}
}

// qualificationRows reads the stored qualification rows as text, one per qualification, in name order.
func qualificationRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var out string
	r, err := pool.Query(ctx, `SELECT name || ' ' || to_char(valid_from, 'YYYY-MM-DD') || ' ' || COALESCE(to_char(valid_until, 'YYYY-MM-DD'), '-') FROM work_profile_qualifications ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for r.Next() {
		var s string
		if err := r.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out += s + ";"
	}
	return out
}

// The qualification rows are replaced with the profile: a revoke removes its row, a renewal changes the
// window in place, and a write the version guard refuses leaves the stored qualifications as they were.
func TestTheQualificationRowsFollowTheProfileOverEveryChange(t *testing.T) {
	ctx := context.Background()
	w := newProfileWired(t)
	w.register(t, "A-1")
	grant := func(name, from, until string) {
		t.Helper()
		if _, err := w.svc.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: "A-1", Qualification: name, ValidFrom: from, ValidUntil: until}); err != nil {
			t.Fatal(err)
		}
	}
	expectRows := func(step, want string) {
		t.Helper()
		if got := qualificationRows(ctx, t, w.pool); got != want {
			t.Fatalf("%s: rows = %q, want %q", step, got, want)
		}
	}
	grant("pick", "2026-12-01", "")
	grant("Pack", "2026-12-02", "2027-01-31")
	expectRows("two grants", "Pack 2026-12-02 2027-01-31;pick 2026-12-01 -;")
	grant("pick", "2026-12-01", "2027-06-30") // a renewal
	if _, err := w.svc.RevokeQualification(ctx, "A-1", "Pack"); err != nil {
		t.Fatal(err)
	}
	expectRows("a renewal and a revoke", "pick 2026-12-01 2027-06-30;")
	spec := usecases.ProfileContractSpec{HomeSite: "WH2", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 1200}
	if _, err := w.svc.ChangeProfileContract(ctx, usecases.ChangeProfileContractCmd{AssociateId: "A-1", ProfileContractSpec: spec}); err != nil {
		t.Fatal(err)
	}
	expectRows("a contract change", "pick 2026-12-01 2027-06-30;")
	if got, want := w.sink.names(t), []string{"QualificationGranted", "QualificationGranted", "QualificationGranted", "QualificationRevoked"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v: one per effective command, none for the contract change", got, want)
	}
	stale, err := postgres.NewProfileRepo(w.pool).Get(ctx, "A-1")
	if err != nil {
		t.Fatal(err)
	}
	loaded := int64(stale.Version())
	if err := stale.RevokeQualification(now, "pick"); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewProfileRepo(w.pool).Save(ctx, stale, loaded-1); !errors.Is(err, profile.ErrConcurrentUpdate) {
		t.Fatalf("a save over a stale version = %v, want ErrConcurrentUpdate", err)
	}
	expectRows("a refused save", "pick 2026-12-01 2027-06-30;")
	if n := len(w.sink.names(t)); n != 4 {
		t.Fatalf("%d events after a refused save, want the 4 of the commands that committed", n)
	}
}
