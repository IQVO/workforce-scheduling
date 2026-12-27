package features_test

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"
)

// flexState is the state of the flex offer scenarios: the id of the offer opened last.
type flexState struct{ id string }

func (w *world) flexState() *flexState {
	if w.flex == nil {
		w.flex = &flexState{}
	}
	return w.flex
}

// flexEvents are the announcements the flex offers raised, in order.
func (w *world) flexEvents() ([]map[string]any, error) {
	all, err := w.announced()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range all {
		if strings.HasPrefix(fmt.Sprint(e["name"]), "FlexOffer") {
			out = append(out, e)
		}
	}
	return out, nil
}

func (w *world) readFlex() (map[string]any, error) {
	a := w.send("GET", "/flex-offers/"+w.flexState().id, "", "")
	if a.status != http.StatusOK {
		return nil, fmt.Errorf("get flex offer = %d %s", a.status, a.body)
	}
	return w.object(), nil
}

func (w *world) assertFlex(list string) error {
	evs, err := w.flexEvents()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(evs))
	for _, e := range evs {
		names = append(names, e["name"].(string))
	}
	if got := strings.Join(names, ", "); got != list {
		return fmt.Errorf("flex offer announcements = %q, want %q", got, list)
	}
	return nil
}

func registerFlexOffers(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a (VET|VTO) of (\d+) heads? for "([^"]*)" on the "([^"]*)" shift of "([^"]*)" is opened$`, w.openFlexOffer)
	sc.Step(`^"([^"]*)" accepts the flex offer$`, func(who string) error {
		w.freshKey("POST", "/flex-offers/"+w.flexState().id+"/acceptances", jsonBody(map[string]string{"associate_id": who}))
		return nil
	})
	sc.Step(`^a VET of (\d+) heads? for "([^"]*)" on the "([^"]*)" shift of "([^"]*)" is opened until the shift starts$`, w.openFlexOfferUntilTheStart)
	sc.Step(`^the "([^"]*)" shift of "([^"]*)" is rescheduled to start "([^"]*)" and end "([^"]*)"$`, w.rescheduleShiftOf)
	sc.Step(`^the flex offer is (not )?expired$`, w.assertFlexExpired)
	sc.Step(`^the flex offer is withdrawn$`, func() error {
		w.freshKey("POST", "/flex-offers/"+w.flexState().id+"/closures", "")
		return nil
	})
	sc.Step(`^the flex offer is (OPEN|FILLED|CLOSED) with (\d+) of (\d+) heads at version (\d+)$`, w.assertFlexOffer)
	sc.Step(`^the flex offer announcements are "([^"]*)"$`, w.assertFlex)
	sc.Step(`^no flex offer announcement besides "FlexOfferOpened" was made$`, func() error { return w.assertFlex("FlexOfferOpened") })
	sc.Step(`^the last flex offer announcement closes the offer with "([^"]*)" at version (\d+)$`, w.assertFlexClosure)
	sc.Step(`^"([^"]*)" is not on the "([^"]*)" shift of "([^"]*)"$`, w.assertNotOnShift)
}

func (w *world) openFlexOffer(kind string, heads int, path, code, date string) error {
	shift, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	reason := map[string]string{"VET": "UNDERSTAFFED", "VTO": "OVERSTAFFED"}[kind]
	a := w.freshKey("POST", "/sites/WH1/flex-offers", jsonBody(map[string]any{
		"scheduled_shift_id": shift, "path": path, "kind": kind, "heads_offered": heads,
		"opens_at": "2026-12-20T12:00:00Z", "closes_at": "2026-12-21T12:00:00Z", "reason_code": reason,
	}))
	if id, ok := w.object()["id"].(string); ok && a.status == http.StatusCreated {
		w.flexState().id = id
	}
	return nil
}

func (w *world) assertFlexOffer(state string, taken, offered, version int) error {
	got, err := w.readFlex()
	if err != nil {
		return err
	}
	have := fmt.Sprint(got["state"], got["heads_accepted"], got["heads_offered"], got["version"])
	if want := fmt.Sprint(state, float64(taken), float64(offered), float64(version)); have != want {
		return fmt.Errorf("the offer is (state, taken, offered, version) %s, want %s", have, want)
	}
	return nil
}

func (w *world) assertFlexClosure(reason string, version int) error {
	evs, err := w.flexEvents()
	if err != nil || len(evs) == 0 {
		return fmt.Errorf("no flex offer announcement: %v", err)
	}
	last := evs[len(evs)-1]
	d := last["data"].(map[string]any)
	have := fmt.Sprint(last["name"], d["reason"], d["version"], d["flex_offer_id"])
	if want := fmt.Sprint("FlexOfferClosed", reason, float64(version), w.flexState().id); have != want {
		return fmt.Errorf("the last announcement is %v, want %s", last, want)
	}
	for k := range d {
		if strings.Contains(k, "associate") {
			return fmt.Errorf("the announcement names an associate: %v", d)
		}
	}
	return nil
}

func (w *world) assertNotOnShift(who, code, date string) error {
	shift, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	got, err := w.readRoster()
	if err != nil {
		return err
	}
	for _, a := range got["assignments"].([]any) {
		if m := a.(map[string]any); m["associate_id"] == who && m["scheduled_shift_id"] == shift {
			return fmt.Errorf("%s is on the shift: %v", who, m)
		}
	}
	return nil
}

// openFlexOfferUntilTheStart opens a VET whose window runs to the start of the shift: the DAY pattern starts at 06:00 in Lisbon,
// which is 06:00 UTC in December.
func (w *world) openFlexOfferUntilTheStart(heads int, path, code, date string) error {
	shift, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	a := w.freshKey("POST", "/sites/WH1/flex-offers", jsonBody(map[string]any{
		"scheduled_shift_id": shift, "path": path, "kind": "VET", "heads_offered": heads,
		"opens_at": "2026-12-20T12:00:00Z", "closes_at": date + "T06:00:00Z", "reason_code": "UNDERSTAFFED",
	}))
	if id, ok := w.object()["id"].(string); ok && a.status == http.StatusCreated {
		w.flexState().id = id
	}
	return nil
}

func (w *world) rescheduleShiftOf(code, date, start, end string) error {
	shift, err := w.shiftOf(code, date)
	if err != nil {
		return err
	}
	if a := w.freshKey("POST", "/scheduled-shifts/"+shift+"/reschedules", jsonBody(map[string]string{"start": start, "end": end})); a.status != http.StatusOK {
		return fmt.Errorf("reschedule = %d %s", a.status, a.body)
	}
	return nil
}

func (w *world) assertFlexExpired(not string) error {
	got, err := w.readFlex()
	if err != nil {
		return err
	}
	if want := not == ""; got["expired"] != want {
		return fmt.Errorf("expired = %v, want %v in %v", got["expired"], want, got)
	}
	return nil
}
