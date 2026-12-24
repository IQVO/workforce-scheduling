package features_test

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"
)

// roster is the state of the roster scenarios: the path of the schedule opened last and the shifts by name.
type roster struct {
	path   string
	shifts map[string]string
}

func (w *world) rosterState() *roster {
	if w.roster == nil {
		w.roster = &roster{shifts: map[string]string{}}
	}
	return w.roster
}

func (w *world) shiftOf(code, date string) (string, error) {
	id, ok := w.rosterState().shifts[code+"@"+date]
	if !ok {
		return "", fmt.Errorf("the scenario never scheduled the %s shift of %s", code, date)
	}
	return id, nil
}

func (w *world) rememberShift(code, date string) {
	if id, ok := w.object()["scheduled_shift_id"].(string); ok {
		w.rosterState().shifts[code+"@"+date] = id
	}
}

// rosterEvents are the announcements the roster raised: the publication and the assignments.
func (w *world) rosterEvents() ([]map[string]any, error) {
	all, err := w.announced()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range all {
		switch e["name"] {
		case "SchedulePublished", "AssociateScheduled", "AssociateUnscheduled":
			out = append(out, e)
		}
	}
	return out, nil
}

func registerRosterSetup(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the "([^"]*)" shift of "([^"]*)" is scheduled$`, func(code, date string) error {
		a := w.freshKey("POST", "/sites/WH1/scheduled-shifts", jsonBody(map[string]string{"pattern_code": code, "date": date}))
		if a.status != http.StatusCreated {
			return fmt.Errorf("schedule %s on %s = %d %s", code, date, a.status, a.body)
		}
		w.rememberShift(code, date)
		return nil
	})
	sc.Step(`^the one-off shift "([^"]*)" of "([^"]*)" runs from "([^"]*)" to "([^"]*)" UTC$`, func(code, date, start, end string) error {
		a := w.freshKey("POST", "/sites/WH1/scheduled-shifts", jsonBody(map[string]string{"code": code, "date": date, "start": date + "T" + start + ":00Z", "end": date + "T" + end + ":00Z"}))
		if a.status != http.StatusCreated {
			return fmt.Errorf("declare %s on %s = %d %s", code, date, a.status, a.body)
		}
		w.rememberShift(code, date)
		return nil
	})
	sc.Step(`^the roster of "([^"]*)" from "([^"]*)" to "([^"]*)" is opened$`, func(site, from, to string) error {
		a := w.freshKey("POST", "/sites/"+site+"/work-schedules", jsonBody(map[string]string{"from": from, "to": to}))
		if a.status == http.StatusCreated && site == "WH1" {
			w.rosterState().path = "/sites/WH1/work-schedules/" + from + "/" + to
		}
		return nil
	})
}

func registerRosterWhen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^"([^"]*)" is assigned to the "([^"]*)" shift of "([^"]*)"$`, func(who, code, date string) error {
		id, err := w.shiftOf(code, date)
		if err != nil {
			return err
		}
		w.freshKey("POST", w.rosterState().path+"/assignments", jsonBody(map[string]string{"associate_id": who, "scheduled_shift_id": id}))
		return nil
	})
	sc.Step(`^"([^"]*)" is assigned to the "([^"]*)" shift of "([^"]*)" for the path "([^"]*)"$`, func(who, code, date, path string) error {
		id, err := w.shiftOf(code, date)
		if err != nil {
			return err
		}
		w.freshKey("POST", w.rosterState().path+"/assignments", jsonBody(map[string]string{"associate_id": who, "scheduled_shift_id": id, "intended_path": path}))
		return nil
	})
	sc.Step(`^the assignment of "([^"]*)" to the "([^"]*)" shift of "([^"]*)" is sent twice under one key$`, func(who, code, date string) error {
		id, err := w.shiftOf(code, date)
		if err != nil {
			return err
		}
		body := jsonBody(map[string]string{"associate_id": who, "scheduled_shift_id": id})
		first := w.send("POST", w.rosterState().path+"/assignments", "one-key", body)
		again := w.send("POST", w.rosterState().path+"/assignments", "one-key", body)
		if again.header.Get("Idempotency-Replayed") != "true" || string(first.body) != string(again.body) {
			return fmt.Errorf("the second send was not a replay of the first: %d %s", again.status, again.body)
		}
		return nil
	})
	sc.Step(`^the publication is sent twice under one key$`, func() error {
		w.send("POST", w.rosterState().path+"/publications", "pub-key", "")
		w.send("POST", w.rosterState().path+"/publications", "pub-key", "")
		return nil
	})
	sc.Step(`^"([^"]*)" is taken off the "([^"]*)" shift of "([^"]*)"$`, func(who, code, date string) error {
		id, err := w.shiftOf(code, date)
		if err != nil {
			return err
		}
		w.freshKey("POST", w.rosterState().path+"/unassignments", jsonBody(map[string]string{"associate_id": who, "scheduled_shift_id": id}))
		return nil
	})
	sc.Step(`^the roster is published$`, func() error {
		w.freshKey("POST", w.rosterState().path+"/publications", "")
		return nil
	})
	sc.Step(`^the "([^"]*)" shift of "([^"]*)" is cancelled$`, func(code, date string) error {
		id, err := w.shiftOf(code, date)
		if err != nil {
			return err
		}
		if a := w.freshKey("POST", "/scheduled-shifts/"+id+"/cancellations", jsonBody(map[string]string{"reason": "SITE_CLOSED"})); a.status != http.StatusOK {
			return fmt.Errorf("cancel = %d %s", a.status, a.body)
		}
		return nil
	})
}

func (w *world) readRoster() (map[string]any, error) {
	a := w.send("GET", w.rosterState().path, "", "")
	if a.status != http.StatusOK {
		return nil, fmt.Errorf("the roster answered %d %s", a.status, a.body)
	}
	return w.object(), nil
}

func registerRosterThen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the roster is (DRAFT|PUBLISHED) at version (\d+) with (\d+) assignments?$`, func(status string, version, n int) error {
		got, err := w.readRoster()
		if err != nil {
			return err
		}
		if got["status"] != status || got["version"] != float64(version) || got["assignment_count"] != float64(n) {
			return fmt.Errorf("the roster is %v at version %v with %v assignments, want %s at %d with %d", got["status"], got["version"], got["assignment_count"], status, version, n)
		}
		return nil
	})
	sc.Step(`^the roster counts (\d+) (cancelled assignments?|late changes?)$`, func(n int, what string) error {
		got, err := w.readRoster()
		if err != nil {
			return err
		}
		field := "late_changes"
		if strings.HasPrefix(what, "cancelled") {
			field = "cancelled_assignments"
		}
		if got[field] != float64(n) {
			return fmt.Errorf("%s = %v, want %d", field, got[field], n)
		}
		return nil
	})
	sc.Step(`^the problem lists (\d+) violations? out of (\d+)$`, func(listed, total int) error {
		got := w.object()
		if vs, _ := got["violations"].([]any); len(vs) != listed || got["violation_count"] != float64(total) {
			return fmt.Errorf("problem = %v, want %d violations of %d", got, listed, total)
		}
		return nil
	})
	registerRosterAnnouncements(sc, w)
}

func registerRosterAnnouncements(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^no roster event was announced$`, func() error { return w.assertRoster("") })
	sc.Step(`^the roster announcements are "([^"]*)"$`, func(list string) error { return w.assertRoster(list) })
	sc.Step(`^every roster announcement is at version (\d+) and none is late$`, func(version int) error {
		evs, err := w.rosterEvents()
		if err != nil {
			return err
		}
		for _, e := range evs {
			d := e["data"].(map[string]any)
			if d["version"] != float64(version) || d["late"] == true {
				return fmt.Errorf("announcement %v is not at version %d or is late", e, version)
			}
		}
		return nil
	})
	subjectIs := func(pick func([]map[string]any) map[string]any, want string) error {
		evs, err := w.rosterEvents()
		if err != nil || len(evs) == 0 {
			return fmt.Errorf("no roster announcement (%v)", err)
		}
		if got := pick(evs)["subject"]; got != want {
			return fmt.Errorf("subject = %v, want %s", got, want)
		}
		return nil
	}
	// the publication is subjected by the roster, an assignment event by the roster and the associate
	sc.Step(`^the first roster announcement is about the roster "([^"]*)"$`, func(key string) error {
		return subjectIs(func(evs []map[string]any) map[string]any { return evs[0] }, key)
	})
	sc.Step(`^the last roster announcement is about the roster "([^"]*)" and the associate "([^"]*)"$`, func(key, who string) error {
		return subjectIs(func(evs []map[string]any) map[string]any { return evs[len(evs)-1] }, key+"/"+who)
	})
	sc.Step(`^the last roster announcement is at version (\d+) and (late|not late)$`, func(version int, late string) error {
		evs, err := w.rosterEvents()
		if err != nil || len(evs) == 0 {
			return fmt.Errorf("no roster announcement (%v)", err)
		}
		d := evs[len(evs)-1]["data"].(map[string]any)
		if d["version"] != float64(version) || (d["late"] == true) != (late == "late") {
			return fmt.Errorf("last announcement = %v, want version %d and %s", d, version, late)
		}
		return nil
	})
}

func (w *world) assertRoster(list string) error {
	evs, err := w.rosterEvents()
	if err != nil {
		return err
	}
	var names []string
	for _, e := range evs {
		names = append(names, e["name"].(string))
	}
	if got := strings.Join(names, ", "); got != list {
		return fmt.Errorf("roster announcements = %q, want %q", got, list)
	}
	return nil
}

func registerRoster(sc *godog.ScenarioContext, w *world) {
	registerRosterSetup(sc, w)
	registerRosterWhen(sc, w)
	registerRosterThen(sc, w)
}
