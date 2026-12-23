package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

type heldRules struct {
	cmd     usecases.SetWorkRulesCmd
	version int64
}

// rulesModel is the plain model of the service: what each site holds and the events expected.
type rulesModel struct {
	held   map[string]heldRules
	events []rules.WorkRulePolicyChanged
}

func drawSetCmd(rt *rapid.T) usecases.SetWorkRulesCmd {
	return usecases.SetWorkRulesCmd{
		Site: rapid.SampledFrom([]string{"WH1", "wh1"}).Draw(rt, "site"), MaxShiftMinutes: rapid.SampledFrom([]int{60, 480, 960}).Draw(rt, "shift"),
		MinRestMinutes: rapid.SampledFrom([]int{0, 660}).Draw(rt, "rest"), MaxWeeklyMinutes: rapid.SampledFrom([]int{600, 960, 10080}).Draw(rt, "weekly"),
		MaxConsecutiveDays: rapid.SampledFrom([]int{1, 6}).Draw(rt, "days"), PublishNoticeDays: rapid.SampledFrom([]int{0, 14}).Draw(rt, "notice"),
	}
}

func (m *rulesModel) step(rt *rapid.T, e *renv, cmd usecases.SetWorkRulesCmd) {
	e.clock.Advance(time.Minute)
	v, created, err := e.svc.SetWorkRules(context.Background(), cmd)
	prev, had := m.held[cmd.Site]
	switch {
	case cmd.MaxWeeklyMinutes < cmd.MaxShiftMinutes:
		if err == nil || errors.Is(err, rules.ErrNoChange) {
			rt.Fatalf("%+v: error = %v", cmd, err)
		}
	case had && prev.cmd == cmd:
		if !errors.Is(err, rules.ErrNoChange) {
			rt.Fatalf("%+v: error = %v, want no change", cmd, err)
		}
	default:
		if err != nil || created == had || v.Version != prev.version+1 {
			rt.Fatalf("%+v: %+v created=%v err=%v; had=%v prev=%+v", cmd, v, created, err, had, prev)
		}
		m.held[cmd.Site] = heldRules{cmd: cmd, version: v.Version}
		m.events = append(m.events, rules.WorkRulePolicyChanged{Site: shared.SiteCode(cmd.Site), Version: shared.Version(v.Version)})
	}
}

// A random sequence of SetWorkRules over two sites behaves like the plain model: a site's first valid
// command defines (version 1), a later different one replaces (version + 1), an equal one is refused, an
// invalid one is refused, and the events appended are exactly the effective commands, in order.
func TestPropSetWorkRulesAgainstAModel(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		e := newRulesEnv(t)
		m := &rulesModel{held: map[string]heldRules{}}
		for range rapid.IntRange(1, 25).Draw(rt, "steps") {
			m.step(rt, e, drawSetCmd(rt))
		}
		got := e.store.Appended()
		if len(got) != len(m.events) {
			rt.Fatalf("%d events, model %d", len(got), len(m.events))
		}
		for i, ev := range got {
			c := ev.(rules.WorkRulePolicyChanged)
			if c.Site != m.events[i].Site || c.Version != m.events[i].Version {
				rt.Fatalf("event %d = %+v, model %+v", i, c, m.events[i])
			}
		}
	})
}
