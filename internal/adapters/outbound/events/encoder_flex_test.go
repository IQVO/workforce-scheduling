package events_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

const flexSubject = "WH1/0194f3c2-7b1a-7c3e-8a5d-1234567890ab/PICK"

// flexRaised drives a real offer: opened on the 26th at nine over a gap of 2, two heads taken at ten and eleven. It returns what it
// raised, in order: the opening, the first head, the second head and the fill that follows it.
func flexRaised(t *testing.T) []flex.Event {
	t.Helper()
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	o, err := flex.Open("0194f3c2-7b1a-7c3e-8a5f-1234567890ab", "WH1", shiftID, "PICK", flex.KindVET, 2,
		flex.Window{Opens: at, Closes: at.Add(24 * time.Hour)}, flex.ReasonUnderstaffed,
		flex.Shift{Site: "WH1", Start: at.Add(48 * time.Hour), End: at.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 4, Published: 2}, at)
	check(t, err)
	_, err = o.Accept("A-1001", at.Add(time.Hour))
	check(t, err)
	_, err = o.Accept("A-1002", at.Add(2*time.Hour))
	check(t, err)
	return o.PullEvents()
}

// flexGapClosed is the same offer closed by the roster after one head: the gap is gone with a head of the offer still free.
func flexGapClosed(t *testing.T) flex.Event {
	t.Helper()
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	o, err := flex.Open("0194f3c2-7b1a-7c3e-8a5f-1234567890ab", "WH1", shiftID, "PICK", flex.KindVET, 2,
		flex.Window{Opens: at, Closes: at.Add(24 * time.Hour)}, flex.ReasonUnderstaffed,
		flex.Shift{Site: "WH1", Start: at.Add(48 * time.Hour), End: at.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 4, Published: 2}, at)
	check(t, err)
	_, err = o.Accept("A-1001", at.Add(time.Hour))
	check(t, err)
	closed, err := o.CloseIfStale(flex.Coverage{Known: true, Required: 4, Published: 4}, false, at.Add(90*time.Minute))
	check(t, err)
	if !closed {
		t.Fatal("the gap is closed and the offer stands")
	}
	return o.PullEvents()[2]
}

func TestFlexOfferEnvelopeGoldenFiles(t *testing.T) {
	evs := flexRaised(t)
	for name, tc := range map[string]struct {
		ev   flex.Event
		typ  string
		want string
	}{
		"flex_offer_opened":     {evs[0], "FlexOfferOpened", "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e31"},
		"flex_offer_accepted":   {evs[1], "FlexOfferAccepted", "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e32"},
		"flex_offer_filled":     {evs[3], "FlexOfferClosed", "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e33"},
		"flex_offer_gap_closed": {flexGapClosed(t), "FlexOfferClosed", "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e34"},
	} {
		m, err := encoderWithID(tc.want).Encode(context.Background(), tc.ev)
		check(t, err)
		golden(t, name, m.Value)
		if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != flexSubject || m.EventID != tc.want {
			t.Fatalf("%s: topic %q key %q id %q", name, m.Topic, m.Key, m.EventID)
		}
		if want := "com.warehouse.wms.workforce-scheduling.flexoffer." + tc.typ; m.EventType != want {
			t.Fatalf("%s: type = %q, want %q", name, m.EventType, want)
		}
		if len(m.Headers) != 1 || m.Headers[0].Key != "content-type" {
			t.Fatalf("%s: headers = %+v", name, m.Headers)
		}
	}
}

// The payloads are exactly the fields of the contract: no associate, no wage, no cost, no score and no free text.
func TestFlexOfferPayloadsHaveExactlyTheDocumentedFields(t *testing.T) {
	evs := flexRaised(t)
	common := []string{"site", "flex_offer_id", "scheduled_shift_id", "path", "kind", "heads_offered", "heads_accepted", "version", "occurred_at"}
	for i, wantExtra := range []string{"", "", "", "reason"} {
		data := flexData(t, evs[i])
		want := slices.Clone(common)
		if wantExtra != "" {
			want = append(want, wantExtra)
		}
		if len(data) != len(want) {
			t.Fatalf("event %d: data = %v", i, data)
		}
		for _, k := range want {
			if _, ok := data[k]; !ok {
				t.Errorf("event %d: no %q in %v", i, k, data)
			}
		}
		assertNoBannedField(t, i, data)
	}
	data := flexData(t, evs[3])
	for k, want := range map[string]any{"reason": "FILLED", "heads_accepted": float64(2), "heads_offered": float64(2), "version": float64(4), "kind": "VET"} {
		if data[k] != want {
			t.Errorf("%s = %v, want %v in %v", k, data[k], want, data)
		}
	}
}

// flexData encodes the event and returns the data of its envelope.
func flexData(t *testing.T, ev calendar.Event) map[string]any {
	t.Helper()
	m, err := fixedEncoder().Encode(context.Background(), ev)
	check(t, err)
	var env struct {
		Data map[string]any `json:"data"`
	}
	check(t, json.Unmarshal(m.Value, &env))
	return env.Data
}

func assertNoBannedField(t *testing.T, i int, data map[string]any) {
	t.Helper()
	for k := range data {
		for _, banned := range []string{"associate", "wage", "cost", "score", "performance", "pay"} {
			if strings.Contains(k, banned) {
				t.Errorf("event %d: field %q", i, k)
			}
		}
	}
}

// An event of no site, no shift or no path has no subject: the envelope refuses it instead of publishing it under another key.
func TestAFlexOfferEventOfAnInvalidKeyIsRefused(t *testing.T) {
	ok := flexRaised(t)[0].(flex.FlexOfferOpened)
	for name, mutate := range map[string]func(*flex.FlexOfferOpened){
		"no site":  func(e *flex.FlexOfferOpened) { e.Site = "" },
		"no shift": func(e *flex.FlexOfferOpened) { e.ScheduledShiftId = "" },
		"no path":  func(e *flex.FlexOfferOpened) { e.Path = "" },
	} {
		ev := ok
		mutate(&ev)
		if _, err := fixedEncoder().Encode(context.Background(), ev); err == nil {
			t.Errorf("%s: encoded", name)
		}
		var closed calendar.Event = flex.FlexOfferClosed{Header: ev.Header, Reason: flex.CloseFilled}
		if _, err := fixedEncoder().Encode(context.Background(), closed); err == nil {
			t.Errorf("%s: a closure was encoded", name)
		}
		var accepted calendar.Event = flex.FlexOfferAccepted(ev)
		if _, err := fixedEncoder().Encode(context.Background(), accepted); err == nil {
			t.Errorf("%s: an acceptance was encoded", name)
		}
	}
}
