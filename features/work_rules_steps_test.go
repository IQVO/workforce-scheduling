package features_test

import (
	"fmt"
	"net/http"

	"github.com/cucumber/godog"
)

// rulesDoc is a body for the work rules PUT: the longest shift and the weekly cap vary, the rest do not.
func rulesDoc(shift, weekly int) string {
	return jsonBody(map[string]int{
		"max_shift_minutes": shift, "min_rest_minutes": 660, "max_weekly_minutes": weekly, "max_consecutive_days": 6, "publish_notice_days": 14,
	})
}

const defaultWeekly = 10080

func registerWorkRules(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^site "([^"]*)" sets the work rules to a longest shift of (\d+) minutes$`, func(site string, shift int) error {
		w.freshKey("PUT", "/sites/"+site+"/work-rules", rulesDoc(shift, defaultWeekly))
		return nil
	})
	sc.Step(`^site "([^"]*)" sets the work rules to a longest shift of (\d+) minutes and a weekly cap of (\d+) minutes$`, func(site string, shift, weekly int) error {
		w.freshKey("PUT", "/sites/"+site+"/work-rules", rulesDoc(shift, weekly))
		return nil
	})
	sc.Step(`^site "([^"]*)" sets the work rules to a longest shift of (\d+) minutes twice under one key$`, func(site string, shift int) error {
		for range 2 {
			w.send("PUT", "/sites/"+site+"/work-rules", "one-key", rulesDoc(shift, defaultWeekly))
		}
		return nil
	})
	sc.Step(`^site "([^"]*)" has no work rules$`, func(site string) error {
		if a := w.send("GET", "/sites/"+site+"/work-rules", "", ""); a.status != http.StatusNotFound || w.problemSlug() != "work-rules-not-found" {
			return fmt.Errorf("site %s answered %d %s, want 404 work-rules-not-found", site, a.status, a.body)
		}
		return nil
	})
	sc.Step(`^the work rules of "([^"]*)" are at version (\d+) with a longest shift of (\d+) minutes$`, func(site string, version, shift int) error {
		a := w.send("GET", "/sites/"+site+"/work-rules", "", "")
		got := w.object()
		if a.status != http.StatusOK || got["version"] != float64(version) || got["max_shift_minutes"] != float64(shift) {
			return fmt.Errorf("the work rules of %s = %d %s, want version %d and a longest shift of %d", site, a.status, a.body, version, shift)
		}
		return nil
	})
	sc.Step(`^the last announcement is about site "([^"]*)" at version (\d+)$`, func(site string, version int) error {
		last, err := w.lastAnnouncement()
		if err != nil {
			return err
		}
		if last["subject"] != site || last["data"].(map[string]any)["version"] != float64(version) || last["data"].(map[string]any)["site"] != site {
			return fmt.Errorf("last announcement = %v, want site %s at version %d", last, site, version)
		}
		return nil
	})
	sc.Step(`^a "([^"]*)" shift is scheduled on "([^"]*)" at site "([^"]*)"$`, func(code, date, site string) error {
		w.freshKey("POST", "/sites/"+site+"/scheduled-shifts", jsonBody(map[string]string{"pattern_code": code, "date": date}))
		return nil
	})
}
