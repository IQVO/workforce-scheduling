package usecases_test

// A brute-force oracle for the flex offers: random sequences of labour plans, assignments, unassignments, offers, acceptances,
// withdrawals and a cancelled shift, over two shifts, one path and six associates. The model below keeps its own plan, roster
// and offers and predicts every outcome the spec fixes (ADR 0019): a VET opens only over a gap and holds at most the gap, a VTO
// only over a surplus, an acceptance of a VET is an assignment and one of a VTO an unassignment, the heads never exceed the
// offer, one associate holds one head, the last head fills the offer, and an offer that no longer stands is closed by the very
// change of the coverage that took the ground from it. After EVERY operation the whole stored state (every offer, the roster,
// the coverage rows) is read back and compared with the model, and the events the operation raised are compared with the ones
// the model predicts, so a refused but applied, or an applied but not stored, change is caught.
//
// Run more: FLEX_SEQS=200000 go test ./internal/application/usecases -run TestFlexOracle -count=1

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

var oracleWho = []string{"A1", "A2", "A3", "A4", "A5", "A6"}

type mOffer struct {
	id       string
	shift    string
	kind     string
	heads    int
	accepted []string
	state    string
	closeWhy string
	version  int64
	closes   time.Time
}

type mModel struct {
	required  map[string]int      // shift -> heads the plan requires; absent: no plan
	planVer   int64               // the version of the last plan delivered
	on        map[string][]string // shift -> associates on the published roster, for the path
	offers    []*mOffer
	cancelled map[string]bool
	timeOff   map[[2]string]string // (associate, shift) -> id of the approved request that keeps the associate off that day
	events    []string             // names of the flex events expected so far
	stats     *oracleStats
	win       map[string][2]time.Time // shift -> its window as the calendar holds it now
	orig      map[string][2]time.Time // shift -> the window it was declared with
}

func (m *mModel) published(shift string) int { return len(m.on[shift]) }

func (m *mModel) gap(shift string) int {
	r, ok := m.required[shift]
	if !ok || m.cancelled[shift] {
		return 0
	}
	return max(0, r-m.published(shift))
}

func (m *mModel) surplus(shift string) int {
	r, ok := m.required[shift]
	if !ok || m.cancelled[shift] {
		return 0
	}
	return max(0, m.published(shift)-r)
}

func (m *mModel) open(shift string) *mOffer {
	for _, o := range m.offers {
		if o.shift == shift && o.state == "OPEN" {
			return o
		}
	}
	return nil
}

func (m *mModel) has(shift, who string) bool { return slices.Contains(m.on[shift], who) }

// settle closes every open offer the coverage no longer supports, as the unit of work of the change does.
func (m *mModel) settle() {
	for _, o := range m.offers {
		if o.state != "OPEN" {
			continue
		}
		switch {
		case m.cancelled[o.shift]:
			o.state, o.closeWhy = "CLOSED", "SHIFT_CANCELLED"
			m.stats.cancelledShift++
		case o.kind == "VET" && m.gap(o.shift) == 0:
			o.state, o.closeWhy = "CLOSED", "GAP_CLOSED"
			m.stats.gap++
		case o.kind == "VTO" && m.surplus(o.shift) == 0:
			o.state, o.closeWhy = "CLOSED", "SURPLUS_GONE"
			m.stats.surplus++
		default:
			continue
		}
		o.version++
		m.events = append(m.events, "FlexOfferClosed")
	}
}

// oracleStats counts what the sequences reached, so a run that never opened or filled an offer cannot pass for a proof.
type oracleStats struct{ opened, vet, vto, accepted, filled, gap, surplus, cancelledShift, withdrawn, replays, timeOffApproved, timeOffRefusedApproval, timeOffRefused, rescheduled int }

type oracle struct {
	off *usecases.TimeOffService
	st  *oracleStats
	t   *testing.T
	f   *fenv
	m   *mModel
	rng *rand.Rand
	log []string
}

func (o *oracle) fail(format string, a ...any) {
	o.t.Helper()
	o.t.Fatalf("%s\nops: %s", fmt.Sprintf(format, a...), strings.Join(o.log, " | "))
}

func (o *oracle) shifts() []string { return []string{o.f.sh["mon"], o.f.sh["tue"]} }

func (o *oracle) pickShift() string { return o.shifts()[o.rng.Intn(2)] }

func (o *oracle) pickWho() string { return oracleWho[o.rng.Intn(len(oracleWho))] }

func (o *oracle) pickOffer() *mOffer {
	if len(o.m.offers) == 0 {
		return nil
	}
	return o.m.offers[o.rng.Intn(len(o.m.offers))]
}

func setupOracle(t *testing.T, seed int64, st *oracleStats) *oracle {
	f := newFlexEnv(t)
	for _, w := range oracleWho[4:] {
		f.person(w, "WH1")
		f.qualify(w, "PICK", "2026-01-01", "")
	}
	o := &oracle{t: t, f: f, st: st, off: usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: f.store.TimeOff(), Roster: f.store.Roster(), UoW: f.store, Clock: f.clock, Ids: memory.NewSeqIds(), Events: f.store}), rng: rand.New(rand.NewSource(seed)), m: &mModel{required: map[string]int{}, on: map[string][]string{}, cancelled: map[string]bool{}, timeOff: map[[2]string]string{}, stats: st, win: map[string][2]time.Time{}, orig: map[string][2]time.Time{}}}
	for _, id := range []string{f.sh["mon"], f.sh["tue"]} {
		sh, err := f.store.Shifts().Get(context.Background(), shared.ScheduledShiftId(id))
		if err != nil {
			t.Fatal(err)
		}
		o.m.win[id] = [2]time.Time{sh.Window().Start, sh.Window().End}
		o.m.orig[id] = o.m.win[id]
	}
	// the roster is published with A1 on the Monday and A2 on the Tuesday
	f.published(f.sh["mon"], "A1")
	o.m.on[f.sh["mon"]] = []string{"A1"}
	if _, err := f.assign(ref, "A2", f.sh["tue"], "PICK"); err != nil {
		t.Fatal(err)
	}
	o.m.on[f.sh["tue"]] = []string{"A2"}
	return o
}

func (o *oracle) step() {
	switch op := o.rng.Intn(14); {
	case op >= 12:
		o.rescheduleShift()
	case op >= 10:
		o.timeOffOp()
	case op < 2:
		o.plan()
	case op < 4:
		o.assign()
	case op < 5:
		o.unassign()
	case op < 7:
		o.openOffer()
	case op < 9:
		o.acceptOffer()
	default:
		if o.rng.Intn(4) == 0 {
			o.cancelShift()
		} else {
			o.withdraw()
		}
	}
	o.check()
}

func (o *oracle) plan() {
	shift, heads := o.pickShift(), o.rng.Intn(6)
	o.log = append(o.log, fmt.Sprintf("plan(%s,%d)", short(o.f, shift), heads))
	o.m.planVer++
	req := planFor(shift, "PICK", heads, o.m.planVer)
	req.Key.ShiftId = "SHIFT-" + shift
	rec := &usecases.RecordLabourRequirement{Requirements: o.f.store.Requirements(), Consumed: o.f.store.ConsumedEvents(), Coverage: o.f.store.Coverage(), UoW: o.f.store, Clock: o.f.clock, Events: o.f.store, Flex: o.f.closer}
	if _, err := rec.Execute(context.Background(), fmt.Sprintf("oracle-%d", o.m.planVer), req); err != nil {
		o.fail("plan: %v", err)
	}
	o.m.required[shift] = heads
	o.m.settle()
}

func (o *oracle) assign() {
	shift, who := o.pickShift(), o.pickWho()
	o.log = append(o.log, fmt.Sprintf("assign(%s,%s)", who, short(o.f, shift)))
	_, err := o.f.assign(ref, who, shift, "PICK")
	switch {
	case o.m.has(shift, who):
		if !errors.Is(err, schedule.ErrAlreadyAssigned) {
			o.fail("a second assignment: %v", err)
		}
	case o.m.cancelled[shift]:
		if !errors.Is(err, schedule.ErrShiftNotSchedulable) {
			o.fail("assign on a cancelled shift: %v", err)
		}
	case o.m.timeOff[[2]string{who, shift}] != "":
		if !errors.Is(err, schedule.ErrAssignmentInsideTimeOff) {
			o.fail("assign inside approved time off: %v", err)
		}
	default:
		if err != nil {
			o.fail("assign %s: %v", who, err)
		}
		o.m.on[shift] = append(o.m.on[shift], who)
		o.m.settle()
	}
}

func (o *oracle) unassign() {
	shift, who := o.pickShift(), o.pickWho()
	o.log = append(o.log, fmt.Sprintf("unassign(%s,%s)", who, short(o.f, shift)))
	_, err := o.f.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: who, ScheduledShiftId: shift})
	if !o.m.has(shift, who) {
		if !errors.Is(err, schedule.ErrNotAssigned) {
			o.fail("unassign of nobody: %v", err)
		}
		return
	}
	if err != nil {
		o.fail("unassign %s: %v", who, err)
	}
	o.m.on[shift] = slices.DeleteFunc(slices.Clone(o.m.on[shift]), func(s string) bool { return s == who })
	o.m.settle()
}

func (o *oracle) openOffer() {
	shift, kind := o.pickShift(), []string{"VET", "VTO"}[o.rng.Intn(2)]
	heads := 1 + o.rng.Intn(4)
	if g := map[string]int{"VET": o.m.gap(shift), "VTO": o.m.surplus(shift)}[kind]; g > 0 && o.rng.Intn(5) > 0 {
		heads = 1 + o.rng.Intn(g) // mostly an offer the ground allows, so the sequences reach the acceptances
	}
	o.log = append(o.log, fmt.Sprintf("open(%s,%s,%d)", kind, short(o.f, shift), heads))
	cmd := o.f.vet(shift, heads)
	if kind == "VTO" {
		cmd = o.f.vto(shift, heads)
	}
	closes := t0.Add(24 * time.Hour)
	if o.rng.Intn(3) > 0 { // mostly a window that runs to the bound of its kind, so that a reschedule can move the bound under it
		closes = o.m.win[shift][0]
		if kind == "VTO" {
			closes = o.m.win[shift][1]
		}
		cmd.ClosesAt = closes.Format(time.RFC3339)
	}
	want := o.openVerdict(shift, kind, heads)
	got, err := o.f.flex.OpenFlexOffer(context.Background(), cmd)
	if want != nil {
		if !errors.Is(err, want) {
			o.fail("an offer of %d heads (%s): %v, want %v", heads, kind, err, want)
		}
		return
	}
	if err != nil {
		o.fail("an offer over ground: %v", err)
	}
	o.st.opened++
	o.st.vet += map[bool]int{true: 1}[kind == "VET"]
	o.st.vto += map[bool]int{true: 1}[kind == "VTO"]
	o.m.offers = append(o.m.offers, &mOffer{id: got.Id, shift: shift, kind: kind, heads: heads, state: "OPEN", version: 1, closes: closes})
	o.m.events = append(o.m.events, "FlexOfferOpened")
}

// openVerdict is the model's answer to an offer: nil when the ground allows it, else the refusal, judged in the order the service
// judges: a cancelled shift, an offer that still stands on the key, no ground, heads above the ground.
func (o *oracle) openVerdict(shift, kind string, heads int) error {
	cover, none := o.m.gap(shift), flex.ErrNoGap
	if kind == "VTO" {
		cover, none = o.m.surplus(shift), flex.ErrNoSurplus
	}
	switch {
	case o.m.cancelled[shift]:
		return flex.ErrShiftCancelled
	case o.m.open(shift) != nil:
		return flex.ErrOpenOfferExists
	case !o.coverageKnown(shift) || cover == 0:
		return none
	case heads > cover:
		return flex.ErrHeadsAboveCap
	}
	return nil
}

func (o *oracle) coverageKnown(shift string) bool { _, ok := o.m.required[shift]; return ok }

func (o *oracle) acceptOffer() {
	off := o.pickOffer()
	if off == nil {
		return
	}
	who := o.pickWho()
	o.log = append(o.log, fmt.Sprintf("accept(%s,%s)", who, off.id[len(off.id)-4:]))
	got, err := o.f.accept(off.id, who)
	if slices.Contains(off.accepted, who) {
		o.st.replays++
		if err != nil || !got.Replayed || got.HeadsAccepted != len(off.accepted) || got.Version != off.version {
			o.fail("a replay: %+v, %v", got, err)
		}
		return
	}
	if want := o.acceptVerdict(off, who); want != nil {
		if !errors.Is(err, want) {
			o.fail("%s acceptance of an offer that is %s: %v, want %v", off.kind, off.state, err, want)
		}
		if want == schedule.ErrAssignmentInsideTimeOff {
			o.st.timeOffRefused++
		}
		return
	}
	if err != nil {
		o.fail("%s acceptance: %v", off.kind, err)
	}
	o.applyAcceptance(off, who)
}

// acceptVerdict is the model's answer to an acceptance that is not a replay: nil when it takes a head, else the refusal. A VET
// passes the rules of the roster, so one already on the shift or inside approved time off is refused as an assignment would be; a
// VTO needs the associate to be on the shift.
func (o *oracle) acceptVerdict(off *mOffer, who string) error {
	if off.kind == "VET" && o.m.cancelled[off.shift] && off.state == "OPEN" {
		o.fail("the model keeps a VET open on a cancelled shift")
	}
	switch {
	case off.state != "OPEN":
		return flex.ErrIllegalTransition
	case off.kind == "VET" && o.m.has(off.shift, who):
		return schedule.ErrAlreadyAssigned
	case off.kind == "VET" && o.m.timeOff[[2]string{who, off.shift}] != "":
		return schedule.ErrAssignmentInsideTimeOff
	case off.kind == "VTO" && !o.m.has(off.shift, who):
		return flex.ErrNotScheduled
	}
	return nil
}

// applyAcceptance moves the model: the roster, the head, and the fill when it was the last.
func (o *oracle) applyAcceptance(off *mOffer, who string) {
	if off.kind == "VET" {
		o.m.on[off.shift] = append(o.m.on[off.shift], who)
	} else {
		o.m.on[off.shift] = slices.DeleteFunc(slices.Clone(o.m.on[off.shift]), func(s string) bool { return s == who })
	}
	o.st.accepted++
	off.accepted = append(off.accepted, who)
	off.version++
	o.m.events = append(o.m.events, "FlexOfferAccepted")
	if len(off.accepted) == off.heads {
		o.st.filled++
		off.state, off.closeWhy = "FILLED", "FILLED"
		off.version++
		o.m.events = append(o.m.events, "FlexOfferClosed")
	}
	o.m.settle()
}

func (o *oracle) withdraw() {
	off := o.pickOffer()
	if off == nil {
		return
	}
	o.log = append(o.log, "withdraw("+off.id[len(off.id)-4:]+")")
	_, err := o.f.flex.CloseFlexOffer(context.Background(), off.id)
	if off.state != "OPEN" {
		if !errors.Is(err, flex.ErrIllegalTransition) {
			o.fail("closing an offer that is %s: %v", off.state, err)
		}
		return
	}
	if err != nil {
		o.fail("withdraw: %v", err)
	}
	o.st.withdrawn++
	off.state, off.closeWhy = "CLOSED", "WITHDRAWN"
	off.version++
	o.m.events = append(o.m.events, "FlexOfferClosed")
}

// timeOffOp asks for the whole day of a shift off for an associate and approves it, or cancels an approved request. The approval is
// refused whole while the associate is on the published roster that day (ADR 0018); a time off that stands makes the VET acceptance
// of the associate, and a planner's assignment, refused as inside time off.
func (o *oracle) timeOffOp() {
	shift, who := o.pickShift(), o.pickWho()
	key := [2]string{who, shift}
	day := map[string]string{o.f.sh["mon"]: "2026-12-28", o.f.sh["tue"]: "2026-12-29"}[shift]
	if id := o.m.timeOff[key]; id != "" {
		o.log = append(o.log, fmt.Sprintf("canceltimeoff(%s,%s)", who, short(o.f, shift)))
		if _, err := o.off.CancelTimeOff(context.Background(), id); err != nil {
			o.fail("cancel time off: %v", err)
		}
		delete(o.m.timeOff, key)
		return
	}
	o.log = append(o.log, fmt.Sprintf("timeoff(%s,%s)", who, short(o.f, shift)))
	req, err := o.off.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: who, Reason: "OTHER", Zone: "UTC", FromDate: day, ToDate: day})
	if err != nil {
		o.fail("request time off: %v", err)
	}
	_, err = o.off.ApproveTimeOff(context.Background(), req.Id)
	if o.m.has(shift, who) {
		if !errors.Is(err, timeoff.ErrOverlapsSchedule) {
			o.fail("approving time off over a published assignment: %v", err)
		}
		o.st.timeOffRefusedApproval++
		return
	}
	if err != nil {
		o.fail("approve time off: %v", err)
	}
	o.st.timeOffApproved++
	o.m.timeOff[key] = req.Id
}

func (o *oracle) cancelShift() {
	shift := o.pickShift()
	o.log = append(o.log, "cancel("+short(o.f, shift)+")")
	_, err := o.f.cal.CancelShift(context.Background(), shift, "WEATHER")
	if o.m.cancelled[shift] {
		if err == nil {
			o.fail("cancelling a shift twice was accepted")
		}
		return
	}
	if err != nil {
		o.fail("cancel: %v", err)
	}
	o.m.cancelled[shift] = true
	o.m.settle()
}

// rescheduleShift moves a shift within its day: an open offer whose window ends after the new bound (the start for a VET, the end
// for a VTO) is closed SHIFT_RESCHEDULED by the same unit of work, and one that ends by it stands.
func (o *oracle) rescheduleShift() {
	shift := o.pickShift()
	w := o.m.win[shift]
	orig := o.m.orig[shift] // the moves are made from the first window, so a shift never drifts away from its day
	start := orig[0].Add(time.Duration(o.rng.Intn(5)-2) * time.Hour)
	end := orig[1].Add(time.Duration(o.rng.Intn(3)-1) * time.Hour)
	o.log = append(o.log, fmt.Sprintf("reschedule(%s,%s,%s)", short(o.f, shift), start.Format("02T15:04"), end.Format("02T15:04")))
	_, err := o.f.cal.RescheduleShift(context.Background(), shift, usecases.WindowInput{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)}, nil)
	if o.m.cancelled[shift] {
		if err == nil {
			o.fail("rescheduling a cancelled shift was accepted")
		}
		return
	}
	if end.Sub(start) > 10*time.Hour || (start.Equal(w[0]) && end.Equal(w[1])) { // the site's longest shift, and no change at all
		if err == nil {
			o.fail("a shift of %v from %v was accepted", end.Sub(start), w)
		}
		return
	}
	if err != nil {
		o.fail("reschedule: %v", err)
	}
	o.m.win[shift] = [2]time.Time{start, end}
	for _, off := range o.m.offers {
		bound := start
		if off.kind == "VTO" {
			bound = end
		}
		if off.shift == shift && off.state == "OPEN" && off.closes.After(bound) {
			off.state, off.closeWhy = "CLOSED", "SHIFT_RESCHEDULED"
			off.version++
			o.m.events = append(o.m.events, "FlexOfferClosed")
			o.st.rescheduled++
		}
	}
}

func short(f *fenv, shift string) string {
	for k, v := range f.sh {
		if v == shift {
			return k
		}
	}
	return shift
}

// check reads the whole stored state back and compares it with the model.
func (o *oracle) check() {
	o.t.Helper()
	o.checkOffers()
	o.checkOneOpenOfferAndItsGround()
	o.checkRosterAndCoverage()
	if got := o.f.flexNames(); !slices.Equal(got, o.m.events) {
		o.fail("events %v, model %v", got, o.m.events)
	}
}

func (o *oracle) checkOffers() {
	for _, off := range o.m.offers {
		got, err := o.f.flex.GetFlexOffer(context.Background(), off.id)
		if err != nil {
			o.fail("read offer: %v", err)
		}
		var who []string
		for _, a := range got.Acceptances {
			who = append(who, a.AssociateId)
		}
		if got.State != off.state || got.CloseReason != off.closeWhy || got.Version != off.version || !slices.Equal(who, off.accepted) ||
			got.HeadsAccepted != len(off.accepted) || got.HeadsOffered != off.heads || got.HeadsAccepted > got.HeadsOffered {
			o.fail("offer %s stored %+v %v, model %+v", off.id, got.FlexOfferView, who, *off)
		}
		if (off.state == "OPEN") != (got.ClosedAt == "") {
			o.fail("offer %s closed_at = %q in state %s", off.id, got.ClosedAt, off.state)
		}
	}
}

// checkOneOpenOfferAndItsGround holds the model to the rule: at most one open offer of a shift, and none whose ground is gone.
func (o *oracle) checkOneOpenOfferAndItsGround() {
	open := map[string]int{}
	for _, off := range o.m.offers {
		if off.state != "OPEN" {
			continue
		}
		open[off.shift]++
		ground := map[string]int{"VET": o.m.gap(off.shift), "VTO": o.m.surplus(off.shift)}[off.kind]
		if open[off.shift] > 1 || ground == 0 {
			o.fail("model keeps an offer open on %s with %d open and a ground of %d: %+v", short(o.f, off.shift), open[off.shift], ground, *off)
		}
	}
}

func (o *oracle) checkRosterAndCoverage() {
	f := o.f
	sc, err := f.svc.GetSchedule(context.Background(), ref)
	if err != nil {
		o.fail("read roster: %v", err)
	}
	stored := map[string][]string{}
	for _, a := range sc.Assignments {
		if a.IntendedPath == "PICK" {
			stored[a.ScheduledShiftId] = append(stored[a.ScheduledShiftId], a.AssociateId)
		}
	}
	for _, s := range o.shifts() {
		a, b := slices.Clone(stored[s]), slices.Clone(o.m.on[s])
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			o.fail("roster of %s stored %v, model %v", short(f, s), a, b)
		}
		o.checkCoverage(s, len(b))
	}
}

func (o *oracle) checkCoverage(shift string, published int) {
	req, ok := o.m.required[shift]
	if !ok {
		return
	}
	row, err := o.f.store.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: "PICK"})
	if err != nil || row.Required != req || row.Published != published {
		o.fail("coverage of %s: %+v %v, model requires %d has %d", short(o.f, shift), row, err, req, published)
	}
}

func TestFlexOracle(t *testing.T) {
	seqs, steps := 150, 40
	if v, err := strconv.Atoi(os.Getenv("FLEX_SEQS")); err == nil && v > 0 {
		seqs = v
	}
	var st oracleStats
	for seed := int64(1); seed <= int64(seqs); seed++ {
		o := setupOracle(t, seed, &st)
		for range steps {
			o.step()
		}
	}
	t.Logf("%d sequences of %d steps: %+v", seqs, steps, st)
	if slices.Contains(st.reached(), 0) {
		t.Fatalf("the sequences never reached part of the state space: %+v", st)
	}
}

// reached lists how many times the sequences reached each part of the state space the oracle must cover.
func (s oracleStats) reached() []int {
	return []int{s.vet, s.vto, s.accepted, s.filled, s.gap, s.surplus, s.cancelledShift, s.withdrawn, s.replays, s.timeOffApproved, s.timeOffRefusedApproval, s.timeOffRefused, s.rescheduled}
}
