package usecases_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// notCollecting is the configuration of a deployment that runs no attendance consumer.
func notCollecting() adherence.Config { return adherence.DefaultConfig() }

// With no attendance collected an absence proves nothing: through every entry point a row with no start stays pending, and
// nothing is announced, whatever the clock says. Each entry point is checked against the same row with the flag on.
func TestWithNoFactsCollectedNoEntryPointJudgesAnAbsence(t *testing.T) {
	late := monStart.Add(3 * time.Hour) // two hours past the no show limit of the default configuration
	entries := map[string]func(e *senv, sh map[string]string){
		"an unassignment amends the roster": func(e *senv, sh map[string]string) {
			e.clock.Set(late)
			_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: sh["tue"]})
			must(e.t, err)
		},
		"an assignment amends the roster": func(e *senv, sh map[string]string) {
			e.clock.Set(late)
			_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: sh["tue"]})
			must(e.t, err)
			e.mustAssign(ref, "A2", sh["mon-late"])
		},
		"a fact of the associate arrives": func(e *senv, sh map[string]string) {
			e.clock.Set(late)
			// an end with no start before it: nothing is matched to the window
			e.attend(fact("e1", adherence.Ended, "A1", "WH1", late.Add(-time.Minute)))
		},
		"the sweeper passes": func(e *senv, sh map[string]string) {
			must(e.t, e.sweepAll(late))
		},
	}
	for name, enter := range entries {
		t.Run(name, func(t *testing.T) {
			off, sh := readyPublishedWith(t, notCollecting())
			enter(off, sh)
			if r := off.row(sh["mon"], "A1"); r.Status != adherence.Pending || r.Version != 1 || len(off.missed()) != 0 {
				t.Fatalf("with nothing collected: %+v, %d events", r, len(off.missed()))
			}
			on, sh := readyPublished(t)
			enter(on, sh)
			if r := on.row(sh["mon"], "A1"); r.Status != adherence.NoShow || len(on.missed()) == 0 {
				t.Fatalf("the same row with the facts collected is a no show: %+v, %d events", r, len(on.missed()))
			}
		})
	}
}

// The sweeper of a deployment that collects nothing takes no row at all: it does not even claim, so it cannot spin on rows
// that stay pending.
func TestTheSweeperWithNoFactsCollectedTakesNothing(t *testing.T) {
	e, sh := readyPublishedWith(t, notCollecting())
	e.clock.Set(monStart.Add(30 * 24 * time.Hour))
	n, err := e.sweeper().Pass(context.Background())
	if err != nil || n != 0 || e.row(sh["mon"], "A1").Status != adherence.Pending || len(e.missed()) != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

// A row is created only for a window that has not started: a roster published after its windows started, an assignment
// added after its window started, and the first amendment of a roster whose rows were never created (three weeks on) give
// no row and announce nothing; the rows that were created before the start go on being judged.
func TestNoRowIsCreatedRetroactivelyAndNothingIsAnnounced(t *testing.T) {
	t.Run("a roster published after the windows started", func(t *testing.T) {
		e, sh := ready(t)
		e.mustAssign(ref, "A1", sh["mon"])
		e.mustAssign(ref, "A2", sh["tue"])
		e.clock.Set(monStart.Add(2 * time.Hour)) // mon started two hours ago, tue is ahead
		_, err := e.publish(ref)
		must(t, err)
		rows := e.store.AdherenceRows()
		if len(rows) != 1 || rows[0].Associate != "A2" || rows[0].Status != adherence.Pending {
			t.Fatalf("only the window ahead has a row: %+v", rows)
		}
		if len(e.missed()) != 0 {
			t.Fatalf("events: %+v", e.missed())
		}
	})
	t.Run("an amendment three weeks after, and an assignment after the window started", func(t *testing.T) {
		e, sh := ready(t)
		e.mustAssign(ref, "A1", sh["mon"])
		e.clock.Set(monStart.Add(2 * time.Hour))
		_, err := e.publish(ref)
		must(t, err)
		e.clock.Set(monStart.Add(21 * 24 * time.Hour)) // three weeks on
		_, err = e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
		must(t, err)
		e.mustAssign(ref, "A2", sh["mon-late"])
		if rows := e.store.AdherenceRows(); len(rows) != 0 {
			t.Fatalf("rows created after the fact: %+v", rows)
		}
		if len(e.missed()) != 0 {
			t.Fatalf("an amendment announced a burst: %+v", e.missed())
		}
	})
	t.Run("a row created before the start is judged after it", func(t *testing.T) {
		e, sh := readyPublished(t)
		e.clock.Set(monStart.Add(2 * time.Hour))
		_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A2", ScheduledShiftId: sh["tue"]})
		must(t, err)
		if r := e.row(sh["mon"], "A1"); r.Status != adherence.NoShow || len(e.missed()) != 1 {
			t.Fatalf("%+v %d", r, len(e.missed()))
		}
	})
}

// The sweeper claims a row only once the no show limit has passed, not the late grace: a row that is judged pending again
// is never a pass of work.
func TestTheSweeperTakesNothingBeforeTheNoShowLimit(t *testing.T) {
	e, _ := readyPublished(t)
	e.clock.Set(monStart.Add(30 * time.Minute))
	n, err := e.sweeper().Pass(context.Background())
	must(t, err)
	if n != 0 {
		t.Fatalf("a pass took %d rows 30 minutes into a shift whose no show limit is 60 minutes", n)
	}
	e.clock.Set(monStart.Add(60 * time.Minute))
	n, err = e.sweeper().Pass(context.Background())
	must(t, err)
	if n != 1 {
		t.Fatalf("a pass took %d rows exactly at the limit, want the one pending row of A1 (A2's shift is a day later)", n)
	}
}

// A backlog older than the announce age (an outage, a first enable) is judged and marked and announces nothing; one inside
// it is announced.
func TestTheSweeperDoesNotAnnounceWhatIsOlderThanTheAnnounceAge(t *testing.T) {
	e, sh := readyPublished(t)
	must(t, e.sweepAll(monStart.Add(adherence.MaxAnnounceAge()+time.Minute)))
	if r := e.row(sh["mon"], "A1"); r.Status != adherence.NoShow || r.LastMissed != adherence.NoShow || len(e.missed()) != 0 {
		t.Fatalf("an old no show is judged and marked, never announced: %+v, %d events", r, len(e.missed()))
	}
	e2, sh2 := readyPublished(t)
	must(t, e2.sweepAll(monStart.Add(adherence.MaxAnnounceAge())))
	if r := e2.row(sh2["mon"], "A1"); r.Status != adherence.NoShow || len(e2.missed()) != 1 {
		t.Fatalf("at the announce age it is still announced: %+v, %d events", r, len(e2.missed()))
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// The drain: a pass takes batch after batch until nothing is due or half the interval has gone by.

// dueStore is a store of n pending rows, all due, that never lets two units claim one row: ClaimDue holds the row until the
// unit of work that claimed it ends, and skips a row held by another unit, as the table does.
type dueStore struct {
	mu   sync.Mutex
	rows []adherence.Row
	held map[int]bool
	idx  map[adherence.Key]int
	lo   int // every row before lo is judged
	done int
}

type unitKey struct{}

type unit struct{ claimed []int }

func newDueStore(n int, firstStart time.Time) *dueStore {
	s := &dueStore{held: map[int]bool{}, idx: map[adherence.Key]int{}}
	for i := 0; i < n; i++ {
		who := shared.AssociateId(fmt.Sprintf("A%06d", i))
		s.idx[adherence.Key{Shift: "0194f3c2-7b1a-7c3e-8a5d-123456789abc", Associate: who}] = i
		s.rows = append(s.rows, adherence.Row{
			Key:  adherence.Key{Shift: "0194f3c2-7b1a-7c3e-8a5d-123456789abc", Associate: who},
			Site: "WH1", Start: firstStart.Add(time.Duration(i) * time.Millisecond), End: firstStart.Add(8 * time.Hour), Status: adherence.Pending, Version: 1,
		})
	}
	return s
}

func (s *dueStore) ClaimDue(ctx context.Context, now time.Time, noShowAfter time.Duration) (repository.AdherenceEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.lo < len(s.rows) && s.rows[s.lo].Status != adherence.Pending {
		s.lo++
	}
	for i := s.lo; i < len(s.rows); i++ {
		if s.rows[i].Status != adherence.Pending || s.held[i] {
			continue
		}
		if s.rows[i].Start.Add(noShowAfter).After(now) {
			return repository.AdherenceEntry{}, false, nil
		}
		s.held[i] = true
		u := ctx.Value(unitKey{}).(*unit)
		u.claimed = append(u.claimed, i)
		return repository.AdherenceEntry{Row: s.rows[i]}, true, nil
	}
	return repository.AdherenceEntry{}, false, nil
}

func (s *dueStore) Save(_ context.Context, rows []adherence.Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rows {
		s.rows[s.idx[r.Key]], s.done = r, s.done+1
	}
	return nil
}

func (s *dueStore) LoadSchedule(context.Context, schedule.ScheduleKey) (adherence.Scope, error) {
	return adherence.Scope{}, nil
}

func (s *dueStore) LoadAssociate(context.Context, shared.SiteCode, shared.AssociateId, time.Time) (adherence.Scope, error) {
	return adherence.Scope{}, nil
}

// Do runs fn as one unit: whatever it claimed is released when it ends.
func (s *dueStore) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	u := &unit{}
	err := fn(context.WithValue(ctx, unitKey{}, u))
	s.mu.Lock()
	for _, i := range u.claimed {
		delete(s.held, i)
	}
	s.mu.Unlock()
	return err
}

// eventLog counts the announcements by key, so a double emission shows.
type eventLog struct {
	mu   sync.Mutex
	seen map[string]int
}

func (l *eventLog) Append(_ context.Context, evs ...calendar.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range evs {
		m := ev.(adherence.ScheduleAdherenceMissed)
		l.seen[m.Associate.String()+"/"+string(m.Outcome)]++
	}
	return nil
}

// tickClock advances by step every time it is read: the time a pass spends is the number of times it reads the clock.
type tickClock struct {
	mu   sync.Mutex
	now  time.Time
	step time.Duration
}

func (c *tickClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(c.step)
	return c.now
}

// 50,000 due rows, a pass that may drain for half of a minute and a clock that spends one second a read: a pass is a
// whole number of batches of 500 and stops once its budget is spent (here 15 batches, 7,500 rows), so the backlog is gone
// in 7 passes, not 100, and every row is announced exactly once.
func TestAPassDrainsBatchAfterBatchWithinHalfTheInterval(t *testing.T) {
	const rows = 50_000
	start := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	store, log := newDueStore(rows, start), &eventLog{seen: map[string]int{}}
	clock := &tickClock{now: start.Add(2 * time.Hour), step: time.Second}
	cfg := floorConfig()
	s := &usecases.SweepAdherence{Store: store, Events: log, UoW: store, Clock: clock, Config: cfg, Budget: 30 * time.Second}
	var passes []int
	for total := 0; total < rows; {
		n, err := s.Pass(context.Background())
		must(t, err)
		if n == 0 {
			t.Fatalf("a pass took nothing with %d rows left", rows-total)
		}
		passes = append(passes, n)
		total += n
	}
	want := []int{7500, 7500, 7500, 7500, 7500, 7500, 5000}
	if !slices.Equal(passes, want) {
		t.Fatalf("passes = %v, want %v", passes, want)
	}
	if len(log.seen) != rows {
		t.Fatalf("%d rows announced, want %d", len(log.seen), rows)
	}
	for k, n := range log.seen {
		if n != 1 {
			t.Fatalf("%s announced %d times", k, n)
		}
	}
	// a pass with no budget is one batch, as before
	one := newDueStore(1200, start)
	s = &usecases.SweepAdherence{Store: one, Events: &eventLog{seen: map[string]int{}}, UoW: one, Clock: &tickClock{now: start.Add(2 * time.Hour), step: time.Second}, Config: cfg}
	if n, err := s.Pass(context.Background()); err != nil || n != usecases.MaxSweepPerPass {
		t.Fatalf("without a budget a pass is one batch of %d: %d %v", usecases.MaxSweepPerPass, n, err)
	}
}

// Two sweepers over one backlog take every row once between them and announce none twice: a row one holds is skipped by
// the other.
func TestTwoSweepersNeverAnnounceARowTwice(t *testing.T) {
	const rows = 20_000
	start := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	store, log := newDueStore(rows, start), &eventLog{seen: map[string]int{}}
	var wg sync.WaitGroup
	taken := make([]int, 2)
	errs := make([]error, 2)
	for i := range taken {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := &usecases.SweepAdherence{Store: store, Events: log, UoW: store, Clock: &tickClock{now: start.Add(2 * time.Hour), step: time.Millisecond}, Config: floorConfig(), Budget: time.Hour}
			for {
				n, err := s.Pass(context.Background())
				taken[i] += n
				if err != nil || n == 0 {
					errs[i] = err
					return
				}
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		must(t, err)
	}
	if taken[0]+taken[1] != rows || len(log.seen) != rows {
		t.Fatalf("taken %v, announced %d of %d", taken, len(log.seen), rows)
	}
	for k, n := range log.seen {
		if n != 1 {
			t.Fatalf("%s announced %d times", k, n)
		}
	}
	if strings.Contains(fmt.Sprint(errs), "concurrent") {
		t.Fatal(errs)
	}
}
