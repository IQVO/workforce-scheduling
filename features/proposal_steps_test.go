package features_test

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"
)

// proposalAnswer is the answer of the last proposal asked for: the steps read it, and the step that applies it goes through the
// roster's own assignment endpoint, as a planner's client does.
func (w *world) proposalAnswer() (map[string]any, error) {
	if w.last.status != http.StatusOK {
		return nil, fmt.Errorf("the proposal was answered %d %s", w.last.status, w.last.body)
	}
	return w.object(), nil
}

// proposalList returns a member of the answer that is a list of objects.
func (w *world) proposalList(member string) ([]map[string]any, error) {
	got, err := w.proposalAnswer()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	items, _ := got[member].([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		out = append(out, m)
	}
	return out, nil
}

func (w *world) applyProposal() error {
	items, err := w.proposalList("proposed")
	if err != nil {
		return err
	}
	for _, m := range items {
		a := w.freshKey("POST", w.rosterState().path+"/assignments", jsonBody(map[string]any{
			"associate_id": m["associate_id"], "scheduled_shift_id": m["scheduled_shift_id"], "intended_path": m["intended_path"],
		}))
		if a.status != http.StatusCreated {
			return fmt.Errorf("the roster refused %v: %d %s", m, a.status, a.body)
		}
	}
	return nil
}

func (w *world) proposalPuts(list, code, date, path string) error {
	items, err := w.proposalList("proposed")
	if err != nil {
		return err
	}
	id, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	var who []string
	for _, m := range items {
		if m["scheduled_shift_id"] == id && m["intended_path"] == path {
			who = append(who, fmt.Sprint(m["associate_id"]))
		}
	}
	if have := strings.Join(who, ", "); have != list {
		return fmt.Errorf("the proposal puts %q on %s of %s for %s, want %q", have, code, date, path, list)
	}
	return nil
}

func (w *world) proposalLeavesNone(n int) error {
	got, err := w.proposalAnswer()
	if err != nil {
		return err
	}
	if open, _ := got["unfilled"].([]any); len(open) != n || got["truncated"] != false {
		return fmt.Errorf("the proposal leaves %d gaps, truncated %v: %s", len(open), got["truncated"], w.last.body)
	}
	return nil
}

func (w *world) proposalLeavesGap(path, code, date string, missing int, reason string) error {
	items, err := w.proposalList("unfilled")
	if err != nil {
		return err
	}
	id, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	for _, m := range items {
		if m["scheduled_shift_id"] == id && m["path_id"] == path {
			if m["missing"] != float64(missing) || m["reason"] != reason {
				return fmt.Errorf("the gap is missing %v for %v, want %d for %s", m["missing"], m["reason"], missing, reason)
			}
			return nil
		}
	}
	return fmt.Errorf("the proposal reports no %s gap of %s %s: %s", path, code, date, w.last.body)
}

func registerProposal(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a proposal is asked for \"([^\"]*)\" to \"([^\"]*)\"$`, func(from, to string) error {
		w.send("GET", "/sites/WH1/schedule-proposals?from="+from+"&to="+to, "", "")
		return nil
	})
	sc.Step(`^a proposal is asked for \"([^\"]*)\" to \"([^\"]*)\" over (\d+) paths$`, func(from, to string, n int) error {
		q := "from=" + from + "&to=" + to
		for i := 0; i < n; i++ {
			q += fmt.Sprintf("&path=P%02d", i)
		}
		w.send("GET", "/sites/WH1/schedule-proposals?"+q, "", "")
		return nil
	})
	sc.Step(`^a proposal is asked for \"([^\"]*)\" to \"([^\"]*)\" with the parameter \"([^\"]*)\"$`, func(from, to, extra string) error {
		w.send("GET", "/sites/WH1/schedule-proposals?from="+from+"&to="+to+"&"+extra, "", "")
		return nil
	})
	sc.Step(`^the proposed assignments are applied to the roster$`, w.applyProposal)
	sc.Step(`^the proposal puts \"([^\"]*)\" on the \"([^\"]*)\" shift of \"([^\"]*)\" for \"([^\"]*)\"$`, w.proposalPuts)
	sc.Step(`^the proposal leaves (\d+) gaps? unfilled and is not truncated$`, w.proposalLeavesNone)
	sc.Step(`^the proposal leaves the \"([^\"]*)\" gap of the \"([^\"]*)\" shift of \"([^\"]*)\" unfilled by (\d+) for \"([^\"]*)\"$`, w.proposalLeavesGap)
	sc.Step(`^the roster holds (\d+) assignments?$`, func(n int) error {
		got, err := w.readRoster()
		if err != nil {
			return err
		}
		if got["assignment_count"] != float64(n) {
			return fmt.Errorf("the roster holds %v assignments, want %d", got["assignment_count"], n)
		}
		return nil
	})
}
