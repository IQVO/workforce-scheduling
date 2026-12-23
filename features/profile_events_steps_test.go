package features_test

import (
	"fmt"
	"net/url"

	"github.com/cucumber/godog"
)

func qualificationsPath(id string) string {
	return "/work-profiles/" + url.PathEscape(id) + "/qualifications"
}

func grantBody(name, from, until string) string {
	return jsonBody(map[string]string{"name": name, "valid_from": from, "valid_until": until})
}

// The qualification commands of these scenarios go through the REST adapter, as the shift ones do, so the
// event is what a client's request really raises.
func registerProfileEventSteps(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the qualification "([^"]*)" is requested for "([^"]*)" from "([^"]*)" to "([^"]*)"$`, func(name, id, from, until string) error {
		w.freshKey("POST", qualificationsPath(id), grantBody(name, from, until))
		return nil
	})
	sc.Step(`^the same grant of "([^"]*)" to "([^"]*)" from "([^"]*)" to "([^"]*)" is sent twice under one key$`, func(name, id, from, until string) error {
		body := grantBody(name, from, until)
		w.send("POST", qualificationsPath(id), "one-key", body)
		w.send("POST", qualificationsPath(id), "one-key", body)
		return nil
	})
	sc.Step(`^the revocation of "([^"]*)" from "([^"]*)" is requested$`, func(name, id string) error {
		w.freshKey("POST", "/work-profiles/"+url.PathEscape(id)+"/qualification-revocations", jsonBody(map[string]string{"name": name}))
		return nil
	})
	sc.Step(`^the contract of "([^"]*)" is changed to site "([^"]*)"$`, func(id, site string) error {
		w.freshKey("PUT", "/work-profiles/"+url.PathEscape(id)+"/contract", `{"home_site":"`+site+`","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`)
		return nil
	})
	sc.Step(`^the last announcement is about "([^"]*)" and the qualification "([^"]*)" at version (\d+)$`, func(id, name string, version int) error {
		last, err := w.lastAnnouncement()
		if err != nil {
			return err
		}
		data := last["data"].(map[string]any)
		if last["subject"] != id || data["associate_id"] != id || data["qualification"] != name || data["version"] != float64(version) {
			return fmt.Errorf("last announcement = %v, want %s %q at version %d", last, id, name, version)
		}
		return nil
	})
	sc.Step(`^the last announcement carries the window "([^"]*)" to "([^"]*)"$`, func(from, until string) error {
		last, err := w.lastAnnouncement()
		if err != nil {
			return err
		}
		data := last["data"].(map[string]any)
		if data["valid_from"] != from || data["valid_until"] != until {
			return fmt.Errorf("window = %v to %v, want %s to %s", data["valid_from"], data["valid_until"], from, until)
		}
		return nil
	})
	sc.Step(`^the last announcement carries no window$`, func() error {
		last, err := w.lastAnnouncement()
		if err != nil {
			return err
		}
		data := last["data"].(map[string]any)
		if _, has := data["valid_from"]; has {
			return fmt.Errorf("the revocation carries a window: %v", data)
		}
		if _, has := data["valid_until"]; has {
			return fmt.Errorf("the revocation carries a window: %v", data)
		}
		return nil
	})
}
