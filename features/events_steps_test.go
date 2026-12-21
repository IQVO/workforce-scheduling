package features_test

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
)

// announced decodes the outbox messages the scenario's requests committed: the CloudEvents the relay
// would publish, in order.
func (w *world) announced() ([]map[string]any, error) {
	var out []map[string]any
	for _, m := range w.store.Messages() {
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			return nil, fmt.Errorf("an outbox message is not a CloudEvent: %w", err)
		}
		var data map[string]any
		if err := json.Unmarshal(ev.Data(), &data); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"name": ev.Type()[strings.LastIndex(ev.Type(), ".")+1:], "subject": ev.Subject(), "data": data})
	}
	return out, nil
}

func registerEvents(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^exactly (\d+) events? (?:was|were) announced$`, w.assertCount)
	sc.Step(`^the announcements are "([^"]*)"$`, w.assertNames)
	sc.Step(`^the last announcement is about the shift at version (\d+)$`, w.assertLastVersion)
	sc.Step(`^the last announcement carries the reason "([^"]*)"$`, w.assertLastReason)
}

func (w *world) assertCount(want int) error {
	got, err := w.announced()
	if err != nil {
		return err
	}
	if len(got) != want {
		return fmt.Errorf("%d events were announced, want %d: %v", len(got), want, got)
	}
	return nil
}

func (w *world) assertNames(list string) error {
	got, err := w.announced()
	if err != nil {
		return err
	}
	var names []string
	for _, e := range got {
		names = append(names, e["name"].(string))
	}
	if strings.Join(names, ", ") != list {
		return fmt.Errorf("announced %q, want %q", strings.Join(names, ", "), list)
	}
	return nil
}

// lastAnnouncement is the newest message, or an error when nothing was announced.
func (w *world) lastAnnouncement() (map[string]any, error) {
	got, err := w.announced()
	if err != nil || len(got) == 0 {
		return nil, fmt.Errorf("no announcement (%v)", err)
	}
	return got[len(got)-1], nil
}

func (w *world) assertLastVersion(version int) error {
	last, err := w.lastAnnouncement()
	if err != nil {
		return err
	}
	if last["subject"] != w.shiftID || last["data"].(map[string]any)["version"] != float64(version) {
		return fmt.Errorf("last announcement = %v, want shift %s at version %d", last, w.shiftID, version)
	}
	return nil
}

func (w *world) assertLastReason(reason string) error {
	last, err := w.lastAnnouncement()
	if err != nil {
		return err
	}
	if r := last["data"].(map[string]any)["reason_code"]; r != reason {
		return fmt.Errorf("reason = %v, want %s", r, reason)
	}
	return nil
}
