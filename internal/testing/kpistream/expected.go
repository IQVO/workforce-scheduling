package kpistream

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

type shiftState struct {
	version   int
	site      string
	date      time.Time
	code      string
	cancelled bool
}

type assignState struct {
	version int
	present bool
	start   time.Time
	missVer int
	outcome string
	// minutes is the length of the shift of the assignment and regular the regular shift the site had when it arrived (0: none)
	minutes, regular int
}

type offerState struct {
	version        int
	site, shift    string
	kind           string
	offered, taken int
	closed, filled bool
}

type covState struct {
	version        int
	required, held int
}

type gapState struct{ version, gap int }

type ruleState struct{ version, regular int }

type event struct {
	ID, Type string
	Data     map[string]any
}

func parse(raw []byte) event {
	var m struct {
		ID   string         `json:"id"`
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	return event{ID: m.ID, Type: m.Type[strings.LastIndex(m.Type, ".")+1:], Data: m.Data}
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) int    { f, _ := m[k].(float64); return int(f) }

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

// model is what the stream says once every key holds its highest version: plain maps, no store.
type model struct {
	shifts  map[string]*shiftState
	covs    map[[2]string]*covState
	gaps    map[[2]string]*gapState
	rules   map[string]*ruleState
	assigns map[[2]string]*assignState
	offers  map[string]*offerState
	late    map[string][2]string // event id -> shift, kind
	seen    map[string]bool
}

func newModel() *model {
	return &model{shifts: map[string]*shiftState{}, covs: map[[2]string]*covState{}, gaps: map[[2]string]*gapState{}, rules: map[string]*ruleState{}, assigns: map[[2]string]*assignState{},
		offers: map[string]*offerState{}, late: map[string][2]string{}, seen: map[string]bool{}}
}

// fold reads one message: a duplicate counts once, a type the KPIs are not folded from is skipped, and the highest version of a key stands.
func (m *model) fold(raw []byte) {
	e := parse(raw)
	if m.seen[e.ID] {
		return
	}
	m.seen[e.ID] = true
	switch e.Type {
	case "ShiftScheduled", "ShiftCancelled":
		m.foldShift(e)
	case "CoverageEvaluated":
		m.foldCoverage(e)
	case "CoverageGapDetected":
		m.foldGap(e)
	case "WorkRulePolicyChanged":
		m.foldRule(e)
	case "AssociateScheduled", "AssociateUnscheduled":
		m.foldAssignment(e)
	case "ScheduleAdherenceMissed":
		m.foldMiss(e)
	case "FlexOfferOpened", "FlexOfferAccepted", "FlexOfferClosed":
		m.foldOffer(e)
	}
}

func (m *model) foldShift(e event) {
	d := e.Data
	id, v := str(d, "scheduled_shift_id"), num(d, "version")
	if s := m.shifts[id]; s == nil || v > s.version {
		m.shifts[id] = &shiftState{version: v, site: str(d, "site"), date: date(str(d, "shift_date")), code: str(d, "shift_code"), cancelled: e.Type == "ShiftCancelled"}
	}
}

func (m *model) foldCoverage(e event) {
	d := e.Data
	k, v := [2]string{str(d, "scheduled_shift_id"), str(d, "path_id")}, num(d, "version")
	if c := m.covs[k]; c == nil || v > c.version {
		m.covs[k] = &covState{version: v, required: num(d, "required_heads"), held: num(d, "scheduled_heads")}
	}
}

func (m *model) foldGap(e event) {
	d := e.Data
	k, v := [2]string{str(d, "scheduled_shift_id"), str(d, "path_id")}, num(d, "version")
	if g := m.gaps[k]; g == nil || v > g.version {
		m.gaps[k] = &gapState{version: v, gap: num(d, "gap_heads")}
	}
}

func (m *model) foldRule(e event) {
	d := e.Data
	if r := m.rules[str(d, "site")]; r == nil || num(d, "version") > r.version {
		m.rules[str(d, "site")] = &ruleState{version: num(d, "version"), regular: num(d, "regular_shift_minutes")}
	}
}

func (m *model) assignment(shift, associate string) *assignState {
	k := [2]string{shift, associate}
	if m.assigns[k] == nil {
		m.assigns[k] = &assignState{}
	}
	return m.assigns[k]
}

func (m *model) foldAssignment(e event) {
	d := e.Data
	a := m.assignment(str(d, "scheduled_shift_id"), str(d, "associate_id"))
	if v := num(d, "version"); v > a.version {
		start, _ := time.Parse(time.RFC3339, str(d, "shift_start"))
		end, _ := time.Parse(time.RFC3339, str(d, "shift_end"))
		a.version, a.present, a.start = v, e.Type == "AssociateScheduled", start
		// the policy held NOW, as the stream is read in the order it arrived in: not the one a report is read under
		a.minutes, a.regular = int(end.Sub(start)/time.Minute), 0
		if r := m.rules[str(d, "site")]; r != nil {
			a.regular = r.regular
		}
	}
	if late, _ := d["late"].(bool); late {
		kind := "removed"
		if e.Type == "AssociateScheduled" {
			kind = "added"
		}
		m.late[e.ID] = [2]string{str(d, "scheduled_shift_id"), kind}
	}
}

func (m *model) foldMiss(e event) {
	d := e.Data
	a := m.assignment(str(d, "scheduled_shift_id"), str(d, "associate_id"))
	if v := num(d, "version"); v > a.missVer {
		a.missVer, a.outcome = v, str(d, "outcome")
	}
}

func (m *model) foldOffer(e event) {
	d := e.Data
	id, v := str(d, "flex_offer_id"), num(d, "version")
	if o := m.offers[id]; o == nil || v > o.version {
		m.offers[id] = &offerState{version: v, site: str(d, "site"), shift: str(d, "scheduled_shift_id"), kind: str(d, "kind"), offered: num(d, "heads_offered"),
			taken: num(d, "heads_accepted"), closed: str(d, "reason") != "", filled: str(d, "reason") == "FILLED"}
	}
}

// inWindow returns the shift when it is of the site and on a day of January.
func (m *model) inWindow(id, site string) (*shiftState, bool) {
	s := m.shifts[id]
	if s == nil || s.site != site || s.date.Before(From) || s.date.After(To) {
		return nil, false
	}
	return s, true
}

// Expected recomputes, from the messages alone, the four lists the reports answer for the site over January 2027 as of AsOf, rendered
// as text (Render renders the rows a store answers the same way). A duplicate of a message counts once, the highest version of each
// key stands whatever the order, and a type the KPIs are not folded from is skipped.
func Expected(site string, messages [][]byte) string {
	m := newModel()
	for _, raw := range messages {
		m.fold(raw)
	}
	return m.coverage(site) + m.stability(site) + m.adherence(site) + m.flex(site) + m.overtime(site)
}

// coverage: per day and path, over the shifts not cancelled.
func (m *model) coverage(site string) string {
	cov := map[string][4]int{}
	for k, c := range m.covs {
		if s, ok := m.inWindow(k[0], site); ok && !s.cancelled {
			key := s.date.Format("2006-01-02") + " " + k[1]
			t := cov[key]
			alert := 0
			if g := m.gaps[k]; g != nil && g.gap > 0 {
				alert = 1
			}
			cov[key] = [4]int{t[0] + c.required, t[1] + c.held, t[2] + min(c.required, c.held), t[3] + alert}
		}
	}
	var out strings.Builder
	for _, k := range sortedKeys(cov) {
		fmt.Fprintf(&out, "coverage %s required=%d published=%d counted=%d gap_alerts=%d\n", k, cov[k][0], cov[k][1], cov[k][2], cov[k][3])
	}
	return out.String()
}

// stability: per Monday, the late changes of the shifts of the window.
func (m *model) stability(site string) string {
	stab := map[string][2]int{}
	for _, l := range m.late {
		if s, ok := m.inWindow(l[0], site); ok {
			monday := s.date.AddDate(0, 0, -((int(s.date.Weekday()) + 6) % 7)).Format("2006-01-02")
			t := stab[monday]
			if l[1] == "added" {
				t[0]++
			} else {
				t[1]++
			}
			stab[monday] = t
		}
	}
	var out strings.Builder
	for _, k := range sortedKeys(stab) {
		fmt.Fprintf(&out, "stability %s added=%d removed=%d\n", k, stab[k][0], stab[k][1])
	}
	return out.String()
}

// adherence: the assignments that stand on shifts that have started, per day and shift code.
func (m *model) adherence(site string) string {
	adh := map[string][3]int{}
	for k, a := range m.assigns {
		s, ok := m.inWindow(k[0], site)
		if !ok || s.cancelled || !a.present || a.start.After(AsOf) {
			continue
		}
		key := s.date.Format("2006-01-02") + " " + s.code
		t := adh[key]
		t[0]++
		switch a.outcome {
		case "no_show":
			t[1]++
		case "late":
			t[2]++
		}
		adh[key] = t
	}
	var out strings.Builder
	for _, k := range sortedKeys(adh) {
		fmt.Fprintf(&out, "adherence %s heads=%d no_shows=%d late=%d\n", k, adh[k][0], adh[k][1], adh[k][2])
	}
	return out.String()
}

// flex: per day, the offers of the shifts of the window.
func (m *model) flex(site string) string {
	flex := map[string][7]int{}
	for _, o := range m.offers {
		s, ok := m.inWindow(o.shift, site)
		if !ok || o.site != site {
			continue
		}
		key := s.date.Format("2006-01-02")
		t := flex[key]
		switch o.kind {
		case "VET":
			t[0]++
			if o.filled {
				t[1]++
			}
			if o.closed {
				t[2] += o.offered
				t[3] += o.taken
			}
		case "VTO":
			t[4]++
			t[5] += o.offered
			t[6] += o.taken
		}
		flex[key] = t
	}
	var out strings.Builder
	for _, k := range sortedKeys(flex) {
		t := flex[k]
		fmt.Fprintf(&out, "flex %s vet=%d filled=%d ended_offered=%d ended_accepted=%d vto=%d vto_offered=%d vto_accepted=%d\n", k, t[0], t[1], t[2], t[3], t[4], t[5], t[6])
	}
	return out.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Render renders the rows a store answers in the text Expected renders the recomputation in.
func Render(cov []kpi.CoverageRow, stab []kpi.StabilityRow, adh []kpi.AdherenceRow, flex []kpi.FlexRow, days, weeks []kpi.OvertimeRow) string {
	var out strings.Builder
	for _, r := range cov {
		fmt.Fprintf(&out, "coverage %s %s required=%d published=%d counted=%d gap_alerts=%d\n", r.Date, r.Path, r.Required, r.Published, r.Counted, r.GapAlerts)
	}
	for _, r := range stab {
		fmt.Fprintf(&out, "stability %s added=%d removed=%d\n", r.Week, r.Added, r.Removed)
	}
	for _, r := range adh {
		fmt.Fprintf(&out, "adherence %s %s heads=%d no_shows=%d late=%d\n", r.Date, r.Shift, r.Heads, r.NoShows, r.Late)
	}
	for _, r := range flex {
		fmt.Fprintf(&out, "flex %s vet=%d filled=%d ended_offered=%d ended_accepted=%d vto=%d vto_offered=%d vto_accepted=%d\n", r.Date, r.VetOpened, r.VetFilled,
			r.VetEndedHeadsOffered, r.VetEndedHeadsAccepted, r.VtoOpened, r.VtoHeadsOffered, r.VtoHeadsAccepted)
	}
	renderOvertime(&out, "overtime", days)
	renderOvertime(&out, "overtime_week", weeks)
	return out.String()
}
