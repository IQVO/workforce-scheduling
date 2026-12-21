package features_test

import (
	"fmt"
	"net/http"
	"time"

	"github.com/cucumber/godog"
)

const weekdaysOnly = `["monday","tuesday","wednesday","thursday","friday"]`
const everyDay = `["sunday","monday","tuesday","wednesday","thursday","friday","saturday"]`

func patternBody(code, zone, days, start, end string) string {
	return fmt.Sprintf(`{"code":%q,"name":%q,"zone":%q,"weekdays":%s,"start":%q,"end":%q}`, code, code, zone, days, start, end)
}

func registerSetup(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the clock reads "([^"]*)"$`, func(at string) error {
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			return err
		}
		w.clock.Set(t)
		return nil
	})
	sc.Step(`^site "([^"]*)" defines the pattern "([^"]*)" in "([^"]*)" on weekdays from "([^"]*)" to "([^"]*)"$`, func(site, code, zone, start, end string) error {
		w.freshKey("POST", "/sites/"+site+"/shift-patterns", patternBody(code, zone, weekdaysOnly, start, end))
		return nil
	})
	sc.Step(`^site "([^"]*)" defines the pattern "([^"]*)" in "([^"]*)" every day from "([^"]*)" to "([^"]*)"$`, func(site, code, zone, start, end string) error {
		a := w.freshKey("POST", "/sites/"+site+"/shift-patterns", patternBody(code, zone, everyDay, start, end))
		if a.status != http.StatusCreated {
			return fmt.Errorf("define %s = %d %s", code, a.status, a.body)
		}
		return nil
	})
	sc.Step(`^a "([^"]*)" shift is scheduled on "([^"]*)"$`, func(code, date string) error {
		a := w.freshKey("POST", "/sites/WH1/scheduled-shifts", jsonBody(map[string]string{"pattern_code": code, "date": date}))
		if id, ok := w.object()["scheduled_shift_id"].(string); ok {
			w.shiftID = id
		}
		_ = a
		return nil
	})
	sc.Step(`^the "([^"]*)" scheduling on "([^"]*)" was sent under key "([^"]*)"$`, func(code, date, key string) error {
		w.send("POST", "/sites/WH1/scheduled-shifts", key, jsonBody(map[string]string{"pattern_code": code, "date": date}))
		return nil
	})
}

func registerWhen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the shift is rescheduled to start "([^"]*)" and end "([^"]*)"$`, func(start, end string) error {
		w.freshKey("POST", "/scheduled-shifts/"+w.shiftID+"/reschedules", jsonBody(map[string]string{"start": start, "end": end}))
		return nil
	})
	sc.Step(`^the shift is cancelled with reason "([^"]*)"$`, func(reason string) error {
		w.freshKey("POST", "/scheduled-shifts/"+w.shiftID+"/cancellations", jsonBody(map[string]string{"reason": reason}))
		return nil
	})
	sc.Step(`^"([^"]*)" is scheduled from "([^"]*)" to "([^"]*)"$`, func(code, from, to string) error {
		w.freshKey("POST", "/sites/WH1/shift-patterns/"+code+"/schedulings", jsonBody(map[string]string{"from": from, "to": to}))
		return nil
	})
	sc.Step(`^the same "([^"]*)" scheduling on "([^"]*)" is sent twice under one key$`, func(code, date string) error {
		body := jsonBody(map[string]string{"pattern_code": code, "date": date})
		w.send("POST", "/sites/WH1/scheduled-shifts", "one-key", body)
		w.send("POST", "/sites/WH1/scheduled-shifts", "one-key", body)
		return nil
	})
	sc.Step(`^the "([^"]*)" scheduling on "([^"]*)" is sent under key "([^"]*)"$`, func(code, date, key string) error {
		w.send("POST", "/sites/WH1/scheduled-shifts", key, jsonBody(map[string]string{"pattern_code": code, "date": date}))
		return nil
	})
}

func registerThen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the answer is (\d+)$`, func(status int) error {
		if w.last.status != status {
			return fmt.Errorf("status = %d, want %d: %s", w.last.status, status, w.last.body)
		}
		return nil
	})
	sc.Step(`^the answer is (\d+) "([^"]*)"$`, func(status int, slug string) error {
		if w.last.status != status || w.problemSlug() != slug {
			return fmt.Errorf("answer = %d %s, want %d %s: %s", w.last.status, w.problemSlug(), status, slug, w.last.body)
		}
		return nil
	})
	sc.Step(`^the shift (?:still )?starts "([^"]*)"$`, func(start string) error {
		w.send("GET", "/scheduled-shifts/"+w.shiftID, "", "")
		if got := w.object()["start"]; got != start {
			return fmt.Errorf("the shift starts %v, want %s", got, start)
		}
		return nil
	})
	sc.Step(`^the pattern "([^"]*)" still starts at "([^"]*)"$`, func(code, start string) error {
		w.send("GET", "/sites/WH1/shift-patterns/"+code, "", "")
		if got := w.object()["start"]; got != start {
			return fmt.Errorf("pattern %s starts at %v, want %s", code, got, start)
		}
		return nil
	})
	sc.Step(`^(\d+) shifts were created and (\d+) date skipped$`, func(created, skipped int) error {
		m := w.object()
		c, _ := m["created"].([]any)
		s, _ := m["skipped"].([]any)
		if len(c) != created || len(s) != skipped {
			return fmt.Errorf("created %d skipped %d, want %d and %d: %s", len(c), len(s), created, skipped, w.last.body)
		}
		return nil
	})
	sc.Step(`^site "([^"]*)" has (\d+) scheduled shifts$`, func(site string, want int) error {
		w.send("GET", "/sites/"+site+"/scheduled-shifts", "", "")
		items, _ := w.object()["items"].([]any)
		if len(items) != want {
			return fmt.Errorf("site %s has %d shifts, want %d", site, len(items), want)
		}
		return nil
	})
	sc.Step(`^both answers are (\d+) with the same body$`, func(status int) error {
		if w.prev.status != status || w.last.status != status || string(w.prev.body) != string(w.last.body) {
			return fmt.Errorf("answers %d and %d, bodies equal %v", w.prev.status, w.last.status, string(w.prev.body) == string(w.last.body))
		}
		return nil
	})
	sc.Step(`^the second answer is marked as a replay$`, func() error {
		if w.last.header.Get("Idempotency-Replayed") != "true" || w.prev.header.Get("Idempotency-Replayed") != "" {
			return fmt.Errorf("replay marks: first %q, second %q", w.prev.header.Get("Idempotency-Replayed"), w.last.header.Get("Idempotency-Replayed"))
		}
		return nil
	})
}
