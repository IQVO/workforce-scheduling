package a2a

// The problems of the agent are the REST adapter's, entry for entry: the same target error, the same slug and the same status
// (docs/adr/0022). The two adapters never import each other, so this test reads the REST catalogue's SOURCE; a status changed
// on one side and not the other fails here.

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

var restCatalogueFiles = []string{
	"../http/errors.go", "../http/errors_profile.go", "../http/errors_schedule.go", "../http/errors_timeoff.go",
	"../http/errors_flex.go", "../http/errors_adherence.go", "../http/errors_coverage.go",
}

// agentOnly are the problems with no REST catalogue entry: the REST adapter writes them itself (its retryable 503 is a value,
// not an entry) or they are about the shape of a skill request, which REST has no counterpart of.
var agentOnly = map[string]bool{"temporarily-unavailable": true, "internal-error": true}

type twin struct {
	target string
	status int
}

// restEntries reads slug -> (target, status) off the REST catalogue literals: {target, entry(status, "slug", "title"), replayX}.
func restEntries(t *testing.T, path string) map[string]twin {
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
			if !ok || len(entry.Elts) != 3 {
				continue
			}
			call, ok := entry.Elts[1].(*ast.CallExpr)
			if !ok || len(call.Args) != 3 {
				continue
			}
			out[unquote(t, call.Args[1])] = twin{types.ExprString(entry.Elts[0]), atoi(t, call.Args[0])}
		}
		return true
	})
	return out
}

// mineEntries reads the same off this adapter's catalogue literals: {target, status, "slug", "title", "detail"}.
func mineEntries(t *testing.T) map[string]twin {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "errors_catalogue.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]twin{}
	ast.Inspect(file, func(n ast.Node) bool {
		entry, ok := n.(*ast.CompositeLit)
		if !ok || len(entry.Elts) != 5 {
			return true
		}
		out[unquote(t, entry.Elts[2])] = twin{types.ExprString(entry.Elts[0]), atoi(t, entry.Elts[1])}
		return true
	})
	return out
}

func atoi(t *testing.T, e ast.Expr) int {
	t.Helper()
	n, err := strconv.Atoi(e.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func unquote(t *testing.T, e ast.Expr) string {
	t.Helper()
	s, err := strconv.Unquote(e.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEveryProblemOfTheAgentHasTheTargetAndStatusOfItsRESTTwin(t *testing.T) {
	rest := map[string]twin{}
	for _, path := range restCatalogueFiles {
		for slug, tw := range restEntries(t, path) {
			if _, dup := rest[slug]; !dup { // the first entry of a slug wins, as the REST catalogue matches in order
				rest[slug] = tw
			}
		}
	}
	if len(rest) < 40 {
		t.Fatalf("read %d REST catalogue entries: teach this test the new shape", len(rest))
	}
	mine := mineEntries(t)
	if len(mine) != len(problemCatalogue) {
		t.Fatalf("read %d entries of the catalogue, it holds %d", len(mine), len(problemCatalogue))
	}
	for _, e := range problemCatalogue {
		twin, has := rest[e.slug]
		got := mine[e.slug]
		switch {
		case !has && !agentOnly[e.slug]:
			t.Errorf("%s has no entry in the REST catalogue: add one there, or list it in agentOnly", e.slug)
		case has && (got.target != twin.target || e.status != twin.status):
			t.Errorf("%s is %+v here and %+v in the REST catalogue: one problem and one status on both surfaces", e.slug, got, twin)
		}
	}
}

func TestTheCatalogueHasNoDuplicateSlugOrTarget(t *testing.T) {
	slugs, targets := map[string]bool{}, map[error]bool{}
	for _, e := range problemCatalogue {
		if slugs[e.slug] {
			t.Errorf("slug %s is declared twice", e.slug)
		}
		if targets[e.target] {
			t.Errorf("the target of %s is declared twice", e.slug)
		}
		slugs[e.slug], targets[e.target] = true, true
	}
}

// Every error a read of the use cases can answer with a typed refusal is in the catalogue: one that fell outside it would be
// reported as internal-error.
func TestTheMissesOfTheReadsAreInTheCatalogue(t *testing.T) {
	for _, target := range []error{usecases.ErrScheduleNotFound, usecases.ErrTimeOffNotFound, usecases.ErrFlexOfferNotFound, usecases.ErrInvalidListQuery} {
		var found bool
		for _, e := range problemCatalogue {
			found = found || errors.Is(target, e.target)
		}
		if !found {
			t.Errorf("%v is not in the catalogue", target)
		}
	}
}
