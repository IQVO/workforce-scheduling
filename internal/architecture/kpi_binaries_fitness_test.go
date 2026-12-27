package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// goImports returns the import paths of the non-test Go files of a directory.
func goImports(t *testing.T, dir string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			out[e.Name()] = append(out[e.Name()], p)
		}
	}
	return out
}

// callsOf returns the selector names a directory's non-test files call (`analyticsstore.NewPool` is "NewPool").
func callsOf(t *testing.T, dir string) map[string]bool {
	t.Helper()
	calls := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				calls[sel.Sel.Name] = true
			}
			return true
		})
	}
	return calls
}

// The reports process reads: it has no Kafka, opens only the read-only pool and never migrates; the projector writes and
// serves no report.
func TestTheReportsProcessIsReadOnlyAndTheProjectorServesNoReport(t *testing.T) {
	reports := filepath.Join("..", "..", "cmd", "scheduling-reports")
	for file, imps := range goImports(t, reports) {
		for _, p := range imps {
			if strings.Contains(p, "kafka") {
				t.Errorf("%s imports %s: the reports process has no Kafka", file, p)
			}
		}
	}
	calls := callsOf(t, reports)
	for _, banned := range []string{"NewPool", "Migrate", "Migrator", "NewProjection"} {
		if calls[banned] {
			t.Errorf("cmd/scheduling-reports calls %s: it only reads, through NewReadOnlyPool", banned)
		}
	}
	if !calls["NewReadOnlyPool"] || !calls["NewReader"] {
		t.Error("cmd/scheduling-reports does not open the read-only pool and the reader")
	}
	projector := callsOf(t, filepath.Join("..", "..", "cmd", "scheduling-projector"))
	for _, banned := range []string{"NewReportsRouter", "NewReadOnlyPool", "NewReader", "KPIReports"} {
		if projector[banned] {
			t.Errorf("cmd/scheduling-projector uses %s: it serves no report", banned)
		}
	}
	if !projector["NewPool"] || !projector["Migrate"] || !projector["NewProjection"] {
		t.Error("cmd/scheduling-projector does not migrate and write the analytical database")
	}
}
