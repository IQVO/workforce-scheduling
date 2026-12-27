//go:build integration

package postgres_test

// The random states of the differential test of the use case, built through the REAL use cases over (1) the in-memory twin and (2)
// a real Postgres database (composition.NewUseCases, so the wiring is the one cmd/api boots), and a third Postgres database that
// the proposal is APPLIED to through the roster's own add-assignment use case. Checks: the two adapters propose byte for byte the
// same (shift ids replaced by site/code); none of the proposed assignments is refused by the roster over Postgres; and after
// applying, a new proposal finds nothing to add and leaves exactly the gaps the first one reported.
// PROPOSAL_PG_SEQS raises the number of states, PROPOSAL_PG_BASE moves the first seed:
//
//	PROPOSAL_PG_SEQS=300 go test -tags integration ./internal/adapters/outbound/postgres -run TestAProposalIsTheSameOverPostgresAndTheMemoryTwin -count=1 -timeout 60m

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

type pvSite struct {
	code, zone string
	dst        time.Time
}

var pvSites = []pvSite{
	{"WH1", "America/New_York", time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)},
	{"WH2", "Europe/Lisbon", time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC)},
	{"WH3", "Australia/Sydney", time.Date(2027, 4, 4, 0, 0, 0, 0, time.UTC)},
}

var pvPaths = []string{"PICK", "PACK"}

// per-site shift template: day offset from the DST day, start h:m, end day offset, end h:m
type pvDef struct {
	code       string
	d0, sh, sm int
	d1, eh, em int
	inP        bool
}

var pvDefs = []pvDef{
	{"PD", -2, 8, 0, -2, 16, 0, true},
	{"PN", -2, 22, 0, -1, 6, 0, true},
	{"D1", -1, 8, 0, -1, 16, 0, false},
	{"N1", -1, 22, 0, 0, 6, 0, false},
	{"X", 0, 0, 30, 0, 5, 0, false},
	{"E", 0, 14, 0, 0, 22, 0, false},
	{"N2", 0, 22, 0, 1, 6, 0, false},
	{"D3", 1, 8, 0, 1, 16, 0, false},
	{"L", 1, 12, 0, 1, 20, 0, false},
	{"N3", 1, 22, 0, 2, 6, 0, false},
	{"F", 3, 8, 0, 3, 16, 0, false},
}

type pvShift struct {
	id         string
	site, def  int
	date       string
	start, end time.Time
	minutes    int
	inP        bool
}

type pvStep struct {
	kind                         string // assign, timeoff, block, publish
	who, site, shift, path, dayo int
}

type pvSpec struct {
	homes     [6]int
	absent    [6]bool
	quals     [6][2][2]string // [who][path] = from, until ("" none); from "-" = does not hold
	policy    [3][4]int       // rest, weekly, consec, enabled(0/1)
	heads     map[[3]int]int  // site, def, path
	cancel    [3]int
	steps     []pvStep
	site      int
	lo, hi    int // window as day offsets from the DST day
	pathAsked int // -1 none, else path index
}

func pvDay(s pvSite, off int) string { return s.dst.AddDate(0, 0, off).Format("2006-01-02") }

func pvDraw(rng *rand.Rand) pvSpec { //nolint:gocognit,cyclop // a random state is built by one draw for each rule of the roster; splitting it would hide the sequence the seed fixes
	var sp pvSpec
	for i := range sp.homes {
		sp.homes[i] = rng.Intn(3)
		if i < 3 {
			sp.homes[i] = []int{0, 0, 1}[rng.Intn(3)]
		}
		sp.absent[i] = rng.Intn(14) == 0
		for p := 0; p < 2; p++ {
			if rng.Intn(5) == 0 {
				sp.quals[i][p] = [2]string{"-", ""}
				continue
			}
			s := pvSites[sp.homes[i]]
			from := []string{"2027-01-01", "2027-01-01", "2027-01-01", pvDay(s, 0), pvDay(s, 1)}[rng.Intn(5)]
			until := []string{"", "", "", pvDay(s, -1), pvDay(s, 0), pvDay(s, 1), pvDay(s, 2)}[rng.Intn(7)]
			sp.quals[i][p] = [2]string{from, until}
		}
	}
	for s := range sp.policy {
		sp.policy[s] = [4]int{[]int{0, 480, 660, 720, 1200}[rng.Intn(5)], []int{720, 960, 1500, 2400}[rng.Intn(4)], []int{1, 2, 3, 5}[rng.Intn(4)], 1}
		if rng.Intn(6) == 0 {
			sp.policy[s][3] = 0
		}
	}
	sp.heads = map[[3]int]int{}
	for s := 0; s < 3; s++ {
		sp.cancel[s] = -1
		if rng.Intn(6) == 0 {
			sp.cancel[s] = 2 + rng.Intn(len(pvDefs)-2)
		}
		for d := 2; d < len(pvDefs); d++ {
			for p := 0; p < 2; p++ {
				if rng.Intn(10) < 7 {
					sp.heads[[3]int{s, d, p}] = rng.Intn(4)
				}
			}
		}
	}
	n := 2 + rng.Intn(14)
	for i := 0; i < n; i++ {
		st := pvStep{who: rng.Intn(6), site: rng.Intn(3), shift: rng.Intn(len(pvDefs)), path: rng.Intn(3) - 1, dayo: rng.Intn(5) - 2}
		if rng.Intn(3) > 0 {
			st.site = sp.homes[st.who]
		}
		switch r := rng.Intn(12); {
		case r < 8:
			st.kind = "assign"
		case r < 10:
			st.kind = "timeoff"
		case r < 11:
			st.kind = "block"
		default:
			st.kind = "publish"
		}
		sp.steps = append(sp.steps, st)
	}
	sp.site = rng.Intn(3)
	w := [][2]int{{-1, 1}, {0, 1}, {-1, 3}, {1, 3}, {0, 0}, {-1, 2}}[rng.Intn(6)]
	sp.lo, sp.hi = w[0], w[1]
	sp.pathAsked = rng.Intn(3) - 1
	return sp
}

// pvEnv is a set of use cases over either adapter, built from one spec.
type pvEnv struct {
	cal      *usecases.Service
	svc      *usecases.ScheduleService
	off      *usecases.TimeOffService
	rec      *usecases.RecordLabourRequirement
	profiles *usecases.ProfileService
	rules    *usecases.RulesService
	prop     *usecases.ProposalService
	clock    *memory.FixedClock
	shifts   [][]pvShift
	label    map[string]string // shift id -> site/date/code
}

func pvPanic(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }

func pvRef(site int, inP bool) usecases.ScheduleRef {
	s := pvSites[site]
	if inP {
		return usecases.ScheduleRef{Site: s.code, From: pvDay(s, -29), To: pvDay(s, -2)}
	}
	return usecases.ScheduleRef{Site: s.code, From: pvDay(s, -1), To: pvDay(s, 27)}
}

func pvMemory() *pvEnv {
	s := memory.NewStore()
	clk := memory.NewFixedClock(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC))
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	av := availability.NoTimeOff{}
	e := &pvEnv{clock: clk}
	e.svc = usecases.NewScheduleService(usecases.ScheduleDeps{Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: av,
		UoW: s, Clock: clk, Events: s, Coverage: s.Coverage(), Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg)})
	e.cal = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s})
	e.off = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: s.TimeOff(), Roster: s.Roster(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s})
	e.rec = &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: clk, Events: s}
	e.profiles = usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: clk, Events: s})
	e.rules = usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: clk, Events: s})
	e.prop = usecases.NewProposalService(usecases.ProposalDeps{Snapshot: s, Reader: s.ProposalReader(), Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(),
		Availability: av, Strategy: usecases.GreedyStrategy{}, Clock: clk})
	return e
}

func pvPostgres(t *testing.T) *pvEnv {
	pool := pgtest.NewPool(t)
	clk := memory.NewFixedClock(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC))
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	uc := composition.NewUseCases(pool, cfg, clk)
	return &pvEnv{clock: clk, cal: uc.Calendar, svc: uc.Schedules, off: uc.TimeOff, rec: uc.RecordLabour, profiles: uc.Profiles, rules: uc.Rules, prop: uc.Proposals}
}

func pvBuild(e *pvEnv, sp pvSpec, noBlock bool) { //nolint:gocognit,cyclop // a random state is built by one draw for each rule of the roster; splitting it would hide the sequence the seed fixes
	ctx := context.Background()
	for si, site := range pvSites {
		if sp.policy[si][3] == 1 {
			if _, _, err := e.rules.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: site.code, MaxShiftMinutes: 720, MinRestMinutes: sp.policy[si][0], MaxWeeklyMinutes: sp.policy[si][1], MaxConsecutiveDays: sp.policy[si][2], PublishNoticeDays: 0}); err != nil {
				pvPanic("rules: %v", err)
			}
		}
	}
	for i := 0; i < 6; i++ {
		if sp.absent[i] {
			continue
		}
		id := fmt.Sprintf("A%d", i+1)
		if _, err := e.profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: pvSites[sp.homes[i]].code, Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}}); err != nil {
			pvPanic("profile: %v", err)
		}
		for p, name := range pvPaths {
			q := sp.quals[i][p]
			if q[0] == "-" {
				continue
			}
			_, _ = e.profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: q[0], ValidUntil: q[1]})
		}
	}
	e.shifts = make([][]pvShift, 3)
	e.label = map[string]string{}
	for si, site := range pvSites {
		loc, _ := time.LoadLocation(site.zone)
		for di, d := range pvDefs {
			a := site.dst.AddDate(0, 0, d.d0)
			b := site.dst.AddDate(0, 0, d.d1)
			st := time.Date(a.Year(), a.Month(), a.Day(), d.sh, d.sm, 0, 0, loc)
			en := time.Date(b.Year(), b.Month(), b.Day(), d.eh, d.em, 0, 0, loc)
			v, err := e.cal.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: site.code, Code: d.code, Date: st.Format("2006-01-02"), Window: usecases.WindowInput{Start: st.Format(time.RFC3339), End: en.Format(time.RFC3339)}})
			if err != nil {
				pvPanic("declare %s %s: %v", site.code, d.code, err)
			}
			e.shifts[si] = append(e.shifts[si], pvShift{id: v.Id, site: si, def: di, date: st.Format("2006-01-02"), start: st.UTC(), end: en.UTC(), minutes: int(en.Sub(st) / time.Minute), inP: d.inP})
			e.label[v.Id] = site.code + "/" + d.code
		}
		for _, inP := range []bool{true, false} {
			if _, err := e.svc.OpenSchedule(ctx, pvRef(si, inP)); err != nil {
				pvPanic("open: %v", err)
			}
		}
	}
	ver := int64(0)
	for si := range pvSites {
		for di := 2; di < len(pvDefs); di++ {
			for p, name := range pvPaths {
				h, ok := sp.heads[[3]int{si, di, p}]
				if !ok {
					continue
				}
				ver++
				r := coverage.Requirement{
					Key:          coverage.PlanKey{Site: shared.SiteCode(pvSites[si].code), ShiftId: "PLAN-" + e.shifts[si][di].id, Path: shared.QualificationName(name)},
					PlannedHeads: h, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(e.shifts[si][di].id), Version: ver,
				}
				if _, err := e.rec.Execute(ctx, fmt.Sprintf("rv-%d", ver), r); err != nil {
					pvPanic("plan: %v", err)
				}
			}
		}
		if sp.cancel[si] >= 0 {
			if _, err := e.cal.CancelShift(ctx, e.shifts[si][sp.cancel[si]].id, "WEATHER"); err != nil {
				pvPanic("cancel: %v", err)
			}
		}
	}
	for _, st := range sp.steps {
		sh := e.shifts[st.site][st.shift]
		who := fmt.Sprintf("A%d", st.who+1)
		switch st.kind {
		case "assign":
			path := ""
			if st.path >= 0 && st.path < 2 {
				path = pvPaths[st.path]
			}
			_, _ = e.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: pvRef(st.site, sh.inP), AssociateId: who, ScheduledShiftId: sh.id, IntendedPath: path})
		case "timeoff":
			site := pvSites[st.site]
			ds := pvDay(site, st.dayo)
			if v, err := e.off.RequestTimeOff(ctx, usecases.RequestTimeOffCmd{Site: site.code, AssociateId: who, Reason: "OTHER", Zone: site.zone, FromDate: ds, ToDate: ds}); err == nil {
				_, _ = e.off.ApproveTimeOff(ctx, v.Id)
			}
		case "block":
		case "publish":
			_, _ = e.svc.PublishSchedule(ctx, pvRef(st.site, false))
		}
	}
}

// pvView renders a proposal with ids replaced by the site/code of the shift, so two adapters can be compared.
func (e *pvEnv) pvView(v views.ProposalView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s-%s sched %s-%s %s v%d trunc=%v\n", v.Site, v.From, v.To, v.ScheduleFrom, v.ScheduleTo, v.ScheduleStatus, v.ScheduleVersion, v.Truncated)
	for _, p := range v.Proposed {
		fmt.Fprintf(&b, "+ %s %s %s %s %s %s\n", p.AssociateId, e.label[p.ScheduledShiftId], p.IntendedPath, p.ShiftDate, p.ShiftStart, p.ShiftEnd)
	}
	for _, u := range v.Unfilled {
		fmt.Fprintf(&b, "- %s %s missing=%d %s %s\n", e.label[u.ScheduledShiftId], u.PathId, u.Missing, u.Reason, u.Rule)
	}
	return b.String()
}

func pvOne(t *testing.T, seed int64) string {
	sp := pvDraw(rand.New(rand.NewSource(seed)))
	// the state has no window an associate cannot work: the adapter that ships blocks nothing (availability.NoTimeOff)
	mem, pg, applied := pvMemory(), pvPostgres(t), pvPostgres(t)
	pvBuild(mem, sp, true)
	pvBuild(pg, sp, true)
	pvBuild(applied, sp, true)
	site := pvSites[sp.site]
	cmd := usecases.ProposalCmd{Site: site.code, From: pvDay(site, sp.lo), To: pvDay(site, sp.hi)}
	if sp.pathAsked >= 0 {
		cmd.Paths = []string{pvPaths[sp.pathAsked]}
	}
	ctx := context.Background()
	vm, err := mem.prop.Propose(ctx, cmd)
	if err != nil {
		return fmt.Sprintf("seed %d: memory propose: %v", seed, err)
	}
	vp, err := pg.prop.Propose(ctx, cmd)
	if err != nil {
		return fmt.Sprintf("seed %d: postgres propose: %v", seed, err)
	}
	// schedule version/status and shift codes are the same; ids differ, so compare the rendered form
	if a, b := mem.pvView(vm), pg.pvView(vp); a != b {
		return fmt.Sprintf("seed %d: THE TWO ADAPTERS PROPOSE DIFFERENTLY\nmemory:\n%s\npostgres:\n%s", seed, a, b)
	}
	if again, err := pg.prop.Propose(ctx, cmd); err != nil || pg.pvView(again) != pg.pvView(vp) {
		return fmt.Sprintf("seed %d: postgres is not deterministic", seed)
	}
	// apply on the third database through the roster's real use case over Postgres
	vb, err := applied.prop.Propose(ctx, cmd)
	if err != nil {
		return fmt.Sprintf("seed %d: propose on the third: %v", seed, err)
	}
	for _, p := range vb.Proposed {
		if _, err := applied.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: usecases.ScheduleRef{Site: vb.Site, From: vb.ScheduleFrom, To: vb.ScheduleTo}, AssociateId: p.AssociateId, ScheduledShiftId: p.ScheduledShiftId, IntendedPath: p.IntendedPath}); err != nil {
			return fmt.Sprintf("seed %d: THE ROSTER (Postgres) REFUSES the proposed %+v: %v", seed, p, err)
		}
	}
	after, err := applied.prop.Propose(ctx, cmd)
	if err != nil {
		return fmt.Sprintf("seed %d: propose after: %v", seed, err)
	}
	if len(after.Proposed) != 0 {
		return fmt.Sprintf("seed %d: after applying, the proposal still finds %d to add: %v", seed, len(after.Proposed), after.Proposed)
	}
	pvStats.n++
	pvStats.proposed += len(vb.Proposed)
	pvStats.unfilled += len(vb.Unfilled)
	got, want := map[string]int{}, map[string]int{}
	for _, u := range after.Unfilled {
		got[applied.label[u.ScheduledShiftId]+"/"+u.PathId] += u.Missing
	}
	for _, u := range vb.Unfilled {
		want[applied.label[u.ScheduledShiftId]+"/"+u.PathId] += u.Missing
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Sprintf("seed %d: gaps after applying %v, unfilled by the proposal %v", seed, got, want)
	}
	return ""
}

var pvStats struct{ n, proposed, unfilled int }

func TestAProposalIsTheSameOverPostgresAndTheMemoryTwin(t *testing.T) {
	seqs := 30
	if s := os.Getenv("PROPOSAL_PG_SEQS"); s != "" {
		seqs, _ = strconv.Atoi(s)
	}
	base := 0
	if s := os.Getenv("PROPOSAL_PG_BASE"); s != "" {
		base, _ = strconv.Atoi(s)
	}
	failed := 0
	for i := 0; i < seqs && failed < 5; i++ {
		seed := int64(base + i)
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					failed++
					t.Errorf("seed %d: PANIC %v", seed, r)
				}
			}()
			if f := pvOne(t, seed); f != "" {
				failed++
				t.Error(f)
			}
		})
	}
	t.Logf("seeds ok %d of %d; proposed %d unfilled %d", pvStats.n, seqs, pvStats.proposed, pvStats.unfilled)
}
