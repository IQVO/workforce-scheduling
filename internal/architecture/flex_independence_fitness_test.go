package architecture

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

// ADR 0019 keeps the flex offers apart from the rest of the domain, and keeps what a person did out of who may take one. The
// roster learns of an acceptance through the use case of the roster that the acceptance calls, never by importing the
// aggregate; the aggregate reads the shift and the coverage as plain facts it is handed; and neither adherence nor
// performance, a wage or a cost is ever an input of an offer decision.

const flexImport = modulePath + "/internal/domain/flex"

// The domain packages that do not know the flex offers: no one of them imports the aggregate.
func TestNoDomainPackageButTheFlexImportsTheFlexOffers(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	for _, pkg := range []string{"schedule", "coverage", "adherence", "rules", "profile", "calendar", "timeoff", "shared"} {
		rule := &configuration.DependenciesRule{
			Package:            "**.internal.domain." + pkg,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.domain.flex"}},
		}
		assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
	}
}

// The aggregate imports the shared kernel and nothing else of the domain: the shift and the coverage are facts it is handed,
// and adherence and time off are not its business.
func TestTheFlexAggregateImportsOnlyTheSharedKernel(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	rule := &configuration.DependenciesRule{
		Package: "**.internal.domain.flex",
		ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{
			"**.internal.domain.schedule", "**.internal.domain.coverage", "**.internal.domain.adherence", "**.internal.domain.rules", "**.internal.domain.profile",
			"**.internal.domain.calendar", "**.internal.domain.timeoff", "**.internal.application.**", "**.internal.adapters.**",
		}},
	}
	assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}

// flexReaches returns what a file of the application layer says about the flex offers and the adherence where it should not:
// a use case file of the flex offers that reaches the adherence or the attendance copy (their ports, views, projector or domain
// package), and a use case file that is not the flex offers' and names more of them than the hook it is allowed.
func flexReaches(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(name)
	isFlex := strings.HasPrefix(base, "flex")
	var found []string
	for _, imp := range file.Imports {
		if msg := flexImportSmell(strings.Trim(imp.Path.Value, "\""), base, isFlex); msg != "" {
			found = append(found, fset.Position(imp.Pos()).String()+": "+msg)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if msg := flexSelectorSmell(sel, isFlex); msg != "" {
				found = append(found, fset.Position(sel.Pos()).String()+": "+msg)
			}
		}
		return true
	})
	return found, nil
}

func flexImportSmell(path, base string, isFlex bool) string {
	switch {
	case isFlex && path == adherenceImport:
		return "a flex file imports the adherence domain"
	case !isFlex && path == flexImport && base != "schedules_commands.go" && base != "coverage_record.go":
		return "imports the flex offers"
	}
	return ""
}

func flexSelectorSmell(sel *ast.SelectorExpr, isFlex bool) string {
	if inner, ok := sel.X.(*ast.SelectorExpr); ok && isFlex && inner.Sel.Name == "Adherence" {
		return "a flex file calls Adherence." + sel.Sel.Name
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || (pkg.Name != "ports" && pkg.Name != "repository") {
		return ""
	}
	switch {
	case isFlex && namesAdherence(sel.Sel.Name):
		return "a flex file reads " + pkg.Name + "." + sel.Sel.Name
	case isFlex && strings.HasPrefix(sel.Sel.Name, "Coverage") && sel.Sel.Name != "CoverageProjector":
		// the coverage is read through the offer repository's own methods, never through the read model of the coverage
		return "a flex file reads " + pkg.Name + "." + sel.Sel.Name
	case !isFlex && strings.HasPrefix(sel.Sel.Name, "Flex"):
		return "names " + pkg.Name + "." + sel.Sel.Name
	}
	return ""
}

func TestAdherenceAndTheCoverageReadModelAreNeverAnInputOfAFlexOffer(t *testing.T) {
	checked := 0
	err := filepath.WalkDir(filepath.Join("..", "application", "usecases"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		found, err := flexReaches(path, nil)
		if err != nil {
			return err
		}
		for _, f := range found {
			t.Errorf("%s: adherence is never an input of an offer and the flex offers read the coverage only through their own port (ADR 0019)", f)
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

func TestTheFlexSensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		file, src string
		want      int
	}{
		"flex imports the adherence":   {"flex.go", "package x\nimport _ \"" + adherenceImport + "\"", 1},
		"flex reads the adherence":     {"flex_closer.go", "package x\nvar _ ports.AdherenceReader", 1},
		"flex reads the attendance":    {"flex.go", "package x\nvar _ ports.AttendanceCopy", 1},
		"flex calls the adherence":     {"flex.go", "package x\nfunc f() { s.d.Adherence.ForSchedule() }", 1},
		"flex reads the coverage":      {"flex_queries.go", "package x\nvar _ ports.CoverageReader", 1},
		"flex reads the coverage view": {"flex.go", "package x\nvar _ repository.CoverageEntry", 1},
		"flex names the projector":     {"flex.go", "package x\nvar _ ports.CoverageProjector", 0},
		"timeoff names the offers":     {"timeoff.go", "package x\nvar _ ports.FlexOfferRepo", 1},
		"adherence imports the flex":   {"adherence_projector.go", "package x\nimport _ \"" + flexImport + "\"", 1},
		"the roster hook imports it":   {"schedules_commands.go", "package x\nimport _ \"" + flexImport + "\"", 0},
		"the plan hook imports it":     {"coverage_record.go", "package x\nimport _ \"" + flexImport + "\"", 0},
		"the roster reads adherence":   {"schedules.go", "package x\nvar _ ports.AdherenceReader", 0},
	} {
		got, err := flexReaches(c.file, c.src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
}

// flexBanned names a field no offer, view, body or event may have: the offers are decided on the coverage and the roster, never
// on what an associate earns, costs or has done.
var flexBanned = []string{"wage", "salary", "pay", "cost", "rate", "score", "performance", "adherence", "productivity", "rank"}

func flexFieldSmells(src any, name string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		if st, ok := n.(*ast.StructType); ok {
			for _, f := range st.Fields.List {
				found = append(found, bannedNames(name, f)...)
			}
		}
		return true
	})
	return found, nil
}

// bannedNames returns one finding for each banned word that a field's names or its tag hold.
func bannedNames(file string, f *ast.Field) []string {
	var names, found []string
	for _, id := range f.Names {
		names = append(names, id.Name)
	}
	if f.Tag != nil {
		names = append(names, f.Tag.Value)
	}
	for _, nm := range names {
		for _, b := range flexBanned {
			if strings.Contains(strings.ToLower(nm), b) {
				found = append(found, file+": a field "+nm+" names "+b)
			}
		}
	}
	return found
}

// No wage, cost, performance or adherence field exists anywhere in the flex offers: the domain package, the views, the
// REST bodies and the event payloads. Neither is anything of the sort an input: the aggregate takes the shift and the coverage.
func TestNoWageCostOrPerformanceFieldExistsInTheFlexOffers(t *testing.T) {
	files := 0
	for _, glob := range []string{
		filepath.Join("..", "domain", "flex", "*.go"), filepath.Join("..", "application", "views", "flex.go"), filepath.Join("..", "application", "repository", "flex.go"),
		filepath.Join("..", "application", "usecases", "flex*.go"), filepath.Join("..", "adapters", "inbound", "http", "flex*.go"),
		filepath.Join("..", "adapters", "outbound", "events", "payloads_flex.go"),
	} {
		paths, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			files++
			found, err := flexFieldSmells(nil, path)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range found {
				t.Errorf("%s (ADR 0019: no wage, cost or performance is an input of a flex offer)", f)
			}
		}
	}
	if files < 10 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the flex offers are", files)
	}
}

func TestTheFlexFieldSensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"a wage field":        {"package x\ntype T struct{ HourlyWage int }", 1},
		"a cost tag":          {"package x\ntype T struct{ A int `json:\"cost_cents\"` }", 1},
		"a performance field": {"package x\ntype T struct{ PerformanceScore float64 }", 2},
		"an adherence field":  {"package x\ntype T struct{ Adherence string }", 1},
		"a clean struct":      {"package x\ntype T struct{ Heads int; Path string }", 0},
	} {
		got, err := flexFieldSmells(c.src, "x.go")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
}
