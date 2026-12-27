package usecases_test

// A differential oracle for the schedule proposal. 3 sites (New York / Lisbon / Sydney) x 6 associates x a window around each site's
// DST day, a night shift crossing it, two schedules per site (the proposal's and the one before it, so bookings in OTHER schedules
// matter), existing assignments, time off in the zone of any site, qualifications that start or end inside the window, windows
// nobody can work, cancelled shifts, rest / weekly / consecutive limits or none, draft or published, and a cut of the candidates.
//
// Per sequence three twins are built from the same spec:
//   A  asks for the proposal (twice: same bytes; state unchanged)
//   B  the proposal is applied, in order, through the roster's real add-assignment use case: none may be refused
//   C  a REFERENCE greedy written here from ADR 0020 only: gaps by day/start/id/path, candidates by minutes in the window, shifts on
//      the day and id, EVERY qualified associate tried; each try goes through the roster's real use case on C.
// Checks: when the proposal is not truncated its proposed list and its unfilled gaps (shift, path, missing, reason, rule) equal the
// reference's, B and C end in the same state, and after C nobody is accepted on a gap the proposal reported (maximality); when it is
// truncated (the cut can matter) none of the proposed assignments is refused. PROPOSAL_ORACLE_SEQS raises the count (the review ran
// 100,000 of these in 1365 s), PROPOSAL_ORACLE_WORKERS and PROPOSAL_ORACLE_BASE move the work.
//
//	PROPOSAL_ORACLE_SEQS=100000 PROPOSAL_ORACLE_WORKERS=6 go test ./internal/application/usecases -run TestTheProposalIsTheReferenceGreedy -count=1 -timeout 3h

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

type poSite struct {
	code, zone string
	dst        time.Time
}

var poSites = []poSite{
	{"WH1", "America/New_York", time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)},
	{"WH2", "Europe/Lisbon", time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC)},
	{"WH3", "Australia/Sydney", time.Date(2027, 4, 4, 0, 0, 0, 0, time.UTC)},
}

var poPaths = []string{"PICK", "PACK"}

// per-site shift template: day offset from the DST day, start h:m, end day offset, end h:m
type poDef struct {
	code       string
	d0, sh, sm int
	d1, eh, em int
	inP        bool
}

var poDefs = []poDef{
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

type poShift struct {
	id         string
	site, def  int
	date       string
	start, end time.Time
	minutes    int
	inP        bool
}

type poStep struct {
	kind                         string // assign, timeoff, block, publish
	who, site, shift, path, dayo int
}

type poSpec struct {
	homes     [6]int
	absent    [6]bool
	quals     [6][2][2]string // [who][path] = from, until ("" none); from "-" = does not hold
	policy    [3][4]int       // rest, weekly, consec, enabled(0/1)
	heads     map[[3]int]int  // site, def, path
	cancel    [3]int
	steps     []poStep
	site      int
	lo, hi    int // window as day offsets from the DST day
	pathAsked int // -1 none, else path index
	cut       int // the candidates tried: 0 the default, else that many of the qualified ones
}

func poDay(s poSite, off int) string { return s.dst.AddDate(0, 0, off).Format("2006-01-02") }

func poDraw(rng *rand.Rand) poSpec { //nolint:gocognit,cyclop // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	var sp poSpec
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
			s := poSites[sp.homes[i]]
			from := []string{"2027-01-01", "2027-01-01", "2027-01-01", poDay(s, 0), poDay(s, 1)}[rng.Intn(5)]
			until := []string{"", "", "", poDay(s, -1), poDay(s, 0), poDay(s, 1), poDay(s, 2)}[rng.Intn(7)]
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
			sp.cancel[s] = 2 + rng.Intn(len(poDefs)-2)
		}
		for d := 2; d < len(poDefs); d++ {
			for p := 0; p < 2; p++ {
				if rng.Intn(10) < 7 {
					sp.heads[[3]int{s, d, p}] = rng.Intn(4)
				}
			}
		}
	}
	n := 2 + rng.Intn(14)
	for i := 0; i < n; i++ {
		st := poStep{who: rng.Intn(6), site: rng.Intn(3), shift: rng.Intn(len(poDefs)), path: rng.Intn(3) - 1, dayo: rng.Intn(5) - 2}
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
	sp.cut = []int{0, 0, 1, 2, 3, 4, 5}[rng.Intn(7)]
	return sp
}

type poEnv struct {
	st     *memory.Store
	clock  *memory.FixedClock
	avail  *scriptedAvailability
	cal    *usecases.Service
	svc    *usecases.ScheduleService
	off    *usecases.TimeOffService
	shifts [][]poShift // [site][def]
}

func poPanic(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }

func poRef(site int, inP bool) usecases.ScheduleRef {
	s := poSites[site]
	if inP {
		return usecases.ScheduleRef{Site: s.code, From: poDay(s, -29), To: poDay(s, -2)}
	}
	return usecases.ScheduleRef{Site: s.code, From: poDay(s, -1), To: poDay(s, 27)}
}

func poBuild(sp poSpec) *poEnv { //nolint:gocognit,cyclop // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	ctx := context.Background()
	s := memory.NewStore()
	clk := memory.NewFixedClock(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC))
	e := &poEnv{st: s, clock: clk, avail: &scriptedAvailability{blocked: map[string][]schedule.Window{}}}
	deps := usecases.ScheduleDeps{Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: e.avail,
		UoW: s, Clock: clk, Events: s, Coverage: s.Coverage(), Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, floorConfig())}
	e.svc = usecases.NewScheduleService(deps)
	e.cal = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s})
	e.off = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: s.TimeOff(), Roster: s.Roster(), UoW: s, Clock: clk, Ids: memory.NewSeqIds(), Events: s})
	rec := &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: clk, Events: s}
	profiles := usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: clk, Events: s})
	rl := usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: clk, Events: s})
	for si, site := range poSites {
		if sp.policy[si][3] == 1 {
			if _, _, err := rl.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: site.code, MaxShiftMinutes: 720, MinRestMinutes: sp.policy[si][0], MaxWeeklyMinutes: sp.policy[si][1], MaxConsecutiveDays: sp.policy[si][2], PublishNoticeDays: 0}); err != nil {
				poPanic("rules: %v", err)
			}
		}
	}
	for i := 0; i < 6; i++ {
		if sp.absent[i] {
			continue
		}
		id := fmt.Sprintf("A%d", i+1)
		if _, err := profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: poSites[sp.homes[i]].code, Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}}); err != nil {
			poPanic("profile: %v", err)
		}
		for p, name := range poPaths {
			q := sp.quals[i][p]
			if q[0] == "-" {
				continue
			}
			_, _ = profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: q[0], ValidUntil: q[1]})
		}
	}
	e.shifts = make([][]poShift, 3)
	for si, site := range poSites {
		loc, _ := time.LoadLocation(site.zone)
		for di, d := range poDefs {
			a := site.dst.AddDate(0, 0, d.d0)
			b := site.dst.AddDate(0, 0, d.d1)
			st := time.Date(a.Year(), a.Month(), a.Day(), d.sh, d.sm, 0, 0, loc)
			en := time.Date(b.Year(), b.Month(), b.Day(), d.eh, d.em, 0, 0, loc)
			v, err := e.cal.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: site.code, Code: d.code, Date: st.Format("2006-01-02"), Window: usecases.WindowInput{Start: st.Format(time.RFC3339), End: en.Format(time.RFC3339)}})
			if err != nil {
				poPanic("declare %s %s: %v", site.code, d.code, err)
			}
			e.shifts[si] = append(e.shifts[si], poShift{id: v.Id, site: si, def: di, date: st.Format("2006-01-02"), start: st.UTC(), end: en.UTC(), minutes: int(en.Sub(st) / time.Minute), inP: d.inP})
		}
		for _, inP := range []bool{true, false} {
			if _, err := e.svc.OpenSchedule(ctx, poRef(si, inP)); err != nil {
				poPanic("open: %v", err)
			}
		}
	}
	ver := int64(0)
	for si := range poSites {
		for di := 2; di < len(poDefs); di++ {
			for p, name := range poPaths {
				h, ok := sp.heads[[3]int{si, di, p}]
				if !ok {
					continue
				}
				ver++
				r := planFor(e.shifts[si][di].id, name, h, ver)
				r.Key.Site, r.Key.ShiftId = shared.SiteCode(poSites[si].code), fmt.Sprintf("PLAN-%s", e.shifts[si][di].id)
				if _, err := rec.Execute(ctx, fmt.Sprintf("rv-%d", ver), r); err != nil {
					poPanic("plan: %v", err)
				}
			}
		}
		if sp.cancel[si] >= 0 {
			if _, err := e.cal.CancelShift(ctx, e.shifts[si][sp.cancel[si]].id, "WEATHER"); err != nil {
				poPanic("cancel: %v", err)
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
				path = poPaths[st.path]
			}
			_, _ = e.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: poRef(st.site, sh.inP), AssociateId: who, ScheduledShiftId: sh.id, IntendedPath: path})
		case "timeoff":
			site := poSites[st.site]
			ds := poDay(site, st.dayo)
			if v, err := e.off.RequestTimeOff(ctx, usecases.RequestTimeOffCmd{Site: site.code, AssociateId: who, Reason: "OTHER", Zone: site.zone, FromDate: ds, ToDate: ds}); err == nil {
				_, _ = e.off.ApproveTimeOff(ctx, v.Id)
			}
		case "block":
			e.avail.blocked[who] = append(e.avail.blocked[who], schedule.Window{Start: sh.start.Add(-time.Hour), End: sh.start.Add(time.Hour)})
		case "publish":
			_, _ = e.svc.PublishSchedule(ctx, poRef(st.site, false))
		}
	}
	return e
}

func (e *poEnv) proposer(candidates int) *usecases.ProposalService {
	s := e.st
	return usecases.NewProposalService(usecases.ProposalDeps{Snapshot: s, Reader: s.ProposalReader(), Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(),
		Availability: e.avail, Strategy: usecases.GreedyStrategy{}, Clock: e.clock, Limits: usecases.ProposalLimits{Candidates: candidates}})
}

func poFinger(e *poEnv) string {
	rows, err := e.st.Schedules().List(context.Background(), repository.ScheduleFilter{Limit: 10000})
	if err != nil {
		poPanic("list: %v", err)
	}
	var out []string
	for _, r := range rows {
		sc, err := e.st.Schedules().Get(context.Background(), r.Key)
		if err != nil {
			poPanic("get: %v", err)
		}
		sn := sc.Snapshot()
		var es []string
		for _, en := range sn.Assignments {
			es = append(es, fmt.Sprintf("%s/%s/%s", en.AssociateId, en.ScheduledShiftId, en.IntendedPath))
		}
		sort.Strings(es)
		out = append(out, fmt.Sprintf("%s %s %v", r.Key, sn.Status, es))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// gaps as the coverage read model says them, for the site and window, in the documented order
type poGap struct {
	sh      poShift
	path    string
	missing int
}

func poGaps(e *poEnv, sp poSpec) []poGap { //nolint:gocognit // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	var out []poGap
	for _, sh := range e.shifts[sp.site] {
		if sh.def < 2 {
			continue
		}
		site := poSites[sp.site]
		if sh.date < poDay(site, sp.lo) || sh.date > poDay(site, sp.hi) {
			continue
		}
		for p, name := range poPaths {
			if sp.pathAsked >= 0 && sp.pathAsked != p {
				continue
			}
			row, err := e.st.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(sh.id), Path: shared.QualificationName(name)})
			if err != nil {
				continue
			}
			if left := row.Required - row.Published - row.Draft; left > 0 && !row.SiteMismatch && !row.ShiftCancelled {
				out = append(out, poGap{sh, name, left})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.sh.date != b.sh.date {
			return a.sh.date < b.sh.date
		}
		if !a.sh.start.Equal(b.sh.start) {
			return a.sh.start.Before(b.sh.start)
		}
		if a.sh.id != b.sh.id {
			return a.sh.id < b.sh.id
		}
		return a.path < b.path
	})
	return out
}

type poKind int

const (
	kNotQ poKind = iota
	kOff
	kUnavail
	kBooked
	kRule
)

func poClassify(err error) (poKind, string) {
	switch {
	case errors.Is(err, schedule.ErrNoProfile), errors.Is(err, schedule.ErrHomeSiteMismatch), errors.Is(err, schedule.ErrQualificationMissing):
		return kNotQ, ""
	case errors.Is(err, schedule.ErrAssignmentInsideTimeOff):
		return kOff, ""
	case errors.Is(err, schedule.ErrAssociateUnavailable):
		return kUnavail, ""
	case errors.Is(err, schedule.ErrDoubleBooked), errors.Is(err, schedule.ErrAlreadyAssigned):
		return kBooked, ""
	case errors.Is(err, schedule.ErrRestRule):
		return kRule, "rest-rule-broken"
	case errors.Is(err, schedule.ErrWeeklyMinutes):
		return kRule, "weekly-minutes-exceeded"
	case errors.Is(err, schedule.ErrConsecutiveDays):
		return kRule, "consecutive-days-exceeded"
	}
	poPanic("the roster refused with something unclassified: %v", err)
	return 0, ""
}

type poWant struct{ associate, shift, path string }
type poLeft struct {
	shift, path string
	missing     int
	reason      string
	rule        string
}

// poReference is the greedy of the ADR run through the roster's REAL use case on env c.
func poReference(c *poEnv, sp poSpec) ([]poWant, []poLeft) { //nolint:gocognit,cyclop // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	ctx := context.Background()
	site := poSites[sp.site]
	lo, hi := poDay(site, sp.lo), poDay(site, sp.hi)
	byId := map[string]poShift{}
	for _, l := range c.shifts {
		for _, s := range l {
			byId[s.id] = s
		}
	}
	mins := map[string]int{}
	days := map[string]map[string]int{}
	count := func(who, shiftId string) {
		s := byId[shiftId]
		if s.date < lo || s.date > hi {
			return
		}
		mins[who] += s.minutes
		if days[who] == nil {
			days[who] = map[string]int{}
		}
		days[who][s.date]++
	}
	for si := range poSites {
		for _, inP := range []bool{true, false} {
			v, err := c.svc.GetSchedule(ctx, poRef(si, inP))
			if err != nil {
				poPanic("get schedule: %v", err)
			}
			for _, a := range v.Assignments {
				count(a.AssociateId, a.ScheduledShiftId)
			}
		}
	}
	siteHas := false
	for i := 0; i < 6; i++ {
		if !sp.absent[i] && sp.homes[i] == sp.site {
			siteHas = true
		}
	}
	var wants []poWant
	var lefts []poLeft
	gaps := poGaps(c, sp)
	wanted := map[string]bool{}
	for _, g := range gaps {
		wanted[g.path] = true
	}
	// the pool a proposal draws on (ADR 0020 decision 14/15): home site = the site, holds a WANTED path at some day of the window
	var pool []string
	profs, err := c.st.Profiles().GetMany(ctx, []shared.AssociateId{"A1", "A2", "A3", "A4", "A5", "A6"})
	if err != nil {
		poPanic("profiles: %v", err)
	}
	for _, id := range []string{"A1", "A2", "A3", "A4", "A5", "A6"} {
		pr, ok := profs[shared.AssociateId(id)]
		if !ok {
			continue
		}
		sn := pr.Snapshot()
		if sn.HomeSite != site.code {
			continue
		}
		for _, q := range sn.Qualifications {
			if wanted[q.Name] && q.ValidFrom <= hi && (q.ValidUntil == "" || q.ValidUntil >= lo) {
				pool = append(pool, id)
				break
			}
		}
	}
	holdsThatDay := func(id, path, date string) bool {
		pr, ok := profs[shared.AssociateId(id)]
		if !ok {
			return false
		}
		sn := pr.Snapshot()
		if sn.HomeSite != site.code {
			return false
		}
		for _, q := range sn.Qualifications {
			if q.Name == path && q.ValidFrom <= date && (q.ValidUntil == "" || q.ValidUntil >= date) {
				return true
			}
		}
		return false
	}
	for _, g := range gaps {
		ids := pool
		missing, qualified := g.missing, 0
		var kinds [5]bool
		rules := map[string]bool{}
		order := slices.Clone(ids)
		sort.SliceStable(order, func(i, j int) bool {
			a, b := order[i], order[j]
			if mins[a] != mins[b] {
				return mins[a] < mins[b]
			}
			if days[a][g.sh.date] != days[b][g.sh.date] {
				return days[a][g.sh.date] < days[b][g.sh.date]
			}
			return a < b
		})
		for _, who := range order {
			if missing == 0 {
				break
			}
			_, err := c.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: poRef(sp.site, false), AssociateId: who, ScheduledShiftId: g.sh.id, IntendedPath: g.path})
			if err == nil {
				count(who, g.sh.id)
				wants = append(wants, poWant{who, g.sh.id, g.path})
				missing--
				qualified++
				continue
			}
			k, rule := poClassify(err)
			if errors.Is(err, schedule.ErrAlreadyAssigned) && !holdsThatDay(who, g.path, g.sh.date) {
				k = kNotQ // on the shift, but not qualified that day: the roster says "already assigned" first
			}
			if k != kNotQ {
				qualified++
				kinds[k] = true
				if rule != "" {
					rules[rule] = true
				}
			}
		}
		if missing == 0 {
			continue
		}
		l := poLeft{shift: g.sh.id, path: g.path, missing: missing}
		only := func(k poKind) bool {
			for i, m := range kinds {
				if m != (poKind(i) == k) {
					return false
				}
			}
			return true
		}
		none := !slices.Contains(kinds[:], true)
		switch {
		case qualified == 0 && !siteHas:
			l.reason = "NO_ASSOCIATE_AT_SITE"
		case qualified == 0:
			l.reason = "NO_QUALIFIED_ASSOCIATE"
		case none:
			l.reason = "NOT_ENOUGH_QUALIFIED"
		case only(kOff):
			l.reason = "ALL_QUALIFIED_ON_TIME_OFF"
		case only(kUnavail):
			l.reason = "ALL_QUALIFIED_UNAVAILABLE"
		case only(kBooked):
			l.reason = "ALL_QUALIFIED_BOOKED"
		case only(kRule):
			l.reason = "ALL_QUALIFIED_BREAK_A_WORK_RULE"
			for _, r := range []string{"rest-rule-broken", "weekly-minutes-exceeded", "consecutive-days-exceeded"} {
				if rules[r] {
					l.rule = r
					break
				}
			}
		default:
			l.reason = "ALL_QUALIFIED_BLOCKED"
		}
		lefts = append(lefts, l)
	}
	return wants, lefts
}

var poStats struct{ seqs, proposed, unfilled, both, dstShift, nonEmpty, truncated, cutEqual atomic.Int64 }
var poReasons sync.Map

func poOne(seed int64) (failure string) { //nolint:gocognit,cyclop // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	defer func() {
		if r := recover(); r != nil {
			failure = fmt.Sprintf("seed %d: PANIC %v", seed, r)
		}
	}()
	sp := poDraw(rand.New(rand.NewSource(seed)))
	a, b, c := poBuild(sp), poBuild(sp), poBuild(sp)
	site := poSites[sp.site]
	cmd := usecases.ProposalCmd{Site: site.code, From: poDay(site, sp.lo), To: poDay(site, sp.hi)}
	if sp.pathAsked >= 0 {
		cmd.Paths = []string{poPaths[sp.pathAsked]}
	}
	ctx := context.Background()
	before := poFinger(a)
	if before != poFinger(b) || before != poFinger(c) {
		return fmt.Sprintf("seed %d: twins differ before", seed)
	}
	v, err := a.proposer(sp.cut).Propose(ctx, cmd)
	if err != nil {
		return fmt.Sprintf("seed %d: propose: %v", seed, err)
	}
	if again, err := a.proposer(sp.cut).Propose(ctx, cmd); err != nil || fmt.Sprint(again) != fmt.Sprint(v) {
		return fmt.Sprintf("seed %d: not deterministic", seed)
	}
	if poFinger(a) != before {
		return fmt.Sprintf("seed %d: proposal changed the state", seed)
	}
	if v.Truncated && sp.cut == 0 {
		return fmt.Sprintf("seed %d: truncated on a tiny state with no cut", seed)
	}
	for _, p := range v.Proposed {
		if _, err := b.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: usecases.ScheduleRef{Site: v.Site, From: v.ScheduleFrom, To: v.ScheduleTo}, AssociateId: p.AssociateId, ScheduledShiftId: p.ScheduledShiftId, IntendedPath: p.IntendedPath}); err != nil {
			return fmt.Sprintf("seed %d: THE ROSTER REFUSES the proposed %+v: %v\n%+v", seed, p, err, v)
		}
	}
	if v.Truncated { // the cut may matter: nothing to compare with, but every assignment of it was accepted by the roster
		poStats.truncated.Add(1)
		return ""
	}
	wants, lefts := poReference(c, sp)
	if sp.cut > 0 && sp.cut < 6 {
		poStats.cutEqual.Add(1)
	}
	var got []poWant
	for _, p := range v.Proposed {
		got = append(got, poWant{p.AssociateId, p.ScheduledShiftId, p.IntendedPath})
	}
	var gotLeft []poLeft
	for _, u := range v.Unfilled {
		gotLeft = append(gotLeft, poLeft{u.ScheduledShiftId, u.PathId, u.Missing, u.Reason, u.Rule})
	}
	if fmt.Sprint(got) != fmt.Sprint(wants) {
		return fmt.Sprintf("seed %d: proposed differs from the reference\n got  %v\n want %v\n spec %+v", seed, got, wants, sp)
	}
	if fmt.Sprint(gotLeft) != fmt.Sprint(lefts) {
		return fmt.Sprintf("seed %d: unfilled differs from the reference\n got  %v\n want %v\n spec %+v", seed, gotLeft, lefts, sp)
	}
	if poFinger(b) != poFinger(c) {
		return fmt.Sprintf("seed %d: B and C ended in different states", seed)
	}
	// maximality: after the proposal nobody is accepted on a gap it reported
	for _, l := range lefts {
		for i := 1; i <= 6; i++ {
			if _, err := c.svc.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: poRef(sp.site, false), AssociateId: fmt.Sprintf("A%d", i), ScheduledShiftId: l.shift, IntendedPath: l.path}); err == nil {
				return fmt.Sprintf("seed %d: A%d is accepted on the gap %s/%s the proposal left (%s)", seed, i, l.shift, l.path, l.reason)
			}
		}
	}
	poStats.seqs.Add(1)
	poStats.proposed.Add(int64(len(v.Proposed)))
	poStats.unfilled.Add(int64(len(v.Unfilled)))
	if len(v.Proposed) > 0 && len(v.Unfilled) > 0 {
		poStats.both.Add(1)
	}
	for _, u := range v.Unfilled {
		k := u.Reason + "/" + u.Rule
		n, _ := poReasons.LoadOrStore(k, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
	}
	var _ views.ProposalView
	return ""
}

func TestTheProposalIsTheReferenceGreedyOverRandomStates(t *testing.T) { //nolint:gocognit // the model reads straight down, one branch for each rule of the ADR; splitting it would hide the order it is checked against
	seqs, workers := oracleSequences, 4
	if s := os.Getenv("PROPOSAL_ORACLE_SEQS"); s != "" {
		seqs, _ = strconv.Atoi(s)
	}
	if s := os.Getenv("PROPOSAL_ORACLE_WORKERS"); s != "" {
		workers, _ = strconv.Atoi(s)
	}
	base := int64(0)
	if s := os.Getenv("PROPOSAL_ORACLE_BASE"); s != "" {
		x, _ := strconv.Atoi(s)
		base = int64(x)
	}
	var next atomic.Int64
	var mu sync.Mutex
	var fails []string
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := next.Add(1) - 1
				if i >= int64(seqs) {
					return
				}
				if f := poOne(base + i); f != "" {
					mu.Lock()
					if len(fails) < 6 {
						fails = append(fails, f)
					}
					n := len(fails)
					mu.Unlock()
					if n >= 6 {
						next.Store(int64(seqs))
					}
				}
			}
		}()
	}
	wg.Wait()
	var rs []string
	poReasons.Range(func(k, v any) bool { rs = append(rs, fmt.Sprintf("%s=%d", k, v.(*atomic.Int64).Load())); return true })
	sort.Strings(rs)
	t.Logf("sequences ok %d (asked %d); proposed %d, unfilled %d, with both %d; truncated %d; cut and equal to the uncut reference %d\nreasons: %s", poStats.seqs.Load()+poStats.truncated.Load(), seqs, poStats.proposed.Load(), poStats.unfilled.Load(), poStats.both.Load(), poStats.truncated.Load(), poStats.cutEqual.Load(), strings.Join(rs, " "))
	if seqs >= 1000 && (poStats.truncated.Load() == 0 || poStats.cutEqual.Load() == 0) {
		t.Errorf("the cut was not exercised on both sides: %d truncated, %d cut and equal", poStats.truncated.Load(), poStats.cutEqual.Load())
	}
	for _, f := range fails {
		t.Error(f)
	}
}
