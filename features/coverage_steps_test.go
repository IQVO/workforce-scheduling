package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// plans is the state of the coverage scenarios: the CloudEvents id and the plan last delivered, and the outcome the
// use case that applies a labour plan gave it.
type plans struct {
	seq     int
	lastId  string
	last    coverage.Requirement
	outcome string
}

func (w *world) planState() *plans {
	if w.plans == nil {
		w.plans = &plans{}
	}
	return w.plans
}

// deliver applies a labour plan through the use case the Kafka consumer drives, over the twin of the scenario.
func (w *world) deliver(id string, req coverage.Requirement) error {
	p := w.planState()
	rec := &usecases.RecordLabourRequirement{
		Requirements: w.store.Requirements(), Consumed: w.store.ConsumedEvents(), Coverage: w.store.Coverage(), UoW: w.store, Clock: w.clock, Events: w.store, Flex: w.closer,
	}
	outcome, err := rec.Execute(context.Background(), id, req)
	if err != nil {
		return err
	}
	p.lastId, p.last, p.outcome = id, req, outcome
	return nil
}

func (w *world) planFor(code, date, path string, heads int, version int64) (coverage.Requirement, error) {
	id, err := w.shiftOf(code, date)
	if err != nil {
		return coverage.Requirement{}, err
	}
	return coverage.Requirement{
		Key:            coverage.PlanKey{Site: "WH1", ShiftId: code + "@" + date, Path: shared.QualificationName(path)},
		ScheduledShift: shared.ScheduledShiftId(id), PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceForecast, Version: version,
	}, nil
}

// coverageEvents are the CoverageGapDetected announcements, in order.
func (w *world) coverageEvents() ([]map[string]any, error) {
	all, err := w.announced()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range all {
		if e["name"] == "CoverageGapDetected" {
			out = append(out, e["data"].(map[string]any))
		}
	}
	return out, nil
}

func registerCoverage(sc *godog.ScenarioContext, w *world) {
	registerCoveragePlans(sc, w)
	registerCoverageChecks(sc, w)
}

func registerCoveragePlans(sc *godog.ScenarioContext, w *world) {
	apply := func(code, date, path string, heads int, version int64) error {
		req, err := w.planFor(code, date, path, heads, version)
		if err != nil {
			return err
		}
		p := w.planState()
		p.seq++
		return w.deliver(fmt.Sprintf("plan-%d", p.seq), req)
	}
	sc.Step(`^a labour plan requires (\d+) heads? of "([^"]*)" on the "([^"]*)" shift of "([^"]*)"$`, func(heads int, path, code, date string) error {
		return apply(code, date, path, heads, 1)
	})
	sc.Step(`^a labour plan of version (\d+) requires (\d+) heads? of "([^"]*)" on the "([^"]*)" shift of "([^"]*)"$`, func(version, heads int, path, code, date string) error {
		return apply(code, date, path, heads, int64(version))
	})
	sc.Step(`^the same labour plan is delivered again$`, func() error {
		p := w.planState()
		return w.deliver(p.lastId, p.last)
	})
	sc.Step(`^a legacy labour plan requires (\d+) heads? of "([^"]*)"$`, func(heads int, path string) error {
		p := w.planState()
		p.seq++
		return w.deliver(fmt.Sprintf("plan-%d", p.seq), coverage.Requirement{
			Key:          coverage.PlanKey{Site: "WH1", ShiftId: "LEGACY", Path: shared.QualificationName(path)},
			PlannedHeads: heads, Hours: 8, HeadsSource: coverage.SourceRequest, Version: 1,
		})
	})
}

func registerCoverageChecks(sc *godog.ScenarioContext, w *world) {
	registerCoverageRow(sc, w)
	registerCoverageAnnouncements(sc, w)
}

func registerCoverageRow(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the plan outcome is "([^"]*)"$`, func(want string) error {
		if got := w.planState().outcome; got != want {
			return fmt.Errorf("outcome = %q, want %q", got, want)
		}
		return nil
	})
	sc.Step(`^the coverage of the "([^"]*)" shift of "([^"]*)" for "([^"]*)" requires (\d+), has (\d+) published and (\d+) in draft, and is short by (\d+)$`,
		func(code, date, path string, required, published, draft, gap int) error {
			id, err := w.shiftOf(code, date)
			if err != nil {
				return err
			}
			a := w.send("GET", "/coverage/"+id+"/"+path, "", "")
			if a.status != 200 {
				return fmt.Errorf("coverage = %d %s", a.status, a.body)
			}
			got := w.object()
			for k, v := range map[string]int{"required_heads": required, "published_heads": published, "draft_heads": draft, "gap_heads": gap} {
				if got[k] != float64(v) {
					return fmt.Errorf("%s = %v, want %d (row %v)", k, got[k], v, got)
				}
			}
			return nil
		})
	sc.Step(`^(\d+) labour plans? names? no scheduled shift$`, func(n int) error {
		a := w.send("GET", "/coverage/unmatched", "", "")
		if got := w.object()["count"]; a.status != 200 || got != float64(n) {
			return fmt.Errorf("unmatched = %d %s, want %d", a.status, a.body, n)
		}
		return nil
	})
}

func registerCoverageAnnouncements(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the coverage announcements are "([^"]*)"$`, func(list string) error {
		evs, err := w.coverageEvents()
		if err != nil {
			return err
		}
		var got []string
		for _, d := range evs {
			got = append(got, fmt.Sprintf("gap %v", d["gap_heads"]))
		}
		if strings.Join(got, ", ") != list {
			return fmt.Errorf("coverage announcements = %q, want %q", strings.Join(got, ", "), list)
		}
		return nil
	})
	sc.Step(`^no coverage announcement was made$`, func() error {
		evs, err := w.coverageEvents()
		if err != nil || len(evs) != 0 {
			return fmt.Errorf("coverage announcements = %v, %v", evs, err)
		}
		return nil
	})
	sc.Step(`^every coverage announcement is at a higher version than the one before$`, func() error {
		evs, err := w.coverageEvents()
		if err != nil {
			return err
		}
		for i := 1; i < len(evs); i++ {
			if !(evs[i]["version"].(float64) > evs[i-1]["version"].(float64)) {
				return fmt.Errorf("announcement %d is at version %v after %v", i, evs[i]["version"], evs[i-1]["version"])
			}
		}
		return nil
	})
}
