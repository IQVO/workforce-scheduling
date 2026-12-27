package mcp

// The problem catalogue of the MCP tools is the REST adapter's, entry for entry: the same target error, the same slug,
// the same status and the same replay class (docs/idempotency-replay-classes.md). The two adapters never import each
// other, so this test reads the REST catalogue's SOURCE; a class changed on one side and not the other fails here.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"strings"
	"testing"
)

var restCatalogueFiles = []string{
	"../http/errors.go", "../http/errors_profile.go", "../http/errors_rules.go", "../http/errors_schedule.go", "../http/errors_coverage.go",
}

// mcpOnly are the entries with no REST catalogue entry: the problems the REST adapter writes itself (its idempotency
// middleware, its request parsing) and the attribution only this adapter takes.
var mcpOnly = map[string]bool{
	"idempotency-key-required": true, "idempotency-key-invalid": true, "idempotency-key-reused": true, "invalid-initiator": true,
}

type twin struct {
	target string
	status int
	class  string
}

// slugsOf reads slug -> (target, status, class) off the catalogue literals of a source file. A REST entry is
// {target, entry(status, "slug", "title"), replayX}; an MCP one is {target, "slug", status, replayX}.
func slugsOf(t *testing.T, path string, mcpShape bool) map[string]twin {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := map[string]twin{}
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, e := range lit.Elts {
			entry, ok := e.(*ast.CompositeLit)
			if !ok {
				continue
			}
			if slug, tw, ok := readEntry(t, entry, mcpShape); ok {
				out[slug] = tw
			}
		}
		return true
	})
	return out
}

func intOf(t *testing.T, e ast.Expr) int {
	t.Helper()
	n, err := strconv.Atoi(e.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func stringOf(t *testing.T, e ast.Expr) string {
	t.Helper()
	s, err := strconv.Unquote(e.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readEntry(t *testing.T, entry *ast.CompositeLit, mcpShape bool) (string, twin, bool) {
	t.Helper()
	parts := entry.Elts
	if mcpShape {
		if len(parts) != 4 {
			return "", twin{}, false
		}
		return stringOf(t, parts[1]), twin{types.ExprString(parts[0]), intOf(t, parts[2]), types.ExprString(parts[3])}, true
	}
	if len(parts) != 3 {
		return "", twin{}, false
	}
	call, ok := parts[1].(*ast.CallExpr)
	if !ok || len(call.Args) != 3 {
		return "", twin{}, false
	}
	return stringOf(t, call.Args[1]), twin{types.ExprString(parts[0]), intOf(t, call.Args[0]), types.ExprString(parts[2])}, true
}

// className is the identifier the catalogue literals spell a class with.
func className(c replayClass) string {
	switch c {
	case replayFinal:
		return "replayFinal"
	case replayRetryable:
		return "replayRetryable"
	}
	return "replayUnset"
}

func restCatalogue(t *testing.T) map[string]twin {
	t.Helper()
	all := map[string]twin{}
	for _, path := range restCatalogueFiles {
		for slug, tw := range slugsOf(t, path, false) {
			if _, dup := all[slug]; !dup { // the first entry of a slug wins, as the REST catalogue matches in order
				all[slug] = tw
			}
		}
	}
	if len(all) < 40 {
		t.Fatalf("read %d REST catalogue entries: teach this test the new shape", len(all))
	}
	return all
}

func TestEveryMCPProblemDeclaresTheTargetStatusAndClassOfItsRESTTwin(t *testing.T) {
	rest := restCatalogue(t)
	mine := slugsOf(t, "errors_catalogue.go", true)
	if len(mine) != len(errorCatalogue) {
		t.Fatalf("read %d entries of the MCP catalogue, it holds %d", len(mine), len(errorCatalogue))
	}
	for _, e := range errorCatalogue {
		if e.class == replayUnset {
			t.Errorf("%s has no replay class: declare replayFinal or replayRetryable on its entry", e.slug)
		}
		twin, has := rest[e.slug]
		got := mine[e.slug]
		switch {
		case !has && !mcpOnly[e.slug]:
			t.Errorf("%s has no entry in the REST catalogue: add one there, or list it in mcpOnly", e.slug)
		case has && (got.target != twin.target || e.status != twin.status || className(e.class) != twin.class):
			t.Errorf("%s is %+v here and %+v in the REST catalogue: one problem, one status and one class on both surfaces", e.slug, got, twin)
		}
	}
}

// Every problem the schedule can answer on its publication is in the MCP catalogue: a violation, a refusal or a miss
// that fell outside it would be reported as internal-error.
func TestEveryRESTSchedulePublicationProblemIsInTheMCPCatalogue(t *testing.T) {
	mine := slugsOf(t, "errors_catalogue.go", true)
	for slug := range slugsOf(t, "../http/errors_schedule.go", false) {
		// changed because: the schedule proposal is REST only (ADR 0020, the tool ceiling of ADR 0015), so its refusals are not
		// problems a tool can answer.
		if strings.HasPrefix(slug, "proposal-") {
			continue
		}
		if _, ok := mine[slug]; !ok {
			t.Errorf("the REST schedule problem %s is not in the MCP catalogue", slug)
		}
	}
}

func TestTheMCPCatalogueHasNoDuplicateSlugOrTarget(t *testing.T) {
	slugs, targets := map[string]bool{}, map[error]bool{}
	for _, e := range errorCatalogue {
		if slugs[e.slug] {
			t.Errorf("slug %s is declared twice", e.slug)
		}
		if targets[e.target] {
			t.Errorf("the target of %s is declared twice", e.slug)
		}
		slugs[e.slug], targets[e.target] = true, true
	}
}
