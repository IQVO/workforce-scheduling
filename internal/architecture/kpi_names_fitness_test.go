package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"gopkg.in/yaml.v3"
)

// kpiBannedWords are the words that would make a KPI a measure of a person. They are compared with the WORDS of an identifier or a
// text (split at underscores, hyphens, digits and case changes), so `operating` or `generating` is not `rating`.
var kpiBannedWords = map[string]bool{
	"performance": true, "performances": true, "score": true, "scores": true, "scoring": true, "scored": true, "rank": true, "ranks": true,
	"ranking": true, "rankings": true, "ranked": true, "rating": true, "ratings": true, "rated": true, "productivity": true, "productive": true,
	"leaderboard": true,
}

// kpiWords splits a name or a text into lower-case words at every non-letter and at every lower-to-upper case change.
func kpiWords(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	prev := ' '
	for _, r := range s {
		switch {
		case !unicode.IsLetter(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return out
}

// kpiBannedIn returns the banned words a text holds.
func kpiBannedIn(s string) []string {
	var found []string
	for _, w := range kpiWords(s) {
		if kpiBannedWords[w] {
			found = append(found, w)
		}
	}
	return found
}

var kpiSQLComment = regexp.MustCompile(`--[^\n]*`)

// kpiBannedInSQL scans a migration: its statements and not its comments.
func kpiBannedInSQL(src string) []string { return kpiBannedIn(kpiSQLComment.ReplaceAllString(src, "")) }

// kpiBannedInGo scans the identifiers and the string literals of a Go file (its comments may say what the code must never do).
func kpiBannedInGo(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			for _, w := range kpiBannedIn(x.Name) {
				found = append(found, fset.Position(x.Pos()).String()+": "+w)
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				s, _ := strconv.Unquote(x.Value)
				for _, w := range kpiBannedIn(s) {
					found = append(found, fset.Position(x.Pos()).String()+": "+w)
				}
			}
		}
		return true
	})
	return found, nil
}

// kpiBannedInSpec scans the NAMES of an OpenAPI document (every key, which is every path, parameter, schema, property and
// operation) and the ids of its operations, not its prose: the descriptions say that nobody is ranked.
func kpiBannedInSpec(src []byte) ([]string, error) {
	var doc any
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	found := kpiSpecNames(doc)
	sort.Strings(found)
	return found, nil
}

// kpiSpecNames returns the banned words of the keys of a decoded document, and of the string values of the keys that name
// something (`operationId`, `name`, `$ref`) and of the strings of its lists (`enum` entries, `required` names).
func kpiSpecNames(v any) []string {
	var found []string
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			found = append(found, kpiHits(k, k)...)
			if s, ok := c.(string); ok && (k == "operationId" || k == "name" || k == "$ref") {
				found = append(found, kpiHits(k+"="+s, s)...)
			}
			found = append(found, kpiSpecNames(c)...)
		}
	case []any:
		for _, c := range x {
			if s, ok := c.(string); ok {
				found = append(found, kpiHits(s, s)...)
			}
			found = append(found, kpiSpecNames(c)...)
		}
	}
	return found
}

// kpiHits names where each banned word of text was found.
func kpiHits(where, text string) []string {
	var out []string
	for _, w := range kpiBannedIn(text) {
		out = append(out, where+": "+w)
	}
	return out
}

// kpiGoFiles are the non-test Go files the KPIs are made of.
func kpiGoFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, dir := range []string{
		filepath.Join("..", "domain", "kpi"), filepath.Join("..", "adapters", "outbound", "analyticsstore"), filepath.Join("..", "adapters", "outbound", "memory"),
		filepath.Join("..", "..", "cmd", "scheduling-projector"), filepath.Join("..", "..", "cmd", "scheduling-reports"),
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			n := e.Name()
			if strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") && (!strings.Contains(dir, "memory") || strings.HasPrefix(n, "kpi")) {
				files = append(files, filepath.Join(dir, n))
			}
		}
	}
	for _, g := range []string{"kpi*.go", "reports*.go", "consumer_rebalance.go"} {
		for _, base := range []string{filepath.Join("..", "adapters", "inbound", "kafka"), filepath.Join("..", "adapters", "inbound", "http"), filepath.Join("..", "application", "usecases"),
			filepath.Join("..", "application", "ports"), filepath.Join("..", "application", "repository"), filepath.Join("..", "adapters", "outbound", "telemetry")} {
			m, _ := filepath.Glob(filepath.Join(base, g))
			for _, f := range m {
				if !strings.HasSuffix(f, "_test.go") {
					files = append(files, f)
				}
			}
		}
	}
	return files
}

func TestNoKPIFileNamesAPersonsPerformanceScoreRankRatingOrProductivity(t *testing.T) {
	files := kpiGoFiles(t)
	if len(files) < 20 {
		t.Fatalf("the sensor looked at %d Go files of the KPIs: it is not looking where they are", len(files))
	}
	for _, f := range files {
		found, err := kpiBannedInGo(f, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range found {
			t.Errorf("%s: a KPI names %q; no measure of a person is a KPI (ADR 0021, decision 6a)", hit, "performance, score, rank, rating or productivity")
		}
	}
	migrations, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "analytics", "*.sql"))
	if len(migrations) < 2 {
		t.Fatalf("the analytical migrations are %v: the sensor is not looking where they are", migrations)
	}
	for _, f := range migrations {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range kpiBannedInSQL(string(raw)) {
			t.Errorf("%s names %q", f, w)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "apis", "openapi-reports.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	found, err := kpiBannedInSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("apis/openapi-reports.yaml names %s", f)
	}
}

// The associate is in no table, parameter or field of the reports: the one place an associate is named in the analytical
// schema is the one-way reference of an assignment.
var kpiAssociateWord = regexp.MustCompile(`(?i)associate|employee|worker|person|badge`)

func TestNoMigrationOrSpecOfTheKPIsNamesAnAssociateButTheReference(t *testing.T) {
	migrations, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "analytics", "*.up.sql"))
	if len(migrations) == 0 {
		t.Fatal("no analytical migration found")
	}
	for _, f := range migrations {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range kpiAssociateInSQL(string(raw)) {
			t.Errorf("%s names %q: only associate_ref is allowed", f, hit)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "apis", "openapi-reports.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		if m, ok := v.(map[string]any); ok {
			for k, c := range m {
				if kpiAssociateWord.MatchString(k) {
					t.Errorf("apis/openapi-reports.yaml: %s.%s names a person", path, k)
				}
				walk(path+"."+k, c)
			}
		}
	}
	walk("", doc)
}

// kpiAssociateInSQL returns the names of a statement that name an associate, other than the one-way reference.
func kpiAssociateInSQL(src string) []string {
	var out []string
	for _, tok := range regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`).FindAllString(kpiSQLComment.ReplaceAllString(src, ""), -1) {
		if kpiAssociateWord.MatchString(tok) && tok != "associate_ref" {
			out = append(out, tok)
		}
	}
	return out
}
