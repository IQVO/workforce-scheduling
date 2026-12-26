//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// The hunt: 8 actors, three offers and 200 rounds over three shifts and eight associates, on a fresh schedule for every round and
// a clock that moves to two days before the shifts, so that the windows run to the bound of their shifts. The actors accept (three
// in eleven), close, open, assign, unassign, approve time off, publish, deliver a labour plan, cancel a shift, reschedule a shift
// and sweep the adherence. After every round: no database error and no deadlock, no offer with more heads than it offered, no open
// offer without ground or past the bound of its shift, one open offer to a key, one event for each transition at consecutive
// versions. FLEX_HUNT_ROUNDS sets the number of rounds.

type huntCounts struct{ ok, domain, concurrent atomic.Int64 }

// huntRound is the world of one round: the schedule, its three shifts and days, and the three offers.
type huntRound struct {
	n      int
	ref    usecases.ScheduleRef
	shifts [3]string
	days   [3]string
	offers [3]string
}

func TestFlexHunt(t *testing.T) {
	rounds := 200
	if v, err := strconv.Atoi(os.Getenv("FLEX_HUNT_ROUNDS")); err == nil && v > 0 {
		rounds = v
	}
	w := newFlexRacer(t)
	assoc := []string{"P0", "P1", "P2", "P3", "P4", "P5", "ANCH1", "ANCH2"}
	for _, a := range assoc {
		w.qualified(t, a)
	}
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	sweeper := &usecases.SweepAdherence{Store: postgres.NewAdherenceStore(w.pool), Events: w.sink, UoW: watched(t, w.pool), Clock: fixedAt(now.Add(2000 * 24 * time.Hour)), Config: cfg}
	var counts huntCounts
	byActor := map[string]*atomic.Int64{}
	for _, n := range []string{"accept", "close", "open", "assign", "unassign", "timeoff", "publish", "plan", "cancel", "reschedule", "sweep"} {
		byActor[n] = &atomic.Int64{}
	}
	for n := range rounds {
		r := w.newHuntRound(t, n)
		var mu sync.Mutex
		var opsLog []string
		// the generator of every actor is seeded before the actors start: one generator is not safe to share between them
		rng := rand.New(rand.NewSource(int64(n) + 1))
		var seeds [8]int64
		for i := range seeds {
			seeds[i] = rng.Int63() + int64(i)
		}
		fanOut(len(seeds), func(i int) {
			ar := rand.New(rand.NewSource(seeds[i]))
			who, sh := assoc[ar.Intn(len(assoc))], ar.Intn(3)
			name, err := w.huntAction(ar, r, who, sh, sweeper)
			byActor[name].Add(1)
			mu.Lock()
			defer mu.Unlock()
			opsLog = append(opsLog, fmt.Sprintf("a%d:%s(%s,sh%d)=%s", i, name, who, sh, huntVerdict(err)))
			huntJudge(t, &counts, n, i, name, err)
		})
		if t.Failed() {
			t.Logf("ops: %s", strings.Join(opsLog, " | "))
			return
		}
		w.huntInvariants(t, n, &opsLog)
		if t.Failed() {
			return
		}
	}
	m := map[string]int64{}
	for k, v := range byActor {
		m[k] = v.Load()
	}
	t.Logf("%d rounds: ok=%d domain refusals=%d concurrent=%d actors: %v", rounds, counts.ok.Load(), counts.domain.Load(), counts.concurrent.Load(), m)
}

func huntVerdict(err error) string {
	if err == nil {
		return "ok"
	}
	return strings.SplitN(err.Error(), ":", 2)[0]
}

// huntJudge sorts the answer of an actor: what the service refuses by its rules is fine; a database error, a deadlock or a version
// conflict that reaches the caller is a failure.
func huntJudge(t *testing.T, c *huntCounts, round, actor int, name string, err error) {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		c.ok.Add(1)
	case errors.As(err, &pg):
		t.Errorf("round %d actor %d %s: database error %s: %v", round, actor, name, pg.Code, err)
	case errors.Is(err, flex.ErrConcurrentUpdate):
		c.concurrent.Add(1)
		t.Errorf("round %d actor %d %s: ErrConcurrentUpdate surfaced: %v", round, actor, name, err)
	case strings.Contains(err.Error(), "SQLSTATE") || strings.Contains(err.Error(), "deadlock") || strings.Contains(err.Error(), "serialization"):
		t.Errorf("round %d actor %d %s: %v", round, actor, name, err)
	default:
		c.domain.Add(1)
	}
}

type fixedAt time.Time

func (f fixedAt) Now() time.Time { return time.Time(f) }

// newHuntRound opens a fresh schedule of four weeks, declares three shifts in its second week, moves the clock to two days before
// the first of them, seeds a roster (published on even rounds), plans the three shifts and opens one offer on each, with windows
// that run to the bound of their kind.
func (w *flexRacer) newHuntRound(t *testing.T, n int) huntRound {
	t.Helper()
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 28*n)
	r := huntRound{n: n, ref: refOf(from.Format("2006-01-02"), from.AddDate(0, 0, 27).Format("2006-01-02"))}
	w.open(t, r.ref)
	for i := range r.shifts {
		d := from.AddDate(0, 0, 7+i)
		r.days[i] = d.Format("2006-01-02")
		r.shifts[i] = w.shift(t, r.days[i], r.days[i]+"T08:00:00Z", r.days[i]+"T16:00:00Z")
	}
	w.clock.Set(from.AddDate(0, 0, 5))
	published := n%2 == 0
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("round %d setup: %v", n, err)
		}
	}
	must(w.assignPick(r.ref, "ANCH1", r.shifts[2]))
	must(w.assignPick(r.ref, "ANCH2", r.shifts[2]))
	if published {
		must(w.assignPick(r.ref, "P0", r.shifts[0]))
		_, err := w.schedules.PublishSchedule(context.Background(), r.ref)
		must(err)
	}
	must(w.plan(r.shifts[0], 4))
	must(w.plan(r.shifts[1], 3))
	must(w.plan(r.shifts[2], 1))
	kind3 := "VET"
	if published {
		kind3 = "VTO"
	}
	for i, spec := range []struct {
		kind  string
		heads int
	}{{"VET", 2}, {"VET", 3}, {kind3, 1}} {
		var err error
		r.offers[i], err = w.openUntilTheBound(r.shifts[i], r.days[i], spec.kind, spec.heads)
		must(err)
	}
	return r
}

// openUntilTheBound opens an offer from the clock to the bound of its kind on a shift of the day (08:00 to 16:00 UTC): the start
// for a VET and the end for a VTO.
func (w *flexRacer) openUntilTheBound(shift, day, kind string, heads int) (string, error) {
	cmd := usecases.OpenFlexOfferCmd{Site: "WH1", ScheduledShiftId: shift, Path: "PICK", Kind: kind, Heads: heads, OpensAt: w.clock.Now().Format(time.RFC3339), ClosesAt: day + "T08:00:00Z", Reason: "UNDERSTAFFED"}
	if kind == "VTO" {
		cmd.Reason, cmd.ClosesAt = "OVERSTAFFED", day+"T16:00:00Z"
	}
	v, err := w.flex.OpenFlexOffer(context.Background(), cmd)
	return v.Id, err
}

// huntAction is what one actor does, drawn by its generator: the name of the action and its answer.
func (w *flexRacer) huntAction(r *rand.Rand, round huntRound, who string, sh int, sweeper *usecases.SweepAdherence) (string, error) {
	ctx := context.Background()
	var err error
	switch r.Intn(13) {
	case 0, 1, 2:
		_, err = w.flex.AcceptFlexOffer(ctx, round.offers[r.Intn(3)], who)
		return "accept", err
	case 3:
		_, err = w.flex.CloseFlexOffer(ctx, round.offers[r.Intn(3)])
		return "close", err
	case 4:
		kind := []string{"VET", "VTO"}[r.Intn(2)]
		_, err = w.openUntilTheBound(round.shifts[sh], round.days[sh], kind, 1+r.Intn(3))
		return "open", err
	case 5:
		return "assign", w.assignPick(round.ref, who, round.shifts[sh])
	case 6:
		return "unassign", w.unassignPick(round.ref, who, round.shifts[sh])
	case 7:
		return "timeoff", w.approveTimeOff(who, round.days[sh])
	case 8:
		_, err = w.sched.PublishSchedule(ctx, round.ref)
		return "publish", err
	case 9:
		return "plan", w.plan(round.shifts[sh], r.Intn(5))
	case 10:
		if r.Intn(4) == 0 {
			_, err = w.calendar.CancelShift(ctx, round.shifts[sh], "WEATHER")
		}
		return "cancel", err
	case 11:
		start, end := fmt.Sprintf("%sT%02d:00:00Z", round.days[sh], 6+r.Intn(5)), fmt.Sprintf("%sT%02d:00:00Z", round.days[sh], 14+r.Intn(4))
		_, err = w.calendar.RescheduleShift(ctx, round.shifts[sh], usecases.WindowInput{Start: start, End: end}, nil)
		return "reschedule", err
	}
	_, err = sweeper.Pass(ctx)
	return "sweep", err
}

func (w *flexRacer) approveTimeOff(who, day string) error {
	ctx := context.Background()
	v, err := w.timeOff.RequestTimeOff(ctx, usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: who, Reason: "OTHER", Zone: "Europe/Lisbon", FromDate: day, ToDate: day})
	if err != nil {
		return err
	}
	_, err = w.timeOff.ApproveTimeOff(ctx, v.Id)
	return err
}

// huntInvariants holds the database after a round to what must be true whatever the actors did.
func (w *flexRacer) huntInvariants(t *testing.T, round int, opsLog *[]string) {
	t.Helper()
	q := func(sql string) int {
		var n int
		if err := w.pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for what, sql := range map[string]string{
		"offers with accepted > offered or heads out of step with the table": `SELECT count(*) FROM flex_offers o WHERE heads_accepted > heads_offered OR heads_accepted <> (SELECT count(*) FROM flex_offer_acceptances a WHERE a.flex_offer_id = o.id)`,
		"published assignments inside approved time off": `SELECT count(*) FROM work_schedule_assignments a JOIN work_schedules s USING (site, from_date, to_date) JOIN time_off_requests r ON r.associate_id = a.associate_id AND r.state = 'APPROVED'
			AND tstzrange(r.window_start, r.window_end) && tstzrange(a.shift_start, a.shift_end) WHERE s.status = 'PUBLISHED'`,
		"keys with two open offers": `SELECT count(*) FROM (SELECT 1 FROM flex_offers WHERE state = 'OPEN' GROUP BY scheduled_shift_id, path_id HAVING count(*) > 1) x`,
		"open offers without ground, on a cancelled shift or with a window past the bound of the shift": `SELECT count(*) FROM flex_offers o LEFT JOIN coverage c ON c.scheduled_shift_id = o.scheduled_shift_id AND c.path_id = o.path_id
			JOIN scheduled_shifts sh ON sh.id = o.scheduled_shift_id
			WHERE o.state = 'OPEN' AND (sh.status = 'CANCELLED' OR c.scheduled_shift_id IS NULL OR c.site_mismatch OR c.required_version = 0
			  OR (o.kind = 'VET' AND (c.required_heads - c.published_heads < 1 OR o.closes_at > sh.start_at))
			  OR (o.kind = 'VTO' AND (c.published_heads - c.required_heads < 1 OR o.closes_at > sh.end_at)))`,
		"coverage rows out of step with the roster": `SELECT count(*) FROM coverage c WHERE c.published_heads <> (SELECT count(*) FROM work_schedule_assignments a JOIN work_schedules s USING (site, from_date, to_date)
			WHERE s.status = 'PUBLISHED' AND a.scheduled_shift_id = c.scheduled_shift_id AND a.intended_path = c.path_id)`,
	} {
		if n := q(sql); n != 0 {
			t.Logf("ops: %s", strings.Join(*opsLog, " | "))
			t.Fatalf("round %d: %d %s", round, n, what)
		}
	}
	w.huntEvents(t, round)
}

// huntEvents holds the outbox to one event for each transition of an offer, at consecutive versions in outbox order, and one
// closing event for an offer that is not open.
func (w *flexRacer) huntEvents(t *testing.T, round int) {
	t.Helper()
	ctx := context.Background()
	rows, err := w.pool.Query(ctx, `SELECT convert_from(value,'UTF8')::jsonb->'data'->>'flex_offer_id', (convert_from(value,'UTF8')::jsonb->'data'->>'version')::int, event_type FROM outbox_events WHERE event_type LIKE '%flexoffer%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	last, evs, closed := map[string]int{}, map[string]int{}, map[string]int{}
	for rows.Next() {
		var id, typ string
		var v int
		if err := rows.Scan(&id, &v, &typ); err != nil {
			t.Fatal(err)
		}
		if v != last[id]+1 {
			t.Fatalf("round %d: offer %s event version %d after %d (%s)", round, id, v, last[id], typ)
		}
		last[id], evs[id] = v, evs[id]+1
		if strings.HasSuffix(typ, "FlexOfferClosed") {
			closed[id]++
		}
	}
	rows.Close()
	orows, err := w.pool.Query(ctx, `SELECT id::text, version, state FROM flex_offers`)
	if err != nil {
		t.Fatal(err)
	}
	defer orows.Close()
	for orows.Next() {
		var id, state string
		var v int
		if err := orows.Scan(&id, &v, &state); err != nil {
			t.Fatal(err)
		}
		if last[id] != v || evs[id] != v {
			t.Fatalf("round %d: offer %s version %d, events %d, last event version %d", round, id, v, evs[id], last[id])
		}
		if (state == "OPEN") != (closed[id] == 0) || closed[id] > 1 {
			t.Fatalf("round %d: offer %s state %s with %d closed events", round, id, state, closed[id])
		}
	}
}
