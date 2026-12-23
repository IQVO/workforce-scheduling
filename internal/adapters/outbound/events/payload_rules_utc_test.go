package events_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// An instant in another zone is written in UTC in both places a consumer compares: the CloudEvents time and
// data.occurred_at.
func TestTheWorkRulePayloadCarriesTheInstantInUTC(t *testing.T) {
	at := time.Date(2026, 12, 1, 18, 30, 0, 123456000, time.FixedZone("far", 5*3600+1800))
	first := rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}
	changed := first
	changed.MaxShiftMinutes = 480
	site, err := shared.NewSiteCode(ruleSite)
	check(t, err)
	p, err := rules.Define(site, first, at)
	check(t, err)
	check(t, p.Change(changed, at.Add(time.Hour)))
	want := []string{"2026-12-01T13:00:00.123456Z", "2026-12-01T14:00:00.123456Z"}
	evs := p.PullEvents()
	if len(evs) != len(want) {
		t.Fatalf("%d events, want %d", len(evs), len(want))
	}
	for i, ev := range evs {
		m, err := fixedEncoder().Encode(context.Background(), ev)
		check(t, err)
		var env struct {
			Time string
			Data map[string]any
		}
		check(t, json.Unmarshal(m.Value, &env))
		if env.Data["occurred_at"] != want[i] || env.Time != want[i] {
			t.Errorf("event %d: occurred_at %q time %q, want %q for both", i, env.Data["occurred_at"], env.Time, want[i])
		}
	}
}
