package features_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"
)

// timeOffState is the state of the time off scenarios: the id of the request made last.
type timeOffState struct{ id string }

func (w *world) timeOffState() *timeOffState {
	if w.timeOff == nil {
		w.timeOff = &timeOffState{}
	}
	return w.timeOff
}

// timeOffEvents are the announcements the time off requests raised.
func (w *world) timeOffEvents() ([]map[string]any, error) {
	all, err := w.announced()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range all {
		if strings.HasPrefix(fmt.Sprint(e["name"]), "TimeOff") {
			out = append(out, e)
		}
	}
	return out, nil
}

func (w *world) decideTimeOff(decision string) error {
	id := w.timeOffState().id
	if id == "" {
		return fmt.Errorf("the scenario made no time off request")
	}
	w.freshKey("POST", "/time-off-requests/"+id+"/"+decision, "")
	return nil
}

func (w *world) readTimeOff() (map[string]any, error) {
	a := w.send("GET", "/time-off-requests/"+w.timeOffState().id, "", "")
	if a.status != http.StatusOK {
		return nil, fmt.Errorf("get time off = %d %s", a.status, a.body)
	}
	return w.object(), nil
}

func (w *world) listTimeOff(query string, want int) error {
	a := w.send("GET", "/time-off-requests?"+query, "", "")
	var page struct {
		Items []any `json:"items"`
	}
	if err := json.Unmarshal(a.body, &page); err != nil || a.status != http.StatusOK || len(page.Items) != want {
		return fmt.Errorf("list %s = %d %s, want %d requests", query, a.status, a.body, want)
	}
	return nil
}

func registerTimeOff(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^\"([^\"]*)\" asks for time off from \"([^\"]*)\" to \"([^\"]*)\" in \"([^\"]*)\" for \"([^\"]*)\"$`, func(who, from, to, zone, reason string) error {
		a := w.freshKey("POST", "/sites/WH1/time-off-requests", jsonBody(map[string]string{"associate_id": who, "reason_code": reason, "from_date": from, "to_date": to, "zone": zone}))
		if id, ok := w.object()["id"].(string); ok && a.status == http.StatusCreated {
			w.timeOffState().id = id
		}
		return nil
	})
	for _, d := range []struct{ word, path string }{{"approved", "approvals"}, {"declined", "declinations"}, {"cancelled", "cancellations"}} {
		sc.Step(`^the time off request is `+d.word+`$`, func() error { return w.decideTimeOff(d.path) })
	}
	sc.Step(`^the time off request is (REQUESTED|APPROVED|DECLINED|CANCELLED) at version (\d+) from \"([^\"]*)\" to \"([^\"]*)\"$`, func(state string, version int, from, to string) error {
		got, err := w.readTimeOff()
		if err != nil {
			return err
		}
		if got["state"] != state || got["version"] != float64(version) || got["from"] != from || got["to"] != to {
			return fmt.Errorf("the request is %v at version %v from %v to %v, want %s at %d from %s to %s", got["state"], got["version"], got["from"], got["to"], state, version, from, to)
		}
		return nil
	})
	registerTimeOffThen(sc, w)
}

func registerTimeOffThen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^no time off event was announced$`, func() error { return w.assertTimeOff("") })
	sc.Step(`^the time off announcements are \"([^\"]*)\"$`, w.assertTimeOff)
	sc.Step(`^the last time off announcement is about \"([^\"]*)\" from \"([^\"]*)\" to \"([^\"]*)\" for \"([^\"]*)\" at version (\d+)$`, func(subject, from, to, reason string, version int) error {
		evs, err := w.timeOffEvents()
		if err != nil || len(evs) == 0 {
			return fmt.Errorf("no time off announcement: %v", err)
		}
		last := evs[len(evs)-1]
		d := last["data"].(map[string]any)
		if last["subject"] != subject || d["from"] != from || d["to"] != to || d["reason_code"] != reason || d["version"] != float64(version) || d["time_off_id"] != w.timeOffState().id {
			return fmt.Errorf("the announcement is %v, want %s from %s to %s for %s at version %d", last, subject, from, to, reason, version)
		}
		return nil
	})
	sc.Step(`^the problem names (\d+) assignments? out of (\d+)$`, func(listed, total int) error {
		got := w.object()
		if as, _ := got["assignments"].([]any); len(as) != listed || got["assignment_count"] != float64(total) {
			return fmt.Errorf("problem = %v, want %d assignments of %d", got, listed, total)
		}
		return nil
	})
	sc.Step(`^listing the time off of \"([^\"]*)\" answers (\d+) requests?$`, func(who string, n int) error {
		return w.listTimeOff("associate_id="+url.QueryEscape(who), n)
	})
	sc.Step(`^listing the approved time off answers (\d+) requests?$`, func(n int) error { return w.listTimeOff("state=APPROVED", n) })
	sc.Step(`^listing the time off of \"([^\"]*)\" in the span from \"([^\"]*)\" to \"([^\"]*)\" answers (\d+) requests?$`, func(who, from, to string, n int) error {
		return w.listTimeOff("associate_id="+url.QueryEscape(who)+"&from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to), n)
	})
}

func (w *world) assertTimeOff(list string) error {
	evs, err := w.timeOffEvents()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(evs))
	for _, e := range evs {
		names = append(names, e["name"].(string))
	}
	if got := strings.Join(names, ", "); got != list {
		return fmt.Errorf("time off announcements = %q, want %q", got, list)
	}
	return nil
}
