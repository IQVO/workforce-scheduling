package events_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// An offer raised at a clock that is not UTC announces its instant in UTC.
func TestFlexEventsAnnounceUTCWhateverTheZoneOfTheClock(t *testing.T) {
	zone := time.FixedZone("X", 2*3600)
	at := time.Date(2026, 12, 26, 11, 0, 0, 0, zone) // 09:00 UTC
	o, err := flex.Open("0194f3c2-7b1a-7c3e-8a5f-1234567890ab", "WH1", shiftID, "PICK", flex.KindVET, 1,
		flex.Window{Opens: at, Closes: at.Add(24 * time.Hour)}, flex.ReasonUnderstaffed,
		flex.Shift{Site: "WH1", Start: at.Add(48 * time.Hour), End: at.Add(56 * time.Hour)}, flex.Coverage{Known: true, Required: 4, Published: 2}, at)
	check(t, err)
	_, err = o.Accept("A-1001", at.Add(time.Hour))
	check(t, err)
	for _, ev := range o.PullEvents() {
		m, err := fixedEncoder().Encode(context.Background(), ev)
		check(t, err)
		var env struct {
			Time string
			Data map[string]any
		}
		check(t, json.Unmarshal(m.Value, &env))
		if got, _ := env.Data["occurred_at"].(string); !strings.HasSuffix(got, "Z") || strings.Contains(got, "+02:00") {
			t.Errorf("%s: occurred_at = %q, want UTC", ev.EventName(), got)
		}
		if !strings.HasSuffix(env.Time, "Z") {
			t.Errorf("%s: time = %q, want UTC", ev.EventName(), env.Time)
		}
	}
}
