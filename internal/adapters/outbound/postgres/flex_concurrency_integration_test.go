//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// flexRacer is the roster over Postgres with the closer of the flex offers wired into the roster, the calendar and the labour plan
// consumer as the composition wires them, and the flex offer service on top.
type flexRacer struct {
	*racer
	flex     *usecases.FlexService
	closer   *usecases.FlexCloser
	sched    *usecases.ScheduleService
	calendar *usecases.Service
	record   *usecases.RecordLabourRequirement
	planVer  int64
	mu       sync.Mutex
	clock    *memory.FixedClock // the clock of the flex services, which a hunt moves from round to round
}

func newFlexRacer(t *testing.T) *flexRacer {
	t.Helper()
	return newFlexRacerOn(t, &racer{rosterWired: newRosterWired(t, nil)})
}

// newFlexRacerOn wires the flex offers over the roster of r, which defines its pattern here.
func newFlexRacerOn(t *testing.T, r *racer) *flexRacer {
	t.Helper()
	r.define(t, "DAY", lisbonDays())
	pool := r.pool
	uow := watched(t, pool)
	clock := memory.NewFixedClock(now)
	closer := &usecases.FlexCloser{Offers: postgres.NewFlexOfferRepo(pool), Events: r.sink}
	sched := usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
		Availability: availability.NoTimeOff{}, UoW: uow, Clock: clock, Events: r.sink, Coverage: postgres.NewCoverageProjector(pool), Flex: closer,
		Adherence: usecases.NewAdherenceProjector(postgres.NewAdherenceStore(pool), r.sink, adherence.DefaultConfig()),
	})
	return &flexRacer{
		racer: r, closer: closer, sched: sched, clock: clock,
		calendar: usecases.NewService(usecases.Deps{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), UoW: uow, Clock: clock,
			Ids: memory.NewSeqIds(), Events: r.sink, Flex: closer,
		}),
		flex: usecases.NewFlexService(usecases.FlexDeps{
			Offers: postgres.NewFlexOfferRepo(pool), Roster: postgres.NewRosterRepo(pool), Finder: postgres.NewRosterRepo(pool), Schedules: sched, Closer: closer, UoW: uow,
			Clock: clock, Ids: memory.NewSeqIds(),
		}),
		record: &usecases.RecordLabourRequirement{
			Requirements: postgres.NewRequirementRepo(pool), Consumed: postgres.NewConsumedEventsRepo(pool), Coverage: postgres.NewCoverageProjector(pool), UoW: uow, Clock: clock,
			Events: r.sink, Flex: closer,
		},
	}
}

func (w *flexRacer) qualified(t *testing.T, id string) {
	t.Helper()
	w.profile(t, id)
	if _, err := w.profiles.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: id, Qualification: "PICK", ValidFrom: "2026-01-01"}); err != nil {
		t.Fatal(err)
	}
}

// plan delivers a labour plan of heads for the shift and PICK, at the next version.
func (w *flexRacer) plan(shift string, heads int) error {
	w.mu.Lock()
	w.planVer++
	v := w.planVer
	w.mu.Unlock()
	req := coverage.Requirement{
		Key: coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-" + shift, Path: "PICK"}, ScheduledShift: shared.ScheduledShiftId(shift), PlannedHeads: heads, Hours: 8,
		HeadsSource: coverage.SourceForecast, Version: v,
	}
	_, err := w.record.Execute(context.Background(), fmt.Sprintf("flex-plan-%d", v), req)
	return err
}

func (w *flexRacer) assignPick(ref usecases.ScheduleRef, who, shift string) error {
	_, err := w.sched.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: ref, AssociateId: who, ScheduledShiftId: shift, IntendedPath: "PICK"})
	return err
}

func (w *flexRacer) unassignPick(ref usecases.ScheduleRef, who, shift string) error {
	_, err := w.sched.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: who, ScheduledShiftId: shift})
	return err
}

func (w *flexRacer) offer(shift, kind string, heads int) (string, error) {
	cmd := usecases.OpenFlexOfferCmd{Site: "WH1", ScheduledShiftId: shift, Path: "PICK", Kind: kind, Heads: heads, OpensAt: now.Format(time.RFC3339), ClosesAt: now.Add(24 * time.Hour).Format(time.RFC3339), Reason: "UNDERSTAFFED"}
	if kind == "VTO" {
		cmd.Reason = "OVERSTAFFED"
	}
	v, err := w.flex.OpenFlexOffer(context.Background(), cmd)
	return v.Id, err
}

// flexWorld is a published roster of one site with ANCHOR on a shift that has a plan of 6 heads: a gap of 5.
func (w *flexRacer) world(t *testing.T) (ref usecases.ScheduleRef, shift string) {
	t.Helper()
	ref = refOf("2026-12-21", "2027-01-17")
	w.qualified(t, "ANCHOR")
	w.open(t, ref)
	shift = w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	if err := w.assignPick(ref, "ANCHOR", shift); err != nil {
		t.Fatal(err)
	}
	if _, err := w.schedules.PublishSchedule(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if err := w.plan(shift, 6); err != nil {
		t.Fatal(err)
	}
	return ref, shift
}

func flexOkIn(err error, targets ...error) bool {
	return err == nil || slices.ContainsFunc(targets, func(target error) bool { return errors.Is(err, target) })
}

// storedOffer reads the offer of the id straight from the tables.
func (w *flexRacer) storedOffer(t *testing.T, id string) (state, closeReason string, offered, taken int, version int64, heads []string) {
	t.Helper()
	ctx := context.Background()
	var reason *string
	if err := w.pool.QueryRow(ctx, `SELECT state, close_reason, heads_offered, heads_accepted, version FROM flex_offers WHERE id = $1::uuid`, id).Scan(&state, &reason, &offered, &taken, &version); err != nil {
		t.Fatal(err)
	}
	if reason != nil {
		closeReason = *reason
	}
	rows, err := w.pool.Query(ctx, `SELECT associate_id FROM flex_offer_acceptances WHERE flex_offer_id = $1::uuid ORDER BY position`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var who string
		if err := rows.Scan(&who); err != nil {
			t.Fatal(err)
		}
		heads = append(heads, who)
	}
	return state, closeReason, offered, taken, version, heads
}

// Eight associates take the heads of one offer of three at the same time, 200 rounds, on a published roster. The roster decides in
// turn, under the row of the schedule: three succeed and five meet an offer that is full, never a deadlock (40P01 would surface as
// another error), never more heads than offered, and after every round the three are on the roster, the offer is FILLED at
// version 5 and its heads in the table are the heads in the count.
func TestEightAssociatesRaceForThreeHeadsOfAnOffer(t *testing.T) {
	w := newFlexRacer(t)
	ref, shift := w.world(t)
	const actors, rounds = 8, 200
	who := make([]string, actors)
	for i := range who {
		who[i] = fmt.Sprintf("R%d", i)
		w.qualified(t, who[i])
	}
	for round := range rounds {
		id, err := w.offer(shift, "VET", 3)
		if err != nil {
			t.Fatalf("round %d: open: %v", round, err)
		}
		won, lost := w.race(t, round, id, who)
		if won != 3 || lost != actors-3 {
			t.Fatalf("round %d: %d won and %d lost, want 3 and %d", round, won, lost, actors-3)
		}
		heads := w.assertFilled(t, round, id, ref, shift)
		for _, h := range heads { // the next round starts from the same roster
			if err := w.unassignPick(ref, h, shift); err != nil {
				t.Fatal(err)
			}
		}
	}
	// FlexOfferOpened once, FlexOfferAccepted three times and FlexOfferClosed once for each round
	names := w.sink.names(t)
	count := func(n string) int {
		return len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != n }))
	}
	if count("FlexOfferOpened") != rounds || count("FlexOfferAccepted") != 3*rounds || count("FlexOfferClosed") != rounds {
		t.Fatalf("events: %d opened, %d accepted, %d closed", count("FlexOfferOpened"), count("FlexOfferAccepted"), count("FlexOfferClosed"))
	}
}

// race has every associate of the list ask for a head of the offer at the same time and returns how many got one and how many met
// an offer that was full; any other answer, a deadlock among them, fails the test.
func (w *flexRacer) race(t *testing.T, round int, id string, who []string) (won, lost int) {
	var mu sync.Mutex
	fanOut(len(who), func(i int) {
		_, err := w.flex.AcceptFlexOffer(context.Background(), id, who[i])
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			won++
		case errors.Is(err, flex.ErrIllegalTransition):
			lost++
		default:
			t.Errorf("round %d actor %d: %v", round, i, err)
		}
	})
	if t.Failed() {
		t.FailNow()
	}
	return won, lost
}

// assertFilled holds the stored offer and the roster to what a full offer of three heads leaves behind and returns the heads.
func (w *flexRacer) assertFilled(t *testing.T, round int, id string, ref usecases.ScheduleRef, shift string) []string {
	t.Helper()
	state, why, offered, taken, version, heads := w.storedOffer(t, id)
	if got := fmt.Sprintf("%s %s %d %d %d %d", state, why, offered, taken, version, len(heads)); got != "FILLED FILLED 3 3 5 3" {
		t.Fatalf("round %d: stored %s %s %d/%d v%d %v", round, state, why, taken, offered, version, heads)
	}
	sc, err := w.schedules.GetSchedule(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	on := 0
	for _, a := range sc.Assignments {
		if a.ScheduledShiftId != shift || a.IntendedPath != "PICK" || a.AssociateId == "ANCHOR" {
			continue
		}
		on++
		if !slices.Contains(heads, a.AssociateId) {
			t.Fatalf("round %d: %s is on the roster without a head", round, a.AssociateId)
		}
	}
	if on != 3 {
		t.Fatalf("round %d: %d associates on the roster, want 3", round, on)
	}
	return heads
}

// An offer and every change of the coverage race: acceptances, an assignment and an unassignment by a planner, a labour plan, a
// withdrawal and a second offer of the key, 150 rounds. The offer rows are the last of the locks, so none of them can wait in a
// circle with the rows of the schedule, the associates and the coverage: no 40P01. After every round: the heads taken are at most the
// heads offered, the heads of the table are the count, every associate with a head is on the roster, at most one offer of the key is
// OPEN, and an OPEN offer stands over a gap that is open.
func TestAnOfferAndEveryChangeOfTheCoverageNeverDeadlockOrLeaveAStaleOffer(t *testing.T) {
	w := newFlexRacer(t)
	ref, shift := w.world(t)
	pool := []string{"P0", "P1", "P2", "P3", "P4", "P5"}
	for _, p := range pool {
		w.qualified(t, p)
	}
	const rounds = 150
	for round := range rounds {
		if err := w.plan(shift, 6); err != nil {
			t.Fatal(err)
		}
		earlier := w.offerIds(t) // the offers of the rounds before: the roster they stood over is gone
		id, err := w.offer(shift, "VET", 1+round%4)
		if err != nil {
			t.Fatalf("round %d: open: %v", round, err)
		}
		actors := w.actors(round, id, ref, shift, pool)
		fanOut(len(actors), func(i int) {
			if err := actors[i].do(); !flexOkIn(err, actors[i].allowed...) {
				t.Errorf("round %d %s: %v", round, actors[i].name, err)
			}
		})
		if t.Failed() {
			return
		}
		w.invariants(t, round, ref, shift, earlier)
		w.reset(t, ref, shift, pool)
	}
}

// actor is one of the requests that race an offer: what it does and the refusals that are a fair answer to it.
type actor struct {
	name    string
	do      func() error
	allowed []error
}

// actors are eleven requests at once: three acceptances, two assignments and an unassignment by a planner, two labour plans, the
// withdrawal of the offer and two more offers of the key.
func (w *flexRacer) actors(round int, id string, ref usecases.ScheduleRef, shift string, pool []string) []actor {
	ctx := context.Background()
	accept := func(i int) actor {
		return actor{fmt.Sprintf("accept %d", i), func() error { _, err := w.flex.AcceptFlexOffer(ctx, id, pool[i]); return err }, []error{flex.ErrIllegalTransition, schedule.ErrAlreadyAssigned}}
	}
	assign := func(i int) actor {
		return actor{fmt.Sprintf("assign %d", i), func() error { return w.assignPick(ref, pool[i], shift) }, []error{schedule.ErrAlreadyAssigned}}
	}
	plan := func(i int) actor {
		return actor{"plan", func() error { return w.plan(shift, 2+(i+round)%5) }, nil}
	}
	second := actor{"second offer", func() error { _, err := w.offer(shift, "VET", 1); return err }, []error{flex.ErrOpenOfferExists, flex.ErrNoGap, flex.ErrHeadsAboveCap}}
	return []actor{
		accept(0), accept(1), accept(2), assign(3), assign(4),
		{"unassign", func() error { return w.unassignPick(ref, pool[3], shift) }, []error{schedule.ErrNotAssigned}},
		plan(6), plan(7),
		{"withdraw", func() error { _, err := w.flex.CloseFlexOffer(ctx, id); return err }, []error{flex.ErrIllegalTransition}},
		second, second,
	}
}

// reset takes every associate of the pool off the roster and ends every offer, so the next round starts from the same ground.
func (w *flexRacer) reset(t *testing.T, ref usecases.ScheduleRef, shift string, pool []string) {
	t.Helper()
	ctx := context.Background()
	for _, p := range pool {
		if err := w.unassignPick(ref, p, shift); err != nil && !errors.Is(err, schedule.ErrNotAssigned) {
			t.Fatal(err)
		}
	}
	rows, err := w.pool.Query(ctx, `SELECT id::text FROM flex_offers WHERE state = 'OPEN'`)
	if err != nil {
		t.Fatal(err)
	}
	var open []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			t.Fatal(err)
		}
		open = append(open, o)
	}
	rows.Close()
	for _, o := range open {
		if _, err := w.flex.CloseFlexOffer(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
}

// offerIds is the set of the ids of every offer stored.
func (w *flexRacer) offerIds(t *testing.T) map[string]bool {
	t.Helper()
	rows, err := w.pool.Query(context.Background(), `SELECT id::text FROM flex_offers`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// invariants reads everything stored and fails on an offer that breaks one of the rules of the aggregate or that the coverage no
// longer supports.
func (w *flexRacer) invariants(t *testing.T, round int, ref usecases.ScheduleRef, shift string, earlier map[string]bool) {
	t.Helper()
	ctx := context.Background()
	sc, err := w.schedules.GetSchedule(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	published := map[string]bool{}
	for _, a := range sc.Assignments {
		if a.ScheduledShiftId == shift && a.IntendedPath == "PICK" {
			published[a.AssociateId] = true
		}
	}
	var required int
	if err := w.pool.QueryRow(ctx, `SELECT required_heads FROM coverage WHERE scheduled_shift_id = $1::uuid AND path_id = 'PICK'`, shift).Scan(&required); err != nil {
		t.Fatal(err)
	}
	rows, err := w.pool.Query(ctx, `SELECT id::text, state, heads_offered FROM flex_offers`)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id, state string
		offered   int
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.state, &r.offered); err != nil {
			t.Fatal(err)
		}
		all = append(all, r)
	}
	rows.Close()
	open := 0
	for _, r := range all {
		if earlier[r.id] { // reset took its heads off the roster at the end of its round; it is not what this round did
			continue
		}
		w.assertHeads(t, round, r.id, r.offered, published)
		if r.state != "OPEN" {
			continue
		}
		open++
		if gap := required - len(published); gap <= 0 {
			t.Fatalf("round %d: offer %s is OPEN over a gap of %d (%d required, %d published)", round, r.id, gap, required, len(published))
		}
	}
	if open > 1 {
		t.Fatalf("round %d: %d OPEN offers of one shift and path", round, open)
	}
}

// assertHeads holds one offer to the rules of its heads: the count is the table, never above the heads offered, and everyone with a
// head is on the roster.
func (w *flexRacer) assertHeads(t *testing.T, round int, id string, offered int, published map[string]bool) {
	t.Helper()
	_, _, _, taken, _, heads := w.storedOffer(t, id)
	if taken > offered || len(heads) != taken {
		t.Fatalf("round %d: offer %s holds %d heads in the count and %d in the table of %d offered", round, id, taken, len(heads), offered)
	}
	for _, h := range heads {
		if !published[h] {
			t.Fatalf("round %d: %s took a head of %s and is not on the roster", round, h, id)
		}
	}
}

// The offer rows are the last of the locks: an assignment by a planner holds the row of the schedule and the row of the coverage
// before it waits for the row of an offer that another session holds, and the withdrawal of an offer takes that row and no other, so
// it is never blocked by the rows the others hold.
func TestTheOfferRowIsTheLastLockOfAnAssignmentAndTheOnlyOneOfAWithdrawal(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	ref, shift := w.world(t)
	w.qualified(t, "L1")
	id, err := w.offer(shift, "VET", 2)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	var holderPid int
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holderPid); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, `SELECT 1 FROM flex_offers WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- w.assignPick(ref, "L1", shift) }()
	w.waitForTheWaiterOnAnOffer(t, holderPid)
	// by now the assignment holds the row of the schedule and the row of the coverage: nobody else can take them
	w.assertHeldByTheWaiter(t, "the schedule row", `SELECT 1 FROM work_schedules WHERE site = 'WH1' AND from_date = '2026-12-21' FOR UPDATE NOWAIT`)
	w.assertHeldByTheWaiter(t, "the coverage row", fmt.Sprintf(`SELECT 1 FROM coverage WHERE scheduled_shift_id = '%s'::uuid AND path_id = 'PICK' FOR UPDATE NOWAIT`, shift))
	// the withdrawal of an offer holds no other lock: with the schedule and coverage rows held by the waiter it still takes the row
	// of another offer at once
	other := w.shift(t, "2026-12-29", "2026-12-29T08:00:00Z", "2026-12-29T16:00:00Z")
	if err := w.plan(other, 3); err != nil {
		t.Fatal(err)
	}
	otherOffer, err := w.offer(other, "VET", 1)
	if err != nil {
		t.Fatal(err)
	}
	withdrawn := make(chan error, 1)
	go func() { _, err := w.flex.CloseFlexOffer(ctx, otherOffer); withdrawn <- err }()
	select {
	case err := <-withdrawn:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the withdrawal of an offer waited for the locks of an assignment")
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if state, _, _, _, _, _ := w.storedOffer(t, id); state != "OPEN" {
		t.Fatalf("offer = %s", state)
	}
}

// waitForTheWaiterOnAnOffer polls the activity table until a session other than the holder waits on a lock of the flex offers.
func (w *flexRacer) waitForTheWaiterOnAnOffer(t *testing.T, holderPid int) {
	t.Helper()
	w.waitForAWaiterOn(t, "flex_offers", holderPid)
}

// waitForAWaiterOn polls the activity table until a session other than the holder waits on a lock in a statement that names the table.
func (w *flexRacer) waitForAWaiterOn(t *testing.T, table string, holderPid int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var waiter int
		err := w.pool.QueryRow(context.Background(), `SELECT pid FROM pg_stat_activity WHERE datname = current_database() AND pid <> $1 AND wait_event_type = 'Lock' AND query ILIKE '%' || $2 || '%' LIMIT 1`, holderPid, table).Scan(&waiter)
		if err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond) // polling the activity table for the waiter, not waiting for a loop to start
	}
	t.Fatalf("nobody ever waited for a lock on %s", table)
}

// waitForAnyWaiter polls the activity table until a session other than the holder waits on a lock.
func (w *flexRacer) waitForAnyWaiter(t *testing.T, holderPid int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var waiter int
		err := w.pool.QueryRow(context.Background(), `SELECT pid FROM pg_stat_activity WHERE datname = current_database() AND pid <> $1 AND wait_event_type = 'Lock' LIMIT 1`, holderPid).Scan(&waiter)
		if err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond) // polling the activity table for the waiter, not waiting for a loop to start
	}
	t.Fatal("nobody ever waited for a lock")
}

// holdScheduleRow locks the row of the roster of the world in a transaction of its own and returns the pid of that session and the
// function that ends the transaction.
func (w *flexRacer) holdScheduleRow(t *testing.T) (pid int, release func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM work_schedules WHERE site = 'WH1' AND from_date = '2026-12-21' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	return pid, func() { _ = tx.Rollback(ctx) }
}

// assertHeldByTheWaiter fails the test unless another session cannot take the row the statement locks at once (SQLSTATE 55P03).
func (w *flexRacer) assertHeldByTheWaiter(t *testing.T, name, sql string) {
	t.Helper()
	ctx := context.Background()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, sql)
	_ = tx.Rollback(ctx)
	if err == nil || !strings.Contains(err.Error(), "55P03") {
		t.Errorf("%s is not held by the assignment that waits for the offer: %v", name, err)
	}
}

// A cancelled shift closes the offers of every path in the unit of the cancellation, racing acceptances: every acceptance is
// served or refused as closed, and the offers are SHIFT_CANCELLED or FILLED, never open.
func TestCancellingAShiftRacingAcceptancesLeavesNoOpenOffer(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	ref, shift := w.world(t)
	who := []string{"C0", "C1", "C2", "C3"}
	for _, p := range who {
		w.qualified(t, p)
	}
	id, err := w.offer(shift, "VET", 3)
	if err != nil {
		t.Fatal(err)
	}
	fanOut(len(who)+1, func(i int) {
		if i == len(who) {
			if _, err := w.calendar.CancelShift(ctx, shift, "WEATHER"); err != nil {
				t.Errorf("cancel: %v", err)
			}
			return
		}
		_, err := w.flex.AcceptFlexOffer(ctx, id, who[i])
		if !flexOkIn(err, flex.ErrIllegalTransition, schedule.ErrShiftNotSchedulable) {
			t.Errorf("accept %d: %v", i, err)
		}
	})
	state, why, _, taken, _, _ := w.storedOffer(t, id)
	if state == "OPEN" || (state == "CLOSED" && why != "SHIFT_CANCELLED") {
		t.Fatalf("offer = %s %s with %d heads", state, why, taken)
	}
	_ = ref
}

// A publication sends a fixed number of statements however many assignments it holds, and the closer adds a fixed number to it:
// publishing 5000 assignments of one path with an open offer on the key sends the statements of a publication without flex
// offers plus a handful (one read of the open offers of every key, one of the coverage, the save of the closed offer), not one
// for each assignment. Counted on the work done, never on the clock.
func TestPublishingFiveThousandAssignmentsWithAnOpenOfferAddsAFixedNumberOfStatements(t *testing.T) {
	pool, counter := countingPool(t)
	w := newFlexRacerOn(t, &racer{rosterWired: newRosterWiredOn(t, pool, nil)})
	ctx := context.Background()
	ref := w.bigPublication(t, "WH1")
	if _, err := w.pool.Exec(ctx, `UPDATE work_schedule_assignments SET intended_path = 'PICK' WHERE site = 'WH1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until) SELECT associate_id, 'PICK', DATE '2026-01-01', NULL FROM work_profiles WHERE home_site = 'WH1'`); err != nil {
		t.Fatal(err)
	}
	var shift string
	if err := w.pool.QueryRow(ctx, `SELECT scheduled_shift_id::text FROM work_schedule_assignments WHERE site = 'WH1' LIMIT 1`).Scan(&shift); err != nil {
		t.Fatal(err)
	}
	// a plan that wants more than the roster holds, so the publication leaves a gap open and the offer stands
	if err := w.plan(shift, bigRosterSize+10); err != nil {
		t.Fatal(err)
	}
	// no roster is published yet, so the whole plan is the gap and the offer opens over it
	id, err := w.offer(shift, "VET", 1)
	if err != nil {
		t.Fatal(err)
	}
	counter.n.Store(0)
	if _, err := w.sched.PublishSchedule(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if state, _, _, _, _, _ := w.storedOffer(t, id); state != "OPEN" {
		t.Fatalf("the offer is %s: the publication left a gap of 10", state)
	}
	got := counter.n.Load()
	t.Logf("publishing %d assignments with the closer wired sent %d statements", bigRosterSize, got)
	if want := int64(publicationStatements + publicationStatementSlack + flexPublicationStatements); got > want {
		t.Fatalf("publishing %d assignments sent %d statements, more than the %d + %d + %d of the head: a statement for each assignment or each key?", bigRosterSize, got, publicationStatements, publicationStatementSlack, flexPublicationStatements)
	}
}

// flexPublicationStatements is what the closer may add to a publication: the read of the open offers of the keys, the read of the
// coverage of the offers found and the save of each that closed; none for each assignment.
const flexPublicationStatements = 6

// Opening an offer reads the coverage row in SHARE mode and holds it to the end of the unit of work: while the unit is open the row
// cannot be taken FOR UPDATE (a recompute of the row waits for the offer), and once it has ended the row is free again.
func TestShareCoverageHoldsTheRowUntilTheUnitOfWorkEnds(t *testing.T) {
	w := newFlexRacer(t)
	_, shift := w.world(t)
	repo := postgres.NewFlexOfferRepo(w.pool)
	uow := watched(t, w.pool)
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var cov flex.Coverage
	go func() {
		done <- uow.Do(context.Background(), func(ctx context.Context) error {
			var err error
			cov, err = repo.ShareCoverage(ctx, flex.Key{Shift: shared.ScheduledShiftId(shift), Path: "PICK"})
			close(held)
			<-release
			return err
		})
	}()
	<-held
	lock := fmt.Sprintf(`SELECT 1 FROM coverage WHERE scheduled_shift_id = '%s'::uuid AND path_id = 'PICK' FOR UPDATE NOWAIT`, shift)
	w.assertHeldByTheWaiter(t, "the coverage row of the offer being opened", lock)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !cov.Known || cov.Required != 6 || cov.Published != 1 {
		t.Fatalf("coverage = %+v, want 6 required and 1 published", cov)
	}
	tx, err := w.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(context.Background(), lock); err != nil {
		t.Fatalf("the row is still held after the unit of work ended: %v", err)
	}
}

// An acceptance reads the offer again once it holds the row of the schedule: an offer withdrawn while the acceptance waited for
// the row is refused as closed before the roster is touched, never accepted on what was read before the wait (the last step would
// refuse it too, but only after an assignment that is then rolled back).
func TestAnAcceptanceReadsTheOfferAgainAfterTheRowOfTheSchedule(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	w.qualified(t, "L1")
	id, err := w.offer(shift, "VET", 2)
	if err != nil {
		t.Fatal(err)
	}
	assigned := &assignmentCounter{}
	w.sched.Observer = assigned
	pid, release := w.holdScheduleRow(t)
	defer release()
	done := make(chan error, 1)
	go func() { _, err := w.flex.AcceptFlexOffer(ctx, id, "L1"); done <- err }()
	w.waitForAWaiterOn(t, "work_schedules", pid)
	if _, err := w.flex.CloseFlexOffer(ctx, id); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-done; !errors.Is(err, flex.ErrIllegalTransition) {
		t.Fatalf("an acceptance of an offer withdrawn while it waited = %v, want %v", err, flex.ErrIllegalTransition)
	}
	if n := assigned.n.Load(); n != 0 {
		t.Fatalf("the roster was asked for %d assignments before the acceptance learned the offer had ended", n)
	}
	if state, why, _, taken, _, _ := w.storedOffer(t, id); fmt.Sprintf("%s %d", state, taken) != "CLOSED 0" || why != "WITHDRAWN" {
		t.Fatalf("offer = %s %s with %d heads", state, why, taken)
	}
}

// A replay takes no lock of the roster: an associate who holds a head gets the offer back while the row of the schedule is held by
// another session.
func TestAReplayTakesNoLockOfTheRoster(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	w.qualified(t, "L1")
	id, err := w.offer(shift, "VET", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.flex.AcceptFlexOffer(ctx, id, "L1"); err != nil {
		t.Fatal(err)
	}
	_, release := w.holdScheduleRow(t)
	defer release()
	type answer struct {
		replayed bool
		err      error
	}
	got := make(chan answer, 1)
	go func() { v, err := w.flex.AcceptFlexOffer(ctx, id, "L1"); got <- answer{v.Replayed, err} }()
	select {
	case a := <-got:
		if a.err != nil || !a.replayed {
			t.Fatalf("replay = %+v", a)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a replay waited for the row of the schedule")
	}
}

// The withdrawal of an offer locks the row of the offer and reads it after the lock: an acceptance that committed while the
// withdrawal waited is part of what it closes, and the withdrawal is not a conflict.
func TestAWithdrawalReadsTheOfferAfterItsRowIsFree(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	id, err := w.offer(shift, "VET", 2)
	if err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewFlexOfferRepo(w.pool)
	uow := watched(t, w.pool)
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- uow.Do(ctx, func(ctx context.Context) error {
			o, err := repo.GetForUpdate(ctx, flex.Id(id))
			if err != nil {
				return err
			}
			if _, err := o.Accept("H1", now); err != nil {
				return err
			}
			if err := repo.Save(ctx, o, 1); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	withdrawn := make(chan error, 1)
	go func() { _, err := w.flex.CloseFlexOffer(ctx, id); withdrawn <- err }()
	w.waitForAWaiterOn(t, "flex_offers", 0)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-withdrawn; err != nil {
		t.Fatalf("the withdrawal after a head = %v", err)
	}
	if state, why, _, taken, version, _ := w.storedOffer(t, id); fmt.Sprintf("%s %d %d", state, taken, version) != "CLOSED 1 3" || why != "WITHDRAWN" {
		t.Fatalf("offer = %s %s with %d heads at %d", state, why, taken, version)
	}
}

// assignmentCounter counts the assignments the roster was asked for.
type assignmentCounter struct{ n atomic.Int32 }

func (c *assignmentCounter) AssociateAssigned(context.Context, error) { c.n.Add(1) }
func (c *assignmentCounter) SchedulePublished(context.Context, error) {}
