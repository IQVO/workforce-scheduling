package composition_test

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestAdherenceConfigDefaultsAndValues(t *testing.T) {
	got, err := composition.AdherenceConfig(env(nil))
	if err != nil || got != adherence.DefaultConfig() {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = composition.AdherenceConfig(env(map[string]string{
		composition.EnvLateGrace: "0s", composition.EnvNoShowAfter: "8h", composition.EnvEarlyLeaveTolerance: "1h30m",
	}))
	if err != nil || got.LateGrace != 0 || got.NoShowAfter != 8*time.Hour || got.EarlyLeaveTolerance != 90*time.Minute {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = composition.AdherenceConfig(env(map[string]string{composition.EnvNoShowAfter: "10m"})); err != nil || got.NoShowAfter != 10*time.Minute {
		t.Fatalf("a no show limit equal to the default grace: %+v %v", got, err)
	}
}

func TestAdherenceConfigRefusesWhatBreaksTheLimitsNamingTheVariable(t *testing.T) {
	cases := []struct {
		name string
		kv   map[string]string
		want []string
	}{
		{"not a duration", map[string]string{composition.EnvLateGrace: "ten"}, []string{composition.EnvLateGrace}},
		{"a number without a unit", map[string]string{composition.EnvNoShowAfter: "60"}, []string{composition.EnvNoShowAfter}},
		{"negative", map[string]string{composition.EnvEarlyLeaveTolerance: "-1m"}, []string{composition.EnvEarlyLeaveTolerance}},
		{"over eight hours", map[string]string{composition.EnvLateGrace: "8h1s"}, []string{composition.EnvLateGrace}},
		{"no show over eight hours", map[string]string{composition.EnvNoShowAfter: "9h"}, []string{composition.EnvNoShowAfter}},
		{"no show zero", map[string]string{composition.EnvNoShowAfter: "0s"}, []string{composition.EnvNoShowAfter}},
		{"no show zero beside a grace of zero", map[string]string{composition.EnvLateGrace: "0s", composition.EnvNoShowAfter: "0s"}, []string{composition.EnvNoShowAfter}},
		{"no show before the grace", map[string]string{composition.EnvLateGrace: "30m", composition.EnvNoShowAfter: "29m"}, []string{composition.EnvNoShowAfter, composition.EnvLateGrace}},
		{"default no show below a long grace", map[string]string{composition.EnvLateGrace: "2h"}, []string{composition.EnvNoShowAfter}},
		{"every problem at once", map[string]string{composition.EnvLateGrace: "x", composition.EnvNoShowAfter: "y", composition.EnvEarlyLeaveTolerance: "z"},
			[]string{composition.EnvLateGrace, composition.EnvNoShowAfter, composition.EnvEarlyLeaveTolerance}},
	}
	for _, c := range cases {
		_, err := composition.AdherenceConfig(env(c.kv))
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not name %s", c.name, err, w)
			}
		}
	}
}

// The group decides one thing for every binary that judges: whether the facts of the floor are collected.
func TestAdherenceConfigCollectsTheFloorOnlyWithAGroup(t *testing.T) {
	for raw, want := range map[string]bool{"": false, "   ": false, "g": true, " g ": true, "workforce-scheduling-attendance": true} {
		got, err := composition.AdherenceConfig(env(map[string]string{composition.EnvConsumerGroup: raw}))
		if err != nil || got.FactsCollected != want {
			t.Errorf("group %q: collected %v, %v; want %v", raw, got.FactsCollected, err, want)
		}
	}
	for _, bad := range []string{"a b", "g\nx", "g\rx", "a/b", "é", "g,h", strings.Repeat("x", 256)} {
		got, err := composition.AdherenceConfig(env(map[string]string{composition.EnvConsumerGroup: bad}))
		if err == nil || !strings.Contains(err.Error(), composition.EnvConsumerGroup) || got.FactsCollected {
			t.Errorf("group %q: %v %v", bad, err, got.FactsCollected)
		}
	}
	// the flag is the only difference from the defaults
	got, _ := composition.AdherenceConfig(env(map[string]string{composition.EnvConsumerGroup: "g"}))
	want := adherence.DefaultConfig()
	want.FactsCollected = true
	if got != want {
		t.Fatalf("%+v", got)
	}
}
