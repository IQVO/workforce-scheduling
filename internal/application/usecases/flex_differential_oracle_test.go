package usecases_test

// The differential oracle of the flex offers. A differential brute-force oracle over 3 sites x 6 associates x 3 days (+1) with a DST day
// per site zone and a night shift crossing it. Two twins run the same random sequence: A has the flex service and the closer, B is a
// plain roster that receives the roster move the acceptance stands for (an assignment for a VET, an unassignment for a VTO). The
// flex state machine is modelled here from the spec only (offers, heads, gap/surplus predicates, windows, touched keys).
//
//	FLEX_DIFF_SEQS=300000 go test ./internal/application/usecases -run TestDifferentialOracleOfTheFlexOffers -count=1 -timeout 3h

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

type diffSite struct {
	code, zone, from, to string
	dst                  time.Time // the local date of the transition
}

var diffSites = []diffSite{
	{"WH1", "America/New_York", "2027-03-08", "2027-04-04", time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)},
	{"WH2", "Europe/Lisbon", "2027-03-22", "2027-04-18", time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC)},
	{"WH3", "Australia/Sydney", "2027-03-29", "2027-04-25", time.Date(2027, 4, 4, 0, 0, 0, 0, time.UTC)},
}

type diffShift struct {
	id         string
	site       int
	code       string
	start, end time.Time
}

type diffWho struct {
	id    string
	home  int
	quals map[string]string // path -> valid until (date) or ""
}

var diffWhos = []diffWho{
	{"A1", 0, map[string]string{"PICK": "", "PACK": ""}}, {"A2", 0, map[string]string{"PICK": ""}}, {"A3", 0, map[string]string{"PACK": ""}},
	{"A4", 1, map[string]string{"PICK": "", "PACK": ""}}, {"A5", 1, map[string]string{"PICK": "2027-03-30"}}, {"A6", 2, map[string]string{"PACK": "", "PICK": ""}},
}

var diffPaths = []string{"PICK", "PACK"}

type diffEnv struct {
	st    *memory.Store
	clock *memory.FixedClock
	svc   *usecases.ScheduleService
	cal   *usecases.Service
	rec   *usecases.RecordLabourRequirement
	off   *usecases.TimeOffService
	fx    *usecases.FlexService
}

func mkDiffEnv(t *testing.T, withFlex bool, start time.Time) (*diffEnv, []diffShift) {
	s := memory.NewStore()
	clk := memory.NewFixedClock(start)
	var closer *usecases.FlexCloser
	if withFlex {
		closer = &usecases.FlexCloser{Offers: s.FlexOffers(), Events: s}
	}
	cfg := floorConfig()
	deps := usecases.ScheduleDeps{Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: &scriptedAvailability{blocked: map[string][]schedule.Window{}},
		UoW: s, Clock: clk, Events: s, Coverage: s.Coverage(), Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg)}
	e := &diffEnv{st: s, clock: clk}
	if withFlex {
		deps.Flex = closer
	}
	e.svc = usecases.NewScheduleService(deps)
	cd := usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s}
	if withFlex {
		cd.Flex = closer
	}
	e.cal = usecases.NewService(cd)
	e.rec = &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: clk, Events: s}
	if withFlex {
		e.rec.Flex = closer
		e.fx = usecases.NewFlexService(usecases.FlexDeps{Offers: s.FlexOffers(), Roster: s.Roster(), Finder: s.FlexSchedules(), Schedules: e.svc, Closer: closer, UoW: s, Clock: clk, Ids: memory.NewSeqIds()})
	}
	e.off = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: s.TimeOff(), Roster: s.Roster(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s})
	seedDiffPeople(t, e)
	return e, declareDiffShifts(t, e)
}

// seedDiffPeople sets the work rules of the three sites and registers the associates with their qualifications.
func seedDiffPeople(t *testing.T, e *diffEnv) {
	s, clk := e.st, e.clock
	ctx := context.Background()
	profiles := usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: clk, Events: s})
	rules := usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: clk, Events: s})
	for _, si := range diffSites {
		if _, _, err := rules.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: si.code, MaxShiftMinutes: 720, MinRestMinutes: 480, MaxWeeklyMinutes: 1500, MaxConsecutiveDays: 2, PublishNoticeDays: 7}); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range diffWhos {
		if _, err := profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: w.id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: diffSites[w.home].code, Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}}); err != nil {
			t.Fatal(err)
		}
		for p, until := range w.quals {
			if _, err := profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: w.id, Qualification: p, ValidFrom: "2027-01-01", ValidUntil: until}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// declareDiffShifts declares the four shifts of each site around its transition of the clock and opens its schedule.
func declareDiffShifts(t *testing.T, e *diffEnv) []diffShift {
	ctx := context.Background()
	var shifts []diffShift
	for si, site := range diffSites {
		loc, _ := time.LoadLocation(site.zone)
		d := site.dst
		at := func(day time.Time, h int) time.Time {
			return time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, loc)
		}
		defs := []struct {
			code       string
			start, end time.Time
		}{
			{"DAYA", at(d.AddDate(0, 0, -1), 8), at(d.AddDate(0, 0, -1), 16)},
			{"NITE", at(d.AddDate(0, 0, -1), 22), at(d, 6)},
			{"EVEN", at(d, 14), at(d, 22)},
			{"DAYC", at(d.AddDate(0, 0, 1), 8), at(d.AddDate(0, 0, 1), 16)},
		}
		for _, df := range defs {
			v, err := e.cal.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: site.code, Code: df.code, Date: df.start.Format("2006-01-02"),
				Window: usecases.WindowInput{Start: df.start.Format(time.RFC3339), End: df.end.Format(time.RFC3339)}})
			if err != nil {
				t.Fatalf("declare %s %s: %v", site.code, df.code, err)
			}
			shifts = append(shifts, diffShift{id: v.Id, site: si, code: df.code, start: df.start.UTC(), end: df.end.UTC()})
		}
		if _, err := e.svc.OpenSchedule(ctx, usecases.ScheduleRef{Site: site.code, From: site.from, To: site.to}); err != nil {
			t.Fatal(err)
		}
	}
	return shifts
}

func diffRef(si int) usecases.ScheduleRef {
	return usecases.ScheduleRef{Site: diffSites[si].code, From: diffSites[si].from, To: diffSites[si].to}
}

var diffUleErrs = []error{schedule.ErrAlreadyAssigned, schedule.ErrNotAssigned, schedule.ErrShiftNotSchedulable, schedule.ErrNoProfile, schedule.ErrHomeSiteMismatch,
	schedule.ErrQualificationMissing, schedule.ErrAssociateUnavailable, schedule.ErrAssignmentInsideTimeOff, schedule.ErrDoubleBooked, schedule.ErrRestRule,
	schedule.ErrWeeklyMinutes, schedule.ErrConsecutiveDays, schedule.ErrNotPublishable, schedule.ErrAlreadyPublished, timeoff.ErrOverlapsSchedule,
	flex.ErrNotScheduled, flex.ErrScheduleNotPublished, flex.ErrIllegalTransition, flex.ErrOutsideWindow, flex.ErrOpenOfferExists, flex.ErrNoGap, flex.ErrNoSurplus,
	flex.ErrHeadsAboveCap, flex.ErrShiftCancelled, flex.ErrSiteMismatch, flex.ErrWindowAfterShift, flex.ErrInvalidWindow}

func diffClass(err error) string {
	if err == nil {
		return "ok"
	}
	for _, e := range diffUleErrs {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return "other:" + err.Error()
}

type diffOffer struct {
	id       string
	shift    int
	path     string
	kind     string
	heads    int
	opens    time.Time
	closes   time.Time
	state    string
	closeWhy string
	version  int64
	accepted []string
	events   int
}

type diffModel struct {
	required  map[[2]string]int // (shift id, path) -> heads of the plan; absent: no plan
	mismatch  map[[2]string]bool
	cancelled map[string]bool
	offers    []*diffOffer
	toWin     map[string][][2]time.Time // approved time off windows per associate
	ver       int64
}

type diffOr struct {
	t      *testing.T
	a, b   *diffEnv
	shifts []diffShift
	m      *diffModel
	rng    *rand.Rand
	log    []string
	st     *diffStats
	now    time.Time
	hot    int
	tos    []struct {
		who, aid, bid string
		win           [2]time.Time
	}
}

type diffStats struct{ opened, vet, vto, accepted, filled, gap, surplus, cancelled, withdrawn, replays, windowEnded, vetRefusedByRule, vtoNotSched, toApproved, toRefused, refusedOpen, publishes, rescheduled, expired int }

func (o *diffOr) fail(f string, a ...any) {
	o.t.Helper()
	o.t.Fatalf("%s\nops: %s", fmt.Sprintf(f, a...), strings.Join(o.log, " | "))
}

func (o *diffOr) sh(i int) diffShift { return o.shifts[i] }

func (o *diffOr) published(si int) bool {
	v, err := o.b.svc.GetSchedule(context.Background(), diffRef(si))
	return err == nil && v.Status == "PUBLISHED"
}

// heads published on (shift,path), from the roster of B
func (o *diffOr) pub(shift int, path string) int {
	s := o.sh(shift)
	if !o.published(s.site) {
		return 0
	}
	v, _ := o.b.svc.GetSchedule(context.Background(), diffRef(s.site))
	n := 0
	for _, a := range v.Assignments {
		if a.ScheduledShiftId == s.id && a.IntendedPath == path {
			n++
		}
	}
	return n
}

func (o *diffOr) onShift(shift int, path, who string) bool {
	s := o.sh(shift)
	v, _ := o.b.svc.GetSchedule(context.Background(), diffRef(s.site))
	for _, a := range v.Assignments {
		if a.ScheduledShiftId == s.id && a.IntendedPath == path && a.AssociateId == who {
			return true
		}
	}
	return false
}

func (o *diffOr) planKnown(shift int, path string) (int, bool) {
	r, ok := o.m.required[[2]string{o.sh(shift).id, path}]
	return r, ok
}

func (o *diffOr) ground(shift int, path, kind string) int {
	r, ok := o.planKnown(shift, path)
	k := [2]string{o.sh(shift).id, path}
	if !ok || o.m.mismatch[k] {
		return 0
	}
	p := o.pub(shift, path)
	if kind == "VET" {
		return max(0, r-p)
	}
	return max(0, p-r)
}

func (o *diffOr) stale(of *diffOffer) string {
	switch {
	case o.m.cancelled[o.sh(of.shift).id]:
		return "SHIFT_CANCELLED"
	case of.kind == "VET" && o.ground(of.shift, of.path, "VET") < 1:
		return "GAP_CLOSED"
	case of.kind == "VTO" && o.ground(of.shift, of.path, "VTO") < 1:
		return "SURPLUS_GONE"
	case !o.now.Before(of.closes):
		return "WINDOW_ENDED"
	}
	return ""
}

// settle: the closer's rule over the touched keys (shift,path); path "" is every path of the shift.
func (o *diffOr) settle(touched [][2]string) {
	for _, of := range o.m.offers {
		if of.state != "OPEN" {
			continue
		}
		hit := false
		for _, k := range touched {
			if k[0] == o.sh(of.shift).id && (k[1] == "" || k[1] == of.path) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		if why := o.stale(of); why != "" {
			of.state, of.closeWhy = "CLOSED", why
			of.version++
			of.events++
			switch why {
			case "GAP_CLOSED":
				o.st.gap++
			case "SURPLUS_GONE":
				o.st.surplus++
			case "SHIFT_CANCELLED":
				o.st.cancelled++
			case "WINDOW_ENDED":
				o.st.windowEnded++
			}
		}
	}
}

func (o *diffOr) openOf(shift int, path string) *diffOffer {
	for _, of := range o.m.offers {
		if of.state == "OPEN" && of.shift == shift && of.path == path {
			return of
		}
	}
	return nil
}

func (o *diffOr) snapshot() string {
	var b strings.Builder
	for _, of := range o.m.offers {
		v, err := o.a.fx.GetFlexOffer(context.Background(), of.id)
		fmt.Fprintf(&b, "%+v %v;", v, err)
	}
	fmt.Fprint(&b, len(o.a.st.Appended()))
	return b.String()
}

func (o *diffOr) rosterKey(e *diffEnv) string {
	var b strings.Builder
	for si := range diffSites {
		v, err := e.svc.GetSchedule(context.Background(), diffRef(si))
		if err != nil {
			fmt.Fprint(&b, err)
			continue
		}
		fmt.Fprintf(&b, "%s v%d late%d n%d;", v.Status, v.Version, v.LateChanges, v.AssignmentCount)
		var as []string
		for _, a := range v.Assignments {
			as = append(as, a.AssociateId+"@"+a.ScheduledShiftId+"/"+a.IntendedPath)
		}
		slices.Sort(as)
		fmt.Fprint(&b, as)
	}
	return b.String()
}

func (o *diffOr) both(f func(e *diffEnv) error, what string) (error, error) {
	ea, eb := f(o.a), f(o.b)
	if diffClass(ea) != diffClass(eb) {
		o.fail("%s: twin A says %v, twin B says %v", what, ea, eb)
	}
	return ea, eb
}

func diffPickN[T any](r *rand.Rand, xs []T) T { return xs[r.Intn(len(xs))] }

func (o *diffOr) step() {
	switch op := o.rng.Intn(26); {
	case op < 5:
		o.plan()
	case op < 9:
		o.assign()
	case op < 10:
		o.unassign()
	case op < 11:
		o.publish()
	case op < 14:
		o.open()
	case op < 19:
		o.accept()
	case op < 20:
		o.withdraw()
	case op < 21:
		if o.rng.Intn(3) == 0 {
			o.cancel()
		}
	case op < 22:
		o.timeOff()
	case op < 24:
		o.reschedule()
	default:
		o.tick()
	}
	o.check()
}

func (o *diffOr) plan() {
	si := o.pickShift()
	path := o.pickPath()
	heads := o.rng.Intn(4)
	if p := o.pub(si, path); p > 0 && o.rng.Intn(10) < 7 {
		heads = max(0, p-1-o.rng.Intn(2))
	} else if o.rng.Intn(2) == 0 {
		heads = p + 1 + o.rng.Intn(2)
	}
	site := o.sh(si).site
	_, planned := o.planKnown(si, path)
	if o.m.mismatch[[2]string{o.sh(si).id, path}] {
		return
	}
	mis := !planned && o.rng.Intn(6) == 0
	if mis {
		site = (site + 1) % 3
	}
	o.m.ver++
	id := fmt.Sprintf("rv-%d", o.m.ver)
	o.log = append(o.log, fmt.Sprintf("plan(%d,%s,%d,mis=%v)", si, path, heads, mis))
	req := planFor(o.sh(si).id, path, heads, o.m.ver)
	req.Key.Site, req.Key.ShiftId = shared.SiteCode(diffSites[site].code), "SHIFT-"+o.sh(si).id
	ea, _ := o.both(func(e *diffEnv) error { _, err := e.rec.Execute(context.Background(), id, req); return err }, "plan")
	if ea != nil {
		return
	}
	k := [2]string{o.sh(si).id, path}
	o.m.required[k], o.m.mismatch[k] = heads, mis
	o.settle([][2]string{k})
}

func (o *diffOr) assign() {
	si, who, path := o.pickShift(), o.pickWho(), o.pickPath()
	o.log = append(o.log, fmt.Sprintf("assign(%s,%d,%s)", who, si, path))
	s := o.sh(si)
	ea, _ := o.both(func(e *diffEnv) error {
		_, err := e.svc.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: diffRef(s.site), AssociateId: who, ScheduledShiftId: s.id, IntendedPath: path})
		return err
	}, "assign")
	if ea == nil {
		o.settle([][2]string{{s.id, path}})
	}
}

func (o *diffOr) unassign() {
	si, who := o.pickShift(), o.pickWho()
	s := o.sh(si)
	o.log = append(o.log, fmt.Sprintf("unassign(%s,%d)", who, si))
	// the path of the assignment, for the touched key
	path := ""
	v, _ := o.b.svc.GetSchedule(context.Background(), diffRef(s.site))
	for _, a := range v.Assignments {
		if a.ScheduledShiftId == s.id && a.AssociateId == who {
			path = a.IntendedPath
		}
	}
	ea, _ := o.both(func(e *diffEnv) error {
		_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: diffRef(s.site), AssociateId: who, ScheduledShiftId: s.id})
		return err
	}, "unassign")
	if ea == nil {
		o.settle([][2]string{{s.id, path}})
	}
}

func (o *diffOr) publish() {
	si := o.rng.Intn(3)
	o.log = append(o.log, fmt.Sprintf("publish(%d)", si))
	v, _ := o.b.svc.GetSchedule(context.Background(), diffRef(si))
	var touched [][2]string
	for _, a := range v.Assignments {
		touched = append(touched, [2]string{a.ScheduledShiftId, a.IntendedPath})
	}
	ea, _ := o.both(func(e *diffEnv) error { _, err := e.svc.PublishSchedule(context.Background(), diffRef(si)); return err }, "publish")
	if ea == nil {
		o.st.publishes++
		o.settle(touched)
	}
}

func (o *diffOr) cancel() {
	si := o.pickShift()
	o.log = append(o.log, fmt.Sprintf("cancel(%d)", si))
	ea, _ := o.both(func(e *diffEnv) error {
		_, err := e.cal.CancelShift(context.Background(), o.sh(si).id, "WEATHER")
		return err
	}, "cancel")
	if ea == nil {
		o.m.cancelled[o.sh(si).id] = true
		o.settle([][2]string{{o.sh(si).id, ""}})
	}
}

// reschedule moves a shift nobody is assigned to within its day, on both twins. An open offer whose window ends after the new
// bound (the start for a VET, the end for a VTO) is closed SHIFT_RESCHEDULED in the same unit of work: the model does it at once.
func (o *diffOr) reschedule() {
	si := o.pickShift()
	if o.rng.Intn(3) > 0 { // mostly a shift that holds an open offer, which is what a reschedule can close
		for _, of := range o.m.offers {
			if of.state == "OPEN" && o.rng.Intn(2) == 0 {
				si = of.shift
			}
		}
	}
	s := o.sh(si)
	if o.m.cancelled[s.id] || o.assignedAnywhere(s) {
		return
	}
	start := s.start.Add(diffPickN(o.rng, []time.Duration{-2 * time.Hour, -time.Hour, time.Hour, 2 * time.Hour}))
	end := s.end.Add(diffPickN(o.rng, []time.Duration{-time.Hour, 0, time.Hour}))
	o.log = append(o.log, fmt.Sprintf("reschedule(%d,%s,%s)", si, start.Format("01-02T15:04"), end.Format("01-02T15:04")))
	ea, _ := o.both(func(e *diffEnv) error {
		_, err := e.cal.RescheduleShift(context.Background(), s.id, usecases.WindowInput{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)}, nil)
		return err
	}, "reschedule")
	if ea != nil {
		return
	}
	o.shifts[si].start, o.shifts[si].end = start.UTC(), end.UTC()
	for _, of := range o.m.offers {
		bound := start.UTC()
		if of.kind == "VTO" {
			bound = end.UTC()
		}
		if of.shift == si && of.state == "OPEN" && of.closes.After(bound) {
			of.state, of.closeWhy = "CLOSED", "SHIFT_RESCHEDULED"
			of.version++
			of.events++
			o.st.rescheduled++
		}
	}
}

// assignedAnywhere reports whether the shift has an assignment on the roster of twin B.
func (o *diffOr) assignedAnywhere(s diffShift) bool {
	v, err := o.b.svc.GetSchedule(context.Background(), diffRef(s.site))
	if err != nil {
		return true
	}
	for _, a := range v.Assignments {
		if a.ScheduledShiftId == s.id {
			return true
		}
	}
	return false
}

func (o *diffOr) tick() {
	d := time.Duration(1+o.rng.Intn(60)) * time.Hour
	if o.rng.Intn(3) == 0 {
		d = time.Duration(1+o.rng.Intn(90)) * time.Minute
	}
	if o.now.Add(d).After(time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC)) {
		return
	}
	o.log = append(o.log, "tick("+d.String()+")")
	o.a.clock.Advance(d)
	o.b.clock.Advance(d)
	o.now = o.now.Add(d)
}

// timeOff: a whole local day in the zone of a random site for a random associate, approved or cancelled
func (o *diffOr) timeOff() {
	ctx := context.Background()
	if len(o.tos) > 0 && o.rng.Intn(3) == 0 {
		i := o.rng.Intn(len(o.tos))
		r := o.tos[i]
		o.log = append(o.log, "canceltimeoff("+r.who+")")
		o.both(func(e *diffEnv) error {
			id := r.aid
			if e == o.b {
				id = r.bid
			}
			_, err := e.off.CancelTimeOff(ctx, id)
			return err
		}, "cancel time off")
		o.tos = slices.Delete(o.tos, i, i+1)
		o.m.toWin[r.who] = slices.DeleteFunc(o.m.toWin[r.who], func(w [2]time.Time) bool { return w == r.win })
		return
	}
	who := o.pickWho()
	si := o.rng.Intn(3)
	if o.rng.Intn(3) > 0 {
		si = o.hot
	}
	site := diffSites[si]
	loc, _ := time.LoadLocation(site.zone)
	day := site.dst.AddDate(0, 0, o.rng.Intn(3)-1)
	ds := day.Format("2006-01-02")
	o.log = append(o.log, fmt.Sprintf("timeoff(%s,%s,%s)", who, site.code, ds))
	cmd := usecases.RequestTimeOffCmd{Site: site.code, AssociateId: who, Reason: "OTHER", Zone: site.zone, FromDate: ds, ToDate: ds}
	va, err := o.a.off.RequestTimeOff(ctx, cmd)
	if err != nil {
		o.fail("request time off: %v", err)
	}
	vb, err := o.b.off.RequestTimeOff(ctx, cmd)
	if err != nil {
		o.fail("request time off B: %v", err)
	}
	ea, _ := o.both(func(e *diffEnv) error {
		id := va.Id
		if e == o.b {
			id = vb.Id
		}
		_, err := e.off.ApproveTimeOff(ctx, id)
		return err
	}, "approve time off")
	if ea == nil {
		o.st.toApproved++
		w := [2]time.Time{time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc).UTC(), time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, loc).UTC()}
		o.m.toWin[who] = append(o.m.toWin[who], w)
		o.tos = append(o.tos, struct {
			who, aid, bid string
			win           [2]time.Time
		}{who, va.Id, vb.Id, w})
	} else {
		o.st.toRefused++
	}
}

// diffReq is an opening the oracle sends: the key, the heads, the window, the site it says, and the ground the model gives it.
type diffReq struct {
	si           int
	path, kind   string
	heads, g     int
	opens, close time.Time
	site         int
}

// pickOpening draws a request; mostly one over ground, so that the sequences reach the acceptances.
func (o *diffOr) pickOpening() diffReq {
	r := diffReq{si: o.pickShift(), path: o.pickPath(), kind: diffPickN(o.rng, []string{"VET", "VTO"})}
	if o.rng.Intn(4) > 0 {
		for try := 0; try < 8; try++ {
			ci, cp, ck := o.pickShift(), o.pickPath(), diffPickN(o.rng, []string{"VET", "VTO"})
			if o.ground(ci, cp, ck) > 0 && o.openOf(ci, cp) == nil {
				r.si, r.path, r.kind = ci, cp, ck
				break
			}
		}
	}
	s := o.sh(r.si)
	r.g = o.ground(r.si, r.path, r.kind)
	r.heads = 1 + o.rng.Intn(4)
	if r.g > 0 && o.rng.Intn(5) > 0 {
		r.heads = 1 + o.rng.Intn(r.g)
	}
	r.opens, r.close = o.pickWindow(s, r.kind)
	r.site = s.site
	if o.rng.Intn(15) == 0 {
		r.site = (r.site + 1) % 3
	}
	return r
}

// pickWindow draws a window around the edges of the rules: the bounds of the shift, the clock, the longest window.
func (o *diffOr) pickWindow(s diffShift, kind string) (opens, closes time.Time) {
	opens = o.now
	if o.rng.Intn(6) == 0 {
		opens = o.now.Add(2 * time.Hour)
	}
	good := o.rng.Intn(3) > 0
	edges := []time.Time{s.start, s.start.Add(-time.Minute), s.start.Add(time.Minute), s.end, s.end.Add(time.Minute), o.now.Add(30 * time.Minute),
		o.now.Add(6 * time.Hour), o.now, o.now.Add(15*24*time.Hour + time.Minute)}
	closes = edges[o.rng.Intn(len(edges))]
	if good {
		closes = o.now.Add(time.Duration(1+o.rng.Intn(48)) * time.Hour)
		lim := s.start
		if kind == "VTO" {
			lim = s.end
		}
		if closes.After(lim) {
			closes = lim
		}
		opens = o.now
	}
	if !closes.After(opens) && o.rng.Intn(2) == 0 {
		opens = closes.Add(-time.Hour)
	}
	return opens, closes
}

// openVerdict is the model's answer, in the order of ADR 0019: what the request says by itself (and the shift) comes first, so a
// request that can never be valid is refused as such whatever the state of the key; then an offer that stands (one whose window
// is over is closed first: it is returned); then the coverage.
func (o *diffOr) openVerdict(r diffReq) (stale *diffOffer, want error) {
	if want = o.requestVerdict(r); want != nil {
		return nil, want
	}
	if ex := o.openOf(r.si, r.path); ex != nil {
		if o.stale(ex) == "" {
			return nil, flex.ErrOpenOfferExists
		}
		stale = ex
	}
	return stale, o.groundVerdict(r)
}

// requestVerdict judges what the request says by itself and the shift: the window, the site, a cancelled shift, the bound.
func (o *diffOr) requestVerdict(r diffReq) error {
	s := o.sh(r.si)
	switch {
	case !r.close.After(r.opens) || r.close.Sub(r.opens) > 14*24*time.Hour || !r.close.After(o.now):
		return flex.ErrInvalidWindow
	case r.site != s.site:
		return flex.ErrSiteMismatch
	case o.m.cancelled[s.id]:
		return flex.ErrShiftCancelled
	case (r.kind == "VET" && r.close.After(s.start)) || (r.kind == "VTO" && r.close.After(s.end)):
		return flex.ErrWindowAfterShift
	}
	return nil
}

// groundVerdict judges the heads against the gap of a VET or the surplus of a VTO.
func (o *diffOr) groundVerdict(r diffReq) error {
	switch {
	case r.g < 1 && r.kind == "VET":
		return flex.ErrNoGap
	case r.g < 1:
		return flex.ErrNoSurplus
	case r.heads > r.g:
		return flex.ErrHeadsAboveCap
	}
	return nil
}

func (o *diffOr) open() {
	r := o.pickOpening()
	s := o.sh(r.si)
	reason := map[string]string{"VET": "UNDERSTAFFED", "VTO": "OVERSTAFFED"}[r.kind]
	o.log = append(o.log, fmt.Sprintf("open(%s,sh%d,%s,%d,o=%s,c=%s,site=%d)", r.kind, r.si, r.path, r.heads, r.opens.Format("01-02T15:04"), r.close.Format("01-02T15:04"), r.site))
	cmd := usecases.OpenFlexOfferCmd{Site: diffSites[r.site].code, ScheduledShiftId: s.id, Path: r.path, Kind: r.kind, Heads: r.heads, OpensAt: r.opens.Format(time.RFC3339), ClosesAt: r.close.Format(time.RFC3339), Reason: reason}
	before := o.snapshot()
	closeStale, want := o.openVerdict(r)
	got, err := o.a.fx.OpenFlexOffer(context.Background(), cmd)
	if want != nil {
		if !errors.Is(err, want) {
			o.fail("open verdict %v, got %v", want, err)
		}
		o.st.refusedOpen++
		if o.snapshot() != before {
			o.fail("a refused opening changed the state")
		}
		return
	}
	if err != nil {
		o.fail("open should succeed: %v", err)
	}
	if closeStale != nil {
		why := o.stale(closeStale)
		closeStale.state, closeStale.closeWhy = "CLOSED", why
		closeStale.version++
		closeStale.events++
	}
	o.st.opened++
	if r.kind == "VET" {
		o.st.vet++
	} else {
		o.st.vto++
	}
	o.m.offers = append(o.m.offers, &diffOffer{id: got.Id, shift: r.si, path: r.path, kind: r.kind, heads: r.heads, opens: r.opens, closes: r.close, state: "OPEN", version: 1, events: 1})
}

// pickAcceptance draws an offer and an associate: mostly an open offer and an associate who could take it.
func (o *diffOr) pickAcceptance() (*diffOffer, string) {
	of := diffPickN(o.rng, o.m.offers)
	if o.rng.Intn(4) > 0 {
		var openOnes []*diffOffer
		for _, x := range o.m.offers {
			if x.state == "OPEN" {
				openOnes = append(openOnes, x)
			}
		}
		if len(openOnes) > 0 {
			of = diffPickN(o.rng, openOnes)
		}
	}
	who := o.pickWho()
	if o.rng.Intn(4) > 0 {
		var cand []string
		for _, w := range diffWhos {
			if o.onShift(of.shift, of.path, w.id) == (of.kind == "VTO") && w.home == o.sh(of.shift).site {
				cand = append(cand, w.id)
			}
		}
		if len(cand) > 0 {
			who = diffPickN(o.rng, cand)
		}
	}
	return of, who
}

func (o *diffOr) accept() {
	if len(o.m.offers) == 0 {
		return
	}
	of, who := o.pickAcceptance()
	s := o.sh(of.shift)
	o.log = append(o.log, fmt.Sprintf("accept(%s,%s,sh%d,%s,%s)", who, of.id[len(of.id)-4:], of.shift, of.path, of.kind))
	before := o.snapshot()
	got, err := o.a.fx.AcceptFlexOffer(context.Background(), of.id, who)
	if slices.Contains(of.accepted, who) {
		o.st.replays++
		if err != nil || !got.Replayed || got.Version != of.version || got.HeadsAccepted != len(of.accepted) {
			o.fail("a replay: %+v %v", got, err)
		}
		if o.snapshot() != before {
			o.fail("a replay changed the state")
		}
		return
	}
	if wantPre := o.acceptVerdict(of, s); wantPre != nil {
		if !errors.Is(err, wantPre) {
			o.fail("accept verdict %v, got %v", wantPre, err)
		}
		if o.snapshot() != before {
			o.fail("a refused acceptance changed the state")
		}
		return
	}
	errB := o.rosterMoveOfTheReference(of, s, who)
	if diffClass(errB) != diffClass(err) {
		o.fail("acceptance %s: twin A %v, reference B %v", of.kind, err, errB)
	}
	if errB != nil {
		if o.snapshot() != before {
			o.fail("a refused acceptance changed the state")
		}
		return
	}
	// independent check: a VET that was accepted must pass what the model knows of time off, double booking, home, qualification
	if of.kind == "VET" {
		o.independentRules(of, who)
	}
	of.accepted = append(of.accepted, who)
	o.applyAcceptance(of, s)
}

// acceptVerdict is the refusal the service gives before the roster is asked: the schedule is not published, the offer is not open
// or the clock is outside its window.
func (o *diffOr) acceptVerdict(of *diffOffer, s diffShift) error {
	switch {
	case !o.published(s.site):
		return flex.ErrScheduleNotPublished
	case of.state != "OPEN":
		return flex.ErrIllegalTransition
	case o.now.Before(of.opens) || !o.now.Before(of.closes):
		return flex.ErrOutsideWindow
	}
	return nil
}

// rosterMoveOfTheReference makes on twin B, the plain roster, the move an acceptance stands for: an assignment for a VET, an
// unassignment for a VTO, and returns what the roster answers.
func (o *diffOr) rosterMoveOfTheReference(of *diffOffer, s diffShift, who string) error {
	if of.kind == "VET" {
		_, err := o.b.svc.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: diffRef(s.site), AssociateId: who, ScheduledShiftId: s.id, IntendedPath: of.path})
		if err != nil {
			o.st.vetRefusedByRule++
		}
		return err
	}
	if !o.onShift(of.shift, of.path, who) {
		o.st.vtoNotSched++
		return flex.ErrNotScheduled
	}
	_, err := o.b.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: diffRef(s.site), AssociateId: who, ScheduledShiftId: s.id})
	return err
}

// applyAcceptance moves the model of the offer by one head: one transition, a second one when it is the last, and the closer's
// rule over the key the roster move touched.
func (o *diffOr) applyAcceptance(of *diffOffer, s diffShift) {
	of.version++
	of.events++
	o.st.accepted++
	if len(of.accepted) == of.heads {
		of.state, of.closeWhy = "FILLED", "FILLED"
		of.version++
		of.events++
		o.st.filled++
	}
	o.settle([][2]string{{s.id, of.path}})
}

func (o *diffOr) independentRules(of *diffOffer, who string) {
	s := o.sh(of.shift)
	var w diffWho
	for _, x := range diffWhos {
		if x.id == who {
			w = x
		}
	}
	if w.home != s.site {
		o.fail("accepted a VET of %s outside its home site", who)
	}
	if until, ok := w.quals[of.path]; !ok || (until != "" && until < s.start.Format("2006-01-02")) {
		o.fail("accepted a VET without the qualification %s for %s", of.path, who)
	}
	for _, tw := range o.m.toWin[who] {
		if tw[0].Before(s.end) && s.start.Before(tw[1]) {
			o.fail("accepted a VET inside approved time off of %s: %v vs shift %v-%v", who, tw, s.start, s.end)
		}
	}
	for _, other := range o.shifts {
		if other.id != s.id && o.holds(other, who) && other.start.Before(s.end) && s.start.Before(other.end) {
			o.fail("accepted a VET that double books %s", who)
		}
	}
}

func (o *diffOr) holds(s diffShift, who string) bool {
	v, _ := o.b.svc.GetSchedule(context.Background(), diffRef(s.site))
	for _, a := range v.Assignments {
		if a.ScheduledShiftId == s.id && a.AssociateId == who {
			return true
		}
	}
	return false
}

func (o *diffOr) withdraw() {
	if len(o.m.offers) == 0 {
		return
	}
	of := diffPickN(o.rng, o.m.offers)
	o.log = append(o.log, "withdraw("+of.id[len(of.id)-4:]+")")
	before := o.snapshot()
	_, err := o.a.fx.CloseFlexOffer(context.Background(), of.id)
	if of.state != "OPEN" {
		if !errors.Is(err, flex.ErrIllegalTransition) {
			o.fail("closing a %s offer: %v", of.state, err)
		}
		if o.snapshot() != before {
			o.fail("a refused closure changed the state")
		}
		return
	}
	if err != nil {
		o.fail("withdraw: %v", err)
	}
	of.state, of.closeWhy = "CLOSED", "WITHDRAWN"
	if !o.now.Before(of.closes) {
		of.closeWhy = "WINDOW_ENDED"
	}
	of.version++
	of.events++
	o.st.withdrawn++
}

func (o *diffOr) check() {
	o.t.Helper()
	o.checkTwins()
	o.checkCoverageRows()
	o.checkOffers()
}

// checkTwins: the rosters, the late changes, the versions and the events that are not the flex offers' agree between the twins.
func (o *diffOr) checkTwins() {
	if ka, kb := o.rosterKey(o.a), o.rosterKey(o.b); ka != kb {
		o.fail("rosters differ:\nA %s\nB %s", ka, kb)
	}
	var na []string
	for _, n := range o.a.st.EventNames() {
		if !strings.HasPrefix(n, "FlexOffer") {
			na = append(na, n)
		}
	}
	if nb := o.b.st.EventNames(); !slices.Equal(na, nb) {
		o.fail("roster events differ:\nA %v\nB %v", na, nb)
	}
}

// checkCoverageRows: the coverage rows of the twins agree and say what the model's roster and plans say.
func (o *diffOr) checkCoverageRows() {
	ctx := context.Background()
	for _, s := range o.shifts {
		for _, p := range diffPaths {
			key := coverage.Key{Shift: shared.ScheduledShiftId(s.id), Path: shared.QualificationName(p)}
			ra, ea := o.a.st.CoverageReader().Get(ctx, key)
			rb, eb := o.b.st.CoverageReader().Get(ctx, key)
			if (ea == nil) != (eb == nil) || (ea == nil && (ra.Required != rb.Required || ra.Published != rb.Published || ra.SiteMismatch != rb.SiteMismatch)) {
				o.fail("coverage rows differ for %s %s", s.id, p)
			}
			if ea != nil {
				continue
			}
			si := diffIndexOf(o.shifts, s.id)
			if r, ok := o.planKnown(si, p); ok && ra.Required != r && ra.RequiredVersion > 0 {
				o.fail("coverage required %d, model %d", ra.Required, r)
			}
			if ra.Published != o.pub(si, p) {
				o.fail("coverage published %d, model roster %d", ra.Published, o.pub(si, p))
			}
		}
	}
}

// flexEventsByOffer groups the flex events of twin A by the offer they are about, in the order they were appended.
func (o *diffOr) flexEventsByOffer() map[string][]flex.Event {
	out := map[string][]flex.Event{}
	for _, ev := range o.a.st.Appended() {
		switch v := ev.(type) {
		case flex.FlexOfferOpened:
			out[v.OfferId.String()] = append(out[v.OfferId.String()], v)
		case flex.FlexOfferAccepted:
			out[v.OfferId.String()] = append(out[v.OfferId.String()], v)
		case flex.FlexOfferClosed:
			out[v.OfferId.String()] = append(out[v.OfferId.String()], v)
		}
	}
	return out
}

func diffEventVersion(ev flex.Event) int64 {
	switch e := ev.(type) {
	case flex.FlexOfferOpened:
		return int64(e.Version)
	case flex.FlexOfferAccepted:
		return int64(e.Version)
	case flex.FlexOfferClosed:
		return int64(e.Version)
	}
	return 0
}

// checkOffers holds every offer, as the service reads it, to the model: state, reason, version, heads, the derived expired flag,
// one event for each transition at consecutive versions, one open offer for a key and no open offer without ground.
func (o *diffOr) checkOffers() {
	evByOffer := o.flexEventsByOffer()
	open := map[[2]string]int{}
	for _, of := range o.m.offers {
		got, err := o.a.fx.GetFlexOffer(context.Background(), of.id)
		if err != nil {
			o.fail("read offer: %v", err)
		}
		o.checkOffer(of, got, evByOffer[of.id])
		if of.state == "OPEN" {
			open[[2]string{o.sh(of.shift).id, of.path}]++
			if g := o.ground(of.shift, of.path, of.kind); g < 1 || o.m.cancelled[o.sh(of.shift).id] {
				// an expired window is allowed to stay open; ground is not
				o.fail("open offer %s without ground (%d) or on a cancelled shift: %+v", of.id, g, *of)
			}
		}
	}
	for k, n := range open {
		if n > 1 {
			o.fail("two open offers on %v", k)
		}
	}
}

func (o *diffOr) checkOffer(of *diffOffer, got views.FlexOfferDetailView, evs []flex.Event) {
	var who []string
	for _, a := range got.Acceptances {
		who = append(who, a.AssociateId)
	}
	if got.State != of.state || got.CloseReason != of.closeWhy || got.Version != of.version || !slices.Equal(who, of.accepted) {
		o.fail("offer %s: stored state=%s why=%s v=%d heads=%v; model state=%s why=%s v=%d heads=%v", of.id, got.State, got.CloseReason, got.Version, who, of.state, of.closeWhy, of.version, of.accepted)
	}
	if wantExpired := of.state == "OPEN" && !o.now.Before(of.closes); got.Expired != wantExpired {
		o.fail("offer %s: expired = %v, model %v", of.id, got.Expired, wantExpired)
	} else if wantExpired {
		o.st.expired++
	}
	if got.HeadsAccepted > got.HeadsOffered {
		o.fail("accepted above offered")
	}
	if got.Version != int64(1+len(of.accepted))+map[bool]int64{true: 0, false: 1}[of.state == "OPEN"] {
		o.fail("version law broken")
	}
	if len(evs) != of.events || int64(len(evs)) != got.Version {
		o.fail("offer %s has %d events, model %d, version %d", of.id, len(evs), of.events, got.Version)
	}
	for i, ev := range evs {
		if v := diffEventVersion(ev); v != int64(i+1) {
			o.fail("event %d of offer %s has version %d", i, of.id, v)
		}
	}
}

func diffIndexOf(ss []diffShift, id string) int {
	for i, s := range ss {
		if s.id == id {
			return i
		}
	}
	return -1
}

func TestDifferentialOracleOfTheFlexOffers(t *testing.T) {
	seqs, steps := 200, 30
	if v, err := strconv.Atoi(os.Getenv("FLEX_DIFF_SEQS")); err == nil && v > 0 {
		seqs = v
	}
	first := int64(1)
	if v, err := strconv.ParseInt(os.Getenv("FLEX_DIFF_FIRST"), 10, 64); err == nil && v > 0 {
		first = v
	}
	workers := 4
	if v, err := strconv.Atoi(os.Getenv("FLEX_DIFF_WORKERS")); err == nil && v > 0 {
		workers = v
	}
	chunk := 250
	var mu sync.Mutex
	var total diffStats
	sem := make(chan struct{}, workers)
	for from := 0; from < seqs; from += chunk {
		lo, hi := first+int64(from), first+int64(min(from+chunk, seqs))
		t.Run(fmt.Sprintf("seeds-%d", lo), func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			var st diffStats
			for seed := lo; seed < hi; seed++ {
				runDifferentialSeq(t, seed, steps, &st)
			}
			mu.Lock()
			total.add(st)
			mu.Unlock()
		})
	}
	t.Cleanup(func() { t.Logf("%d sequences x %d steps: %+v", seqs, steps, total) })
}

func (a *diffStats) add(b diffStats) {
	a.opened += b.opened
	a.vet += b.vet
	a.vto += b.vto
	a.accepted += b.accepted
	a.filled += b.filled
	a.gap += b.gap
	a.surplus += b.surplus
	a.cancelled += b.cancelled
	a.withdrawn += b.withdrawn
	a.replays += b.replays
	a.windowEnded += b.windowEnded
	a.vetRefusedByRule += b.vetRefusedByRule
	a.vtoNotSched += b.vtoNotSched
	a.toApproved += b.toApproved
	a.toRefused += b.toRefused
	a.refusedOpen += b.refusedOpen
	a.publishes += b.publishes
	a.rescheduled += b.rescheduled
	a.expired += b.expired
}

func runDifferentialSeq(t *testing.T, seed int64, steps int, st *diffStats) {
	start := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	if seed%3 == 0 {
		start = time.Date(2027, 3, 9, 12, 0, 0, 0, time.UTC) // inside the 7 days of notice of the first shifts
	}
	a, shifts := mkDiffEnv(t, true, start)
	b, shifts2 := mkDiffEnv(t, false, start)
	for i := range shifts {
		if shifts[i].id != shifts2[i].id {
			t.Fatalf("shift ids differ: %s %s", shifts[i].id, shifts2[i].id)
		}
	}
	o := &diffOr{hot: int(seed % 3), t: t, a: a, b: b, shifts: shifts, st: st, now: start, rng: rand.New(rand.NewSource(seed)),
		m: &diffModel{required: map[[2]string]int{}, mismatch: map[[2]string]bool{}, cancelled: map[string]bool{}, toWin: map[string][][2]time.Time{}}}
	o.log = append(o.log, fmt.Sprintf("seed=%d", seed))
	if o.rng.Intn(10) < 7 {
		o.publish()
	}
	for range steps {
		o.step()
	}
}

func (o *diffOr) pickShift() int {
	if o.rng.Intn(10) < 8 {
		return o.hot*4 + o.rng.Intn(4)
	}
	return o.rng.Intn(len(o.shifts))
}

func (o *diffOr) pickPath() string {
	if o.rng.Intn(10) < 7 {
		return "PICK"
	}
	return "PACK"
}

func (o *diffOr) pickWho() string {
	if o.rng.Intn(10) < 8 {
		var home []string
		for _, w := range diffWhos {
			if w.home == o.hot {
				home = append(home, w.id)
			}
		}
		return diffPickN(o.rng, home)
	}
	return diffPickN(o.rng, diffWhos).id
}
