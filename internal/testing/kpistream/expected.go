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

// Expected recomputes, from the messages alone, the four lists and the totals the reports answer for the site over January 2027
// as of AsOf, rendered as text (Render renders the rows a store answers the same way). A duplicate of a message counts once, the
// highest version of each key stands whatever the order, and a type the KPIs are not folded from is skipped.
func Expected(site string, messages [][]byte) string {
	shifts := map[string]*shiftState{}
	covs := map[[2]string]*covState{}
	assigns := map[[2]string]*assignState{}
	offers := map[string]*offerState{}
	late := map[string][2]string{} // event id -> shift, kind
	seen := map[string]bool{}
	for _, raw := range messages {
		e := parse(raw)
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		d := e.Data
		switch e.Type {
		case "ShiftScheduled", "ShiftCancelled":
			id, v := str(d, "scheduled_shift_id"), num(d, "version")
			if s := shifts[id]; s == nil || v > s.version {
				shifts[id] = &shiftState{version: v, site: str(d, "site"), date: date(str(d, "shift_date")), code: str(d, "shift_code"), cancelled: e.Type == "ShiftCancelled"}
			}
		case "CoverageGapDetected":
			k, v := [2]string{str(d, "scheduled_shift_id"), str(d, "path_id")}, num(d, "version")
			if c := covs[k]; c == nil || v > c.version {
				covs[k] = &covState{version: v, required: num(d, "required_heads"), held: num(d, "published_heads")}
			}
		case "AssociateScheduled", "AssociateUnscheduled":
			k, v := [2]string{str(d, "scheduled_shift_id"), str(d, "associate_id")}, num(d, "version")
			a := assigns[k]
			if a == nil {
				a = &assignState{}
				assigns[k] = a
			}
			if v > a.version {
				start, _ := time.Parse(time.RFC3339, str(d, "shift_start"))
				a.version, a.present, a.start = v, e.Type == "AssociateScheduled", start
			}
			if l, _ := d["late"].(bool); l {
				kind := "removed"
				if e.Type == "AssociateScheduled" {
					kind = "added"
				}
				late[e.ID] = [2]string{str(d, "scheduled_shift_id"), kind}
			}
		case "ScheduleAdherenceMissed":
			k, v := [2]string{str(d, "scheduled_shift_id"), str(d, "associate_id")}, num(d, "version")
			a := assigns[k]
			if a == nil {
				a = &assignState{}
				assigns[k] = a
			}
			if v > a.missVer {
				a.missVer, a.outcome = v, str(d, "outcome")
			}
		case "FlexOfferOpened", "FlexOfferAccepted", "FlexOfferClosed":
			id, v := str(d, "flex_offer_id"), num(d, "version")
			if o := offers[id]; o == nil || v > o.version {
				offers[id] = &offerState{version: v, site: str(d, "site"), shift: str(d, "scheduled_shift_id"), kind: str(d, "kind"), offered: num(d, "heads_offered"),
					taken: num(d, "heads_accepted"), closed: str(d, "reason") != "", filled: str(d, "reason") == "FILLED"}
			}
		}
	}
	inWindow := func(id string) (*shiftState, bool) {
		s := shifts[id]
		if s == nil || s.site != site || s.date.Before(From) || s.date.After(To) {
			return nil, false
		}
		return s, true
	}
	var out strings.Builder
	// coverage: per day and path, over the shifts not cancelled
	cov := map[string][3]int{}
	for k, c := range covs {
		if s, ok := inWindow(k[0]); ok && !s.cancelled {
			key := s.date.Format("2006-01-02") + " " + k[1]
			t := cov[key]
			cov[key] = [3]int{t[0] + c.required, t[1] + c.held, t[2] + min(c.required, c.held)}
		}
	}
	for _, k := range sortedKeys(cov) {
		fmt.Fprintf(&out, "coverage %s required=%d published=%d counted=%d\n", k, cov[k][0], cov[k][1], cov[k][2])
	}
	// stability: per Monday, the late changes of the shifts of the window
	stab := map[string][2]int{}
	for _, l := range late {
		if s, ok := inWindow(l[0]); ok {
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
	for _, k := range sortedKeys(stab) {
		fmt.Fprintf(&out, "stability %s added=%d removed=%d\n", k, stab[k][0], stab[k][1])
	}
	// adherence: the assignments that stand on shifts that have started, per day and shift code
	adh := map[string][3]int{}
	for k, a := range assigns {
		s, ok := inWindow(k[0])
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
	for _, k := range sortedKeys(adh) {
		fmt.Fprintf(&out, "adherence %s heads=%d no_shows=%d late=%d\n", k, adh[k][0], adh[k][1], adh[k][2])
	}
	// flex: per day, the offers of the shifts of the window
	flex := map[string][7]int{}
	for _, o := range offers {
		s, ok := inWindow(o.shift)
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
func Render(cov []kpi.CoverageRow, stab []kpi.StabilityRow, adh []kpi.AdherenceRow, flex []kpi.FlexRow) string {
	var out strings.Builder
	for _, r := range cov {
		fmt.Fprintf(&out, "coverage %s %s required=%d published=%d counted=%d\n", r.Date, r.Path, r.Required, r.Published, r.Counted)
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
	return out.String()
}
