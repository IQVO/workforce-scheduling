package usecases_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// A scenario is the state of one site drawn at random: who works there and what they hold, the shifts of a week, the plans,
// the rules, what is on the roster already, who is off and who cannot work, and whether the roster is published. It is data, so
// the same scenario builds the same state twice: the proposal is computed on one and applied on the other.
type scenario struct {
	people   []personSpec
	shifts   []shiftSpec
	plans    []planSpec
	policy   *policySpec
	existing []assignSpec
	timeOff  []offSpec
	blocked  []blockSpec
	publish  bool
}

type personSpec struct {
	home   string
	quals  []qualSpec
	absent bool
}

type qualSpec struct{ name, until string }

type shiftSpec struct {
	day        int
	start, end string
}

type planSpec struct {
	shift int
	path  string
	heads int
}

type policySpec struct{ rest, weekly, days int }

type assignSpec struct {
	person, shift int
	path          string
}

type offSpec struct{ person, day int }

type blockSpec struct{ person, shift int }

var (
	propPaths = []string{"PICK", "PACK"}
	propDays  = []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25", "2026-12-26", "2026-12-27"}
)

func drawScenario(rt *rapid.T) scenario {
	var sc scenario
	for i := 0; i < rapid.IntRange(0, 8).Draw(rt, "people"); i++ {
		p := personSpec{home: rapid.SampledFrom([]string{"WH1", "WH1", "WH1", "WH2"}).Draw(rt, "home"), absent: rapid.IntRange(0, 9).Draw(rt, "absent") == 0}
		for _, name := range propPaths {
			if rapid.Bool().Draw(rt, "holds") {
				p.quals = append(p.quals, qualSpec{name: name, until: rapid.SampledFrom([]string{"", "", "2026-12-23"}).Draw(rt, "until")})
			}
		}
		sc.people = append(sc.people, p)
	}
	sc.drawShiftsAndPlans(rt)
	if rapid.Bool().Draw(rt, "policy") {
		sc.policy = &policySpec{rest: rapid.SampledFrom([]int{0, 300, 660}).Draw(rt, "rest"), weekly: rapid.SampledFrom([]int{1200, 1800, 2400}).Draw(rt, "weekly"), days: rapid.SampledFrom([]int{2, 3, 5}).Draw(rt, "days")}
	}
	if len(sc.people) > 0 {
		sc.drawWhatIsInTheWay(rt)
	}
	sc.publish = rapid.Bool().Draw(rt, "publish")
	return sc
}

func (sc *scenario) drawShiftsAndPlans(rt *rapid.T) {
	for i := 0; i < rapid.IntRange(1, 7).Draw(rt, "shifts"); i++ {
		start := rapid.SampledFrom([]int{0, 5, 6, 8, 14, 20, 22}).Draw(rt, "start")
		length := rapid.SampledFrom([]int{4, 6, 8, 10}).Draw(rt, "length")
		sc.shifts = append(sc.shifts, shiftSpec{day: rapid.IntRange(0, 6).Draw(rt, "day"), start: fmt.Sprintf("%02d:00", start), end: fmt.Sprintf("%02d:00", (start+length)%24)})
	}
	for i := range sc.shifts {
		for _, path := range propPaths {
			if rapid.Bool().Draw(rt, "planned") {
				sc.plans = append(sc.plans, planSpec{shift: i, path: path, heads: rapid.IntRange(0, 4).Draw(rt, "heads")})
			}
		}
	}
}

// drawWhatIsInTheWay draws the assignments the roster holds already, the time off and the windows nobody can work.
func (sc *scenario) drawWhatIsInTheWay(rt *rapid.T) {
	for i := 0; i < rapid.IntRange(0, 8).Draw(rt, "existing"); i++ {
		sc.existing = append(sc.existing, assignSpec{person: rapid.IntRange(0, len(sc.people)-1).Draw(rt, "who"), shift: rapid.IntRange(0, len(sc.shifts)-1).Draw(rt, "on"), path: rapid.SampledFrom(append([]string{""}, propPaths...)).Draw(rt, "as")})
	}
	for i := 0; i < rapid.IntRange(0, 3).Draw(rt, "off"); i++ {
		sc.timeOff = append(sc.timeOff, offSpec{person: rapid.IntRange(0, len(sc.people)-1).Draw(rt, "off who"), day: rapid.IntRange(0, 6).Draw(rt, "off day")})
	}
	for i := 0; i < rapid.IntRange(0, 2).Draw(rt, "blocked"); i++ {
		sc.blocked = append(sc.blocked, blockSpec{person: rapid.IntRange(0, len(sc.people)-1).Draw(rt, "blocked who"), shift: rapid.IntRange(0, len(sc.shifts)-1).Draw(rt, "blocked on")})
	}
}

// build makes the state of the scenario through the use cases, ignoring what the roster refuses: the refusals are part of the
// state a planner meets. The site is WH1 and the schedule is `ref`.
func (sc scenario) build(t *testing.T) (*senv, []string) {
	e := newSchedEnv(t)
	e.open(ref)
	if sc.policy != nil {
		e.policy(func(c *usecases.SetWorkRulesCmd) {
			c.MinRestMinutes, c.MaxWeeklyMinutes, c.MaxConsecutiveDays, c.PublishNoticeDays = sc.policy.rest, sc.policy.weekly, sc.policy.days, 0
		})
	}
	for i, p := range sc.people {
		if p.absent {
			continue
		}
		e.person(fmt.Sprintf("P%d", i), p.home)
		for _, q := range p.quals {
			e.qualify(fmt.Sprintf("P%d", i), q.name, "2026-01-01", q.until)
		}
	}
	var shifts []string
	for i, s := range sc.shifts {
		shifts = append(shifts, e.shift("WH1", fmt.Sprintf("S%d", i), propDays[s.day], s.start, s.end))
	}
	for _, p := range sc.plans {
		e.plan(shifts[p.shift], p.path, p.heads)
	}
	off := usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: e.store.TimeOff(), Roster: e.store.Roster(), UoW: e.store, Clock: e.clock, Ids: memory.NewSeqIds(), Events: e.store})
	for _, o := range sc.timeOff {
		if v, err := off.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: fmt.Sprintf("P%d", o.person), Reason: "ANNUAL_LEAVE", Zone: "UTC", FromDate: propDays[o.day], ToDate: propDays[o.day]}); err == nil {
			_, _ = off.ApproveTimeOff(context.Background(), v.Id)
		}
	}
	for _, a := range sc.existing {
		_, _ = e.assign(ref, fmt.Sprintf("P%d", a.person), shifts[a.shift], a.path)
	}
	for _, b := range sc.blocked {
		s := sc.shifts[b.shift]
		e.avail.blocked[fmt.Sprintf("P%d", b.person)] = []schedule.Window{blockWindow(propDays[s.day], s.start)}
	}
	if sc.publish {
		_, _ = e.publish(ref)
	}
	return e, shifts
}

var propWeek = usecases.ProposalCmd{Site: "WH1", From: "2026-12-21", To: "2026-12-27"}

// openGaps is what the coverage says is left, shift and path by shift and path, from the rows the store holds.
func openGaps(e *senv, shifts []string) map[string]int {
	out := map[string]int{}
	for _, s := range shifts {
		for _, path := range propPaths {
			row, err := e.store.CoverageReader().Get(context.Background(), coverageKey(s, path))
			if err != nil {
				continue
			}
			if left := row.Required - row.Published - row.Draft; left > 0 && !row.SiteMismatch && !row.ShiftCancelled {
				out[s+"/"+path] = left
			}
		}
	}
	return out
}

func unfilledOf(v views.ProposalView) map[string]int {
	out := map[string]int{}
	for _, u := range v.Unfilled {
		out[u.ScheduledShiftId+"/"+u.PathId] += u.Missing
	}
	return out
}

// seen counts what the checks of a run met, so a property that never reaches a proposal, or never leaves a gap, fails.
type seen struct{ proposed, unfilled, partly int }

// The key invariant: every assignment of every proposal is accepted, in the order proposed, by the roster's own add-assignment
// use case on a copy of the same state; the proposal changes nothing and is the same when asked twice; it never proposes more
// heads than the gap and never an assignment that is on the roster; and what the coverage still lacks after the proposal is
// applied is exactly what the proposal said it left unfilled.
func TestPropEveryProposedAssignmentIsAcceptedByTheRosterAndTheGapsLeftAreTheOnesReported(t *testing.T) {
	var met seen
	reasons := map[string]bool{}
	rapid.Check(t, func(rt *rapid.T) {
		v := checkOneProposal(rt, drawScenario(rt), t)
		met.proposed += len(v.Proposed)
		met.unfilled += len(v.Unfilled)
		if len(v.Proposed) > 0 && len(v.Unfilled) > 0 {
			met.partly++
		}
		for _, u := range v.Unfilled {
			reasons[u.Reason] = true
		}
	})
	t.Logf("met: %d assignments proposed, %d gaps left, %d proposals with both; reasons %v", met.proposed, met.unfilled, met.partly, reasons)
	if met.proposed == 0 || met.unfilled == 0 || met.partly == 0 || len(reasons) < 3 {
		t.Fatalf("the property was not exercised: %+v, reasons %v", met, reasons)
	}
}

// checkOneProposal builds the scenario twice, asks for the proposal on one, applies it to the other through the roster's own
// use case and holds every claim of the property against what came back.
func checkOneProposal(rt *rapid.T, sc scenario, t *testing.T) views.ProposalView {
	asked, shifts := sc.build(t)
	copyOf, _ := sc.build(t)
	before := asked.fingerprint()
	if before != copyOf.fingerprint() {
		rt.Fatal("the same scenario built two states")
	}
	gaps := openGaps(asked, shifts)
	v, err := asked.proposer(nil).Propose(context.Background(), propWeek)
	if err != nil {
		rt.Fatalf("%v", err)
	}
	if again, err := asked.proposer(nil).Propose(context.Background(), propWeek); err != nil || fmt.Sprint(again) != fmt.Sprint(v) {
		rt.Fatalf("the same question twice: %v\n%+v\n%+v", err, v, again)
	}
	if asked.fingerprint() != before {
		rt.Fatal("a proposal changed the state")
	}
	per := map[string]int{}
	for _, p := range v.Proposed {
		k := p.ScheduledShiftId + "/" + p.IntendedPath
		if per[k]++; per[k] > gaps[k] {
			rt.Fatalf("%s: %d heads proposed for a gap of %d", k, per[k], gaps[k])
		}
	}
	for _, p := range v.Proposed {
		if _, err := copyOf.assign(ref, p.AssociateId, p.ScheduledShiftId, p.IntendedPath); err != nil {
			rt.Fatalf("the roster refuses the proposed %+v: %v\n%+v", p, err, v)
		}
	}
	if v.Truncated {
		rt.Fatal("a small scenario was truncated")
	}
	if after := openGaps(copyOf, shifts); fmt.Sprint(after) != fmt.Sprint(unfilledOf(v)) {
		rt.Fatalf("after applying, the coverage lacks %v; the proposal left %v\n%+v", after, unfilledOf(v), v)
	}
	return v
}

func coverageKey(shift, path string) coverage.Key {
	return coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path)}
}

// blockWindow is the hour a shift of the day starts in, which the associate cannot work.
func blockWindow(day, start string) schedule.Window {
	at, err := time.Parse(time.RFC3339, day+"T"+start+":00Z")
	if err != nil {
		panic(err)
	}
	return schedule.Window{Start: at, End: at.Add(time.Hour)}
}
