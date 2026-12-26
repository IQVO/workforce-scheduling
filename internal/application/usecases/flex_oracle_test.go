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
type oracleStats struct{ opened, vet, vto, accepted, filled, gap, surplus, cancelledShift, withdrawn, replays, timeOffApproved, timeOffRefusedApproval, timeOffRefused int }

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
	o := &oracle{t: t, f: f, st: st, off: usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: f.store.TimeOff(), Roster: f.store.Roster(), UoW: f.store, Clock: f.clock, Ids: memory.NewSeqIds(), Events: f.store}), rng: rand.New(rand.NewSource(seed)), m: &mModel{required: map[string]int{}, on: map[string][]string{}, cancelled: map[string]bool{}, timeOff: map[[2]string]string{}, stats: st}}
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
	switch op := o.rng.Intn(12); {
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
	got, err := o.f.flex.OpenFlexOffer(context.Background(), cmd)
	cover := o.m.gap(shift)
	want := flex.ErrNoGap
	if kind == "VTO" {
		cover, want = o.m.surplus(shift), flex.ErrNoSurplus
	}
	switch {
	case o.m.cancelled[shift]:
		if !errors.Is(err, flex.ErrShiftCancelled) {
			o.fail("an offer on a cancelled shift: %v", err)
		}
	case o.m.open(shift) != nil:
		// the key is judged first: an offer that still stands holds it whatever the coverage says of the new one
		if !errors.Is(err, flex.ErrOpenOfferExists) {
			o.fail("a second open offer: %v", err)
		}
	case !o.coverageKnown(shift) || cover == 0:
		if !errors.Is(err, want) {
			o.fail("an offer with no ground: %v, want %v", err, want)
		}
	case heads > cover:
		if !errors.Is(err, flex.ErrHeadsAboveCap) {
			o.fail("heads %d above the cap %d: %v", heads, cover, err)
		}
	default:
		if err != nil {
			o.fail("an offer over ground: %v", err)
		}
		o.st.opened++
		o.st.vet += map[bool]int{true: 1}[kind == "VET"]
		o.st.vto += map[bool]int{true: 1}[kind == "VTO"]
		o.m.offers = append(o.m.offers, &mOffer{id: got.Id, shift: shift, kind: kind, heads: heads, state: "OPEN", version: 1})
		o.m.events = append(o.m.events, "FlexOfferOpened")
	}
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
	held := slices.Contains(off.accepted, who)
	switch {
	case held:
		o.st.replays++
		if err != nil || !got.Replayed || got.HeadsAccepted != len(off.accepted) || got.Version != off.version {
			o.fail("a replay: %+v, %v", got, err)
		}
		return
	case off.state != "OPEN":
		if !errors.Is(err, flex.ErrIllegalTransition) {
			o.fail("an offer that is %s: %v", off.state, err)
		}
		return
	}
	shift := off.shift
	switch off.kind {
	case "VET":
		if o.m.has(shift, who) {
			if !errors.Is(err, schedule.ErrAlreadyAssigned) {
				o.fail("VET by one already on the shift: %v", err)
			}
			return
		}
		if o.m.cancelled[shift] {
			o.fail("the model offers a VET on a cancelled shift")
		}
		if o.m.timeOff[[2]string{who, shift}] != "" {
			if !errors.Is(err, schedule.ErrAssignmentInsideTimeOff) {
				o.fail("VET acceptance inside approved time off: %v", err)
			}
			o.st.timeOffRefused++
			return
		}
		if err != nil {
			o.fail("VET acceptance: %v", err)
		}
		o.m.on[shift] = append(o.m.on[shift], who)
	default:
		if !o.m.has(shift, who) {
			if !errors.Is(err, flex.ErrNotScheduled) {
				o.fail("VTO by one who is not there: %v", err)
			}
			return
		}
		if err != nil {
			o.fail("VTO acceptance: %v", err)
		}
		o.m.on[shift] = slices.DeleteFunc(slices.Clone(o.m.on[shift]), func(s string) bool { return s == who })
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
	f := o.f
	for _, off := range o.m.offers {
		got, err := f.flex.GetFlexOffer(context.Background(), off.id)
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
	// at most one open offer of a shift, and none whose ground is gone
	for _, s := range o.shifts() {
		n := 0
		for _, off := range o.m.offers {
			if off.shift == s && off.state == "OPEN" {
				n++
			}
		}
		if n > 1 {
			o.fail("%d open offers on %s", n, short(f, s))
		}
	}
	for _, off := range o.m.offers {
		if off.state == "OPEN" && ((off.kind == "VET" && o.m.gap(off.shift) == 0) || (off.kind == "VTO" && o.m.surplus(off.shift) == 0)) {
			o.fail("model keeps an offer open over no ground: %+v", *off)
		}
	}
	// the roster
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
		if req, ok := o.m.required[s]; ok {
			row, err := f.store.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(s), Path: "PICK"})
			if err != nil || row.Required != req || row.Published != len(b) {
				o.fail("coverage of %s: %+v %v, model requires %d has %d", short(f, s), row, err, req, len(b))
			}
		}
	}
	// the events, in order
	if got := f.flexNames(); !slices.Equal(got, o.m.events) {
		o.fail("events %v, model %v", got, o.m.events)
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
	if st.vet == 0 || st.vto == 0 || st.accepted == 0 || st.filled == 0 || st.gap == 0 || st.surplus == 0 || st.cancelledShift == 0 || st.withdrawn == 0 || st.replays == 0 || st.timeOffApproved == 0 || st.timeOffRefusedApproval == 0 || st.timeOffRefused == 0 {
		t.Fatalf("the sequences never reached part of the state space: %+v", st)
	}
}
