package architecture

// ADR 0021 keeps the workforce KPIs a read-only analytical product and keeps them off people: nothing in the KPI domain, the
// analytical migration, the adapters over it, the reports API or the two binaries names a person's performance, a score, a rank,
// a rating or a productivity, and no table, field, parameter or path of them holds an associate. Decision 6a goes the other way
// too: no KPI is an input of the schedule, so no domain package of the roster imports the KPI package and no use case outside
// the KPI's own reaches for it.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

const kpiImport = modulePath + "/internal/domain/kpi"

// No other package of the domain knows the KPIs: they are folded from events and read, never consulted by the roster.
func TestNoDomainPackageButTheKPIImportsTheKPI(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	for _, pkg := range []string{"schedule", "coverage", "adherence", "rules", "profile", "calendar", "timeoff", "flex", "shared"} {
		rule := &configuration.DependenciesRule{
			Package:            "**.internal.domain." + pkg,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.domain.kpi"}},
		}
		assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
	}
}

// The KPI domain imports the shared kernel and nothing else of the service: the facts are plain values and no part of the
// roster, the application or an adapter is reachable from a formula.
func TestTheKPIDomainImportsOnlyTheSharedKernel(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	rule := &configuration.DependenciesRule{
		Package: "**.internal.domain.kpi",
		ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{
			"**.internal.domain.schedule", "**.internal.domain.coverage", "**.internal.domain.adherence", "**.internal.domain.rules", "**.internal.domain.profile",
			"**.internal.domain.calendar", "**.internal.domain.timeoff", "**.internal.domain.flex", "**.internal.application.**", "**.internal.adapters.**",
		}},
	}
	assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}

// kpiReaches returns what a file of the application layer says about the KPIs where it should not: a use case file that is
// not the KPI's own and imports the KPI domain or names a KPI port or repository type.
func kpiReaches(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(filepath.Base(name), "kpi") {
		return nil, nil
	}
	var found []string
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, "\"") == kpiImport {
			found = append(found, fset.Position(imp.Pos()).String()+": imports the KPI domain")
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && (pkg.Name == "ports" || pkg.Name == "repository") && strings.HasPrefix(sel.Sel.Name, "KPI") {
			found = append(found, fset.Position(sel.Pos()).String()+": names "+pkg.Name+"."+sel.Sel.Name)
		}
		return true
	})
	return found, nil
}

func TestNoUseCaseButTheKPIsOwnReachesForTheKPIs(t *testing.T) {
	checked := 0
	err := filepath.WalkDir(filepath.Join("..", "application", "usecases"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		found, err := kpiReaches(path, nil)
		if err != nil {
			return err
		}
		for _, f := range found {
			t.Errorf("%s: no KPI is an input of the schedule, the roster or any other use case (ADR 0021, decision 6a)", f)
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

func TestTheKPISensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		file, src string
		want      int
	}{
		"the roster imports the KPIs":      {"schedules.go", "package x\nimport _ \"" + kpiImport + "\"", 1},
		"coverage names the KPI reader":    {"coverage_record.go", "package x\nvar _ ports.KPIReader", 1},
		"the flex names a KPI row":         {"flex.go", "package x\nvar _ repository.KPIFilter", 1},
		"a KPI file imports the KPIs":      {"kpi_reports.go", "package x\nimport _ \"" + kpiImport + "\"", 0},
		"a look-alike package is no KPI":   {"flex.go", "package x\nimport _ \"" + kpiImport + "x\"", 0},
		"a port that only starts with KPI": {"schedules.go", "package x\nvar _ ports.Kpi", 0},
	} {
		got, err := kpiReaches(c.file, c.src)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != c.want {
			t.Errorf("%s: %d findings %v, want %d", name, len(got), got, c.want)
		}
	}
}
