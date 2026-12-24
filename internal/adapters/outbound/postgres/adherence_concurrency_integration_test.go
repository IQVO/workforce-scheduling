//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var mondayStart = time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)

// publishedRoster is a roster of two associates on one Monday shift, published, over real storage.
func (w *rosterWired) published(t *testing.T) (shift string) {
	t.Helper()
	ctx := context.Background()
	shift = w.prepare(t)
	for _, id := range []string{"EMP-1", "EMP-2"} {
		if _, err := w.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: period, AssociateId: id, ScheduledShiftId: shift}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.schedules.PublishSchedule(ctx, period); err != nil {
		t.Fatal(err)
	}
	return shift
}

func (w *rosterWired) attender(clock *memory.FixedClock) *usecases.RecordAttendance {
	store := postgres.NewAdherenceStore(w.pool)
	return &usecases.RecordAttendance{
		Attendance: postgres.NewAttendanceRepo(w.pool), Consumed: postgres.NewConsumedEventsRepo(w.pool), UoW: postgres.NewUnitOfWork(w.pool),
		Adherence: usecases.NewAdherenceProjector(store, w.sink, adherence.DefaultConfig()), Clock: clock,
	}
}

// Facts of one associate that arrive together, an end among them, lose no update: the rows are held in one order, so the
// deliveries queue up and the row ends on every fact, announcing a late start once.
func TestConcurrentFactsOfOneAssociateConvergeOnOneRow(t *testing.T) {
	ctx := context.Background()
	w := newRosterWired(t, nil)
	shift := w.published(t)
	att := w.attender(memory.NewFixedClock(mondayStart.Add(10 * time.Hour)))
	at := func(m int) time.Time { return mondayStart.Add(time.Duration(m) * time.Minute) }
	facts := []adherence.Record{
		{ID: "f-1", Associate: "EMP-1", Site: "WH1", Kind: adherence.Started, At: at(30)},
		{ID: "f-2", Associate: "EMP-1", Site: "WH1", Kind: adherence.Ended, At: at(480)},
		{ID: "f-3", Associate: "EMP-1", Site: "WH1", Kind: adherence.Started, At: at(31)}, // a second start: the first stays the start
		{ID: "f-1", Associate: "EMP-1", Site: "WH1", Kind: adherence.Started, At: at(30)}, // a redelivery of the first
		{ID: "f-4", Associate: "EMP-2", Site: "WH1", Kind: adherence.Started, At: at(5)},
	}
	errs := make(chan error, len(facts))
	var wg sync.WaitGroup
	for _, f := range facts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := att.Execute(ctx, f)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent delivery failed: %v", err)
		}
	}
	checkConverged(t, w, shift, at)
}

// checkConverged reads the rows the deliveries left and the announcements they raised.
func checkConverged(t *testing.T, w *rosterWired, shift string, at func(int) time.Time) {
	t.Helper()
	ctx := context.Background()
	got, err := postgres.NewAdherenceReader(w.pool).Get(ctx, adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: "EMP-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != adherence.Late || got.MinutesLate != 30 || got.StartedAt == nil || !got.StartedAt.Equal(at(30)) || got.EndedAt == nil || !got.EndedAt.Equal(at(480)) {
		t.Fatalf("the row after the deliveries = %+v", got.Row)
	}
	if other, err := postgres.NewAdherenceReader(w.pool).Get(ctx, adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: "EMP-2"}); err != nil || other.Status != adherence.OnTime {
		t.Fatalf("the other associate = %+v, %v", other.Row, err)
	}
	// an end that got there before every start is a no show for as long as nothing is known; the start then makes it late. Each
	// transition is announced once, so late exactly once and a no show at most once, whatever the order.
	var late, noShow int
	for _, m := range w.sink.messages(t) {
		switch {
		case strings.Contains(string(m.Value), `"outcome":"late"`):
			late++
		case strings.Contains(string(m.Value), `"outcome":"no_show"`):
			noShow++
		}
	}
	if late != 1 || noShow > 1 {
		t.Fatalf("%d late and %d no show announced, want late once and a no show at most once", late, noShow)
	}
}

// A fact waits for the unit of work that holds the rows of its associate, whether that unit loaded them by the associate (a
// fact) or by the schedule (a publication or an amendment): a lost lock would let the two read the same version and
// overwrite one another. The test releases the holder on every exit and fails fast, by assertion, when the fact got through
// while the rows were held.
func TestAFactWaitsForTheUnitOfWorkThatHoldsTheRows(t *testing.T) {
	store := func(w *rosterWired) *postgres.AdherenceStore { return postgres.NewAdherenceStore(w.pool) }
	for name, hold := range map[string]func(ctx context.Context, s *postgres.AdherenceStore) error{
		"by the associate": func(ctx context.Context, s *postgres.AdherenceStore) error {
			_, err := s.LoadAssociate(ctx, "WH1", "EMP-1", mondayStart)
			return err
		},
		"by the schedule": func(ctx context.Context, s *postgres.AdherenceStore) error {
			from, _ := shared.ParseLocalDate(period.From)
			to, _ := shared.ParseLocalDate(period.To)
			_, err := s.LoadSchedule(ctx, schedule.ScheduleKey{Site: "WH1", From: from, To: to})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRosterWired(t, nil)
			w.published(t)
			holdAndDeliver(t, w, func(ctx context.Context) error { return hold(ctx, store(w)) })
		})
	}
}

func holdAndDeliver(t *testing.T, w *rosterWired, hold func(ctx context.Context) error) {
	t.Helper()
	ctx := context.Background()
	att := w.attender(memory.NewFixedClock(mondayStart.Add(10 * time.Hour)))
	uow := postgres.NewUnitOfWork(w.pool)
	held, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free()
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- uow.Do(ctx, func(ctx context.Context) error {
			if err := hold(ctx); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-holderDone:
		t.Fatalf("the holder ended before it held the rows: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the holder never took the rows")
	}
	delivered := make(chan error, 1)
	go func() {
		_, err := att.Execute(ctx, adherence.Record{ID: "f-1", Associate: "EMP-1", Site: "WH1", Kind: adherence.Started, At: mondayStart.Add(30 * time.Minute)})
		delivered <- err
	}()
	select {
	case err := <-delivered:
		free()
		t.Fatalf("the fact was applied while another unit of work held the rows of its associate (%v): the lock is lost", err)
	case <-time.After(500 * time.Millisecond):
	}
	free()
	select {
	case err := <-delivered:
		if err != nil {
			t.Fatalf("the fact failed once the rows were free: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the fact was not applied after the rows were released")
	}
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
}

// Two sweepers never wait for one another: a row that another unit of work holds is skipped, and the next one is taken. The
// test releases the holder on every exit and fails fast, by assertion, when the second claim waited for the first.
func TestASweeperSkipsTheRowAnotherSweeperHolds(t *testing.T) {
	ctx := context.Background()
	w := newRosterWired(t, nil)
	shift := w.published(t)
	store := postgres.NewAdherenceStore(w.pool)
	uow := postgres.NewUnitOfWork(w.pool)
	due := mondayStart.Add(2 * time.Hour)

	held, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free()
	firstKey := make(chan adherence.Key, 1)
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- uow.Do(ctx, func(ctx context.Context) error {
			entry, found, err := store.ClaimDue(ctx, due, time.Hour)
			if err != nil || !found {
				close(held)
				return err
			}
			firstKey <- entry.Key
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case <-time.After(30 * time.Second):
		t.Fatal("the first claim never ran")
	}
	first := <-firstKey
	type claim struct {
		entry repository.AdherenceEntry
		found bool
		err   error
	}
	second := make(chan claim, 1)
	go func() {
		var c claim
		c.err = uow.Do(ctx, func(ctx context.Context) error {
			var err error
			c.entry, c.found, err = store.ClaimDue(ctx, due, time.Hour)
			return err
		})
		second <- c
	}()
	select {
	case c := <-second:
		if c.err != nil || !c.found || c.entry.Key == first || c.entry.Shift.String() != shift {
			free()
			t.Fatalf("the second claim = %+v found %v, %v: want the other row of the shift, not %+v", c.entry.Key, c.found, c.err, first)
		}
	case <-time.After(5 * time.Second):
		free()
		t.Fatal("the second claim waited for the row the first one holds: the row is not skipped")
	}
	free()
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
}

// Two sweepers drain one backlog on the real table: each row is judged once, announced once and written to the outbox once,
// whichever of the two took it, and the pending rows run out.
func TestTwoSweepersDrainOneBacklogAndAnnounceEachRowOnce(t *testing.T) {
	const rows = 1_300
	ctx := context.Background()
	w := newRosterWired(t, nil)
	if _, err := w.pool.Exec(ctx, `INSERT INTO schedule_adherence (scheduled_shift_id, associate_id, site, from_date, to_date, shift_date, scheduled_start, scheduled_end,
			status, minutes_late, minutes_early, evaluated_at, version)
		SELECT '0194f3c2-7b1a-7c3e-8a5d-0000000000ff', 'S' || lpad(i::text, 6, '0'), 'WH1', '2026-12-21', '2027-01-17', '2026-12-28',
			$1::timestamptz + (i || ' milliseconds')::interval, $1::timestamptz + interval '8 hours', 'pending', 0, 0, now(), 1
		FROM generate_series(1, $2) i`, mondayStart, rows); err != nil {
		t.Fatal(err)
	}
	before := len(w.sink.names(t))
	taken := sweepConcurrently(t, w, 2, mondayStart.Add(2*time.Hour))
	if taken[0]+taken[1] != rows {
		t.Fatalf("the sweepers took %v rows, want %d between them", taken, rows)
	}
	keys := map[string]int{}
	for _, m := range w.sink.messages(t)[before:] {
		keys[string(m.Key)]++
	}
	if len(keys) != rows {
		t.Fatalf("%d distinct keys announced, want %d", len(keys), rows)
	}
	for k, n := range keys {
		if n != 1 {
			t.Fatalf("%s announced %d times", k, n)
		}
	}
	var pending int
	if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM schedule_adherence WHERE status = 'pending'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("%d pending rows left, %v", pending, err)
	}
}

// sweepConcurrently runs n sweepers, each pass after pass until nothing is left, and returns what each took.
func sweepConcurrently(t *testing.T, w *rosterWired, n int, at time.Time) []int {
	t.Helper()
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	clock := memory.NewFixedClock(at)
	var wg sync.WaitGroup
	taken := make([]int, n)
	errs := make([]error, n)
	for i := range taken {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := &usecases.SweepAdherence{Store: postgres.NewAdherenceStore(w.pool), Events: w.sink, UoW: postgres.NewUnitOfWork(w.pool), Clock: clock, Config: cfg, Budget: time.Hour}
			for {
				got, err := s.Pass(context.Background())
				taken[i] += got
				if err != nil || got == 0 {
					errs[i] = err
					return
				}
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	return taken
}
