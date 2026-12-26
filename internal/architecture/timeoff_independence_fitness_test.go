package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

// ADR 0018 keeps the time off requests apart from the rest of the domain. The roster learns of an approved window through the
// facts it is handed (schedule.AssociateFact.TimeOff, plain windows), never by importing the aggregate; the aggregate reads
// the roster through a port, never by importing it; and the coverage and the adherence, which read the published roster, know
// nothing of it.

// The domain packages that do not know the time off requests: no one of them imports the aggregate.
func TestNoDomainPackageButTheTimeOffImportsTheTimeOff(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	for _, pkg := range []string{"schedule", "coverage", "adherence", "rules", "profile", "calendar", "shared"} {
		rule := &configuration.DependenciesRule{
			Package:            "**.internal.domain." + pkg,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.domain.timeoff"}},
		}
		assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
	}
}

// The aggregate imports the shared kernel and the calendar's zone rules, and nothing else of the domain.
func TestTheTimeOffAggregateImportsOnlyTheSharedKernelAndTheCalendar(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	rule := &configuration.DependenciesRule{
		Package: "**.internal.domain.timeoff",
		ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{
			"**.internal.domain.schedule", "**.internal.domain.coverage", "**.internal.domain.adherence", "**.internal.domain.rules", "**.internal.domain.profile",
			"**.internal.application.**", "**.internal.adapters.**",
		}},
	}
	assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}

// crossReads returns what a file of the use cases says about the three that must not meet: a file of the time off
// that names the coverage or the adherence (their ports, views or projectors), and a file of the coverage or the adherence
// that names the time off.
func crossReads(name string, src string) []string {
	base := filepath.Base(name)
	var found []string
	has := func(words ...string) {
		for _, w := range words {
			if strings.Contains(src, w) {
				found = append(found, base+" names "+w)
			}
		}
	}
	switch {
	case strings.HasPrefix(base, "timeoff"):
		has("ports.Coverage", "ports.Adherence", "ports.Attendance", "repository.Coverage", "repository.Adherence", "domain/coverage\"", "domain/adherence\"", ".Adherence.", ".Coverage.")
	case strings.HasPrefix(base, "coverage") || strings.HasPrefix(base, "adherence"):
		has("ports.TimeOff", "repository.TimeOff", "domain/timeoff\"", "TimeOffService")
	}
	return found
}

func TestTheTimeOffUseCasesAndTheReadModelsNeverReachForEachOther(t *testing.T) {
	checked := 0
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	err := filepath.WalkDir(filepath.Join("..", "application", "usecases"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		for _, f := range crossReads(path, read(path)) {
			t.Errorf("%s: the time off, the coverage and the adherence never read each other (ADR 0018)", f)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the use cases are", checked)
	}
}

func TestTheTimeOffSensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		file, src string
		want      int
	}{
		"time off reads the coverage":     {"timeoff.go", "var _ ports.CoverageReader", 1},
		"time off reads the adherence":    {"timeoff_queries.go", "x := s.d.Adherence.ForSchedule", 1},
		"time off imports the adherence":  {"timeoff.go", "\"x/internal/domain/adherence\"", 1},
		"coverage reads the time off":     {"coverage.go", "var _ ports.TimeOffRepo", 1},
		"adherence names the service":     {"adherence_projector.go", "TimeOffService", 1},
		"the roster reads the time off":   {"schedules_facts.go", "ports.TimeOffRepo", 0},
		"time off reads the roster":       {"timeoff.go", "ports.RosterFacts", 0},
		"the coverage reads the coverage": {"coverage.go", "ports.CoverageReader", 0},
	} {
		if got := crossReads(c.file, c.src); len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
}
