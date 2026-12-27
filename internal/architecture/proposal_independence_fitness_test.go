package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
	"gopkg.in/yaml.v3"
)

// ADR 0020 keeps the schedule proposal a read-only computation over the roster's own rules. The generator is pure (it imports the
// schedule and the shared kernel and nothing else of this service, reads no clock and draws no random number), no other domain
// package knows it, nothing it reads or says is a wage, a cost, a score or what a person did (ADR 0001, invariant 4), and nothing
// of its adapter or its use case writes, locks or raises an event.

const proposalDomain = "internal/domain/proposal"

// The domain packages that do not know the proposal: no one of them imports it.
func TestNoDomainPackageImportsTheProposal(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	for _, pkg := range []string{"schedule", "coverage", "adherence", "rules", "profile", "calendar", "timeoff", "shared"} {
		rule := &configuration.DependenciesRule{
			Package:            "**.internal.domain." + pkg,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.domain.proposal"}},
		}
		assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
	}
}

// The generator imports the roster's aggregate, which it asks, and the shared kernel: no adapter, no use case, and no other
// aggregate (the adherence least of all: it is a report, never an input).
func TestTheProposalImportsOnlyTheRosterAndTheSharedKernel(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	rule := &configuration.DependenciesRule{
		Package: "**.internal.domain.proposal",
		ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{
			"**.internal.domain.adherence", "**.internal.domain.coverage", "**.internal.domain.calendar", "**.internal.domain.profile",
			"**.internal.domain.rules", "**.internal.domain.timeoff", "**.internal.application.**", "**.internal.adapters.**", "**.internal.composition",
		}},
	}
	assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}

// nondeterminism returns what a source file of the proposal does that makes its answer depend on more than its input: it imports a
// source of randomness, the clock's package functions are covered by TestNoDomainPackageReadsTheClock, and it names the
// environment, the network or the file system.
func nondeterminism(name string, src any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, imp := range file.Imports {
		switch path := strings.Trim(imp.Path.Value, `"`); {
		case path == "math/rand", path == "math/rand/v2", path == "crypto/rand", path == "os", path == "net", strings.HasPrefix(path, "net/"), path == "io/ioutil", path == "runtime":
			found = append(found, name+": imports "+path)
		}
	}
	return found, nil
}

func TestTheProposalDrawsNoRandomNumberAndTouchesNoEnvironment(t *testing.T) {
	checked := 0
	err := filepath.WalkDir(filepath.Join("..", "domain", "proposal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		found, err := nondeterminism(path, nil)
		for _, f := range found {
			t.Errorf("%s: the same input must give the same output byte for byte (ADR 0020)", f)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 4 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the proposal is", checked)
	}
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"math/rand":     {"package x\nimport \"math/rand\"\nvar _ = rand.Int\n", 1},
		"the v2 one":    {"package x\nimport \"math/rand/v2\"\nvar _ = rand.Int\n", 1},
		"the file":      {"package x\nimport \"os\"\nvar _ = os.Getenv\n", 1},
		"the network":   {"package x\nimport \"net/http\"\nvar _ http.Handler\n", 1},
		"slices, time":  {"package x\nimport (\n\t\"slices\"\n\t\"time\"\n)\nvar _ = slices.Sort[[]int]\nvar _ time.Time\n", 0},
		"another local": {"package x\nimport \"github.com/claudioed/workforce-scheduling/internal/domain/schedule\"\nvar _ schedule.Status\n", 0},
	} {
		if got, err := nondeterminism("x.go", c.src); err != nil || len(got) != c.want {
			t.Errorf("%s: found %v, %v; want %d", name, got, err, c.want)
		}
	}
}

// TestTheUseCaseOfTheProposalReadsTheClockOnlyThroughThePort: the instant the use case hands the generator comes from the
// injected clock, never from package time.
func TestTheUseCaseOfTheProposalReadsTheClockOnlyThroughThePort(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "application", "usecases", "proposals.go"))
	if err != nil {
		t.Fatal(err)
	}
	if found, err := clockCallsIn("proposals.go", src); err != nil || len(found) != 0 {
		t.Fatalf("the use case of the proposal reads the clock: %v %v", found, err)
	}
	if !strings.Contains(string(src), "s.d.Clock.Now()") {
		t.Fatal("the use case no longer takes its instant from the Clock port")
	}
}

// mutations lists what a read-only computation never does: it writes no row, takes no lock, raises no event and joins no unit of
// work. It is looked for in the text of the use case and in the SQL of the adapter.
var proposalWrites = []string{"UoW", "Events", "GetForUpdate", "LockAssociates", "LockForPublication", "LockForApproval", ".Save(", ".Append(", "Outbox", "PullEvents"}

func TestTheProposalUseCaseStoresNothingAndRaisesNothing(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "application", "usecases", "proposals.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, found := range proposalWritesIn(string(src)) {
		t.Errorf("proposals.go %s: a proposal stores nothing, raises no event and takes no lock (ADR 0020)", found)
	}
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"a unit of work": {"type D struct{ UoW ports.UnitOfWork }", 1},
		"an event sink":  {"type D struct{ Events ports.EventSink }", 1},
		"a lock":         {"s.d.Roster.LockAssociates(ctx, ids)", 1},
		"a save":         {"s.d.Schedules.Save(ctx, sc, 1)", 1},
		"a plain read":   {"s.d.Schedules.Get(ctx, key)", 0},
		"a comment says": {"// it stores nothing and raises no event\nvar x = 1", 0},
	} {
		if got := proposalWritesIn(c.src); len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
}

func proposalWritesIn(src string) []string {
	var found []string
	for _, w := range proposalWrites {
		if strings.Contains(sqlComment2.ReplaceAllString(src, ""), w) {
			found = append(found, "names "+w)
		}
	}
	return found
}

var (
	sqlComment2 = regexp.MustCompile(`(?m)--.*$|(?m)//.*$`)
	sqlWrite    = regexp.MustCompile(`(?i)\b(insert|update|delete|truncate|lock|for\s+update|for\s+share|for\s+no\s+key\s+update|pg_advisory\w*)\b`)
)

// The SQL of the proposal's adapter reads: no statement writes or locks, and no `Exec` runs one.
func TestTheSQLOfTheProposalOnlyReads(t *testing.T) {
	read := 0
	for _, name := range []string{"proposals_read.go", "snapshot.go"} {
		src, err := os.ReadFile(filepath.Join("..", "adapters", "outbound", "postgres", name))
		if err != nil {
			t.Fatal(err)
		}
		read++
		text := sqlComment2.ReplaceAllString(string(src), "")
		for _, m := range sqlWrite.FindAllString(text, -1) {
			t.Errorf("%s: %q: the read of a proposal holds no lock and writes nothing (ADR 0020)", name, m)
		}
		if strings.Contains(text, ".Exec(") {
			t.Errorf("%s: Exec: the reads of a proposal are queries", name)
		}
	}
	if read < 2 {
		t.Fatal("the sensor looked at no SQL")
	}
	for name, c := range map[string]struct {
		text string
		want int
	}{
		"a select":      {"SELECT a FROM t WHERE b = $1 ORDER BY a LIMIT $2", 0},
		"an insert":     {"INSERT INTO t VALUES (1)", 1},
		"a lock":        {"SELECT a FROM t FOR UPDATE", 1},
		"an advisory":   {"SELECT pg_advisory_xact_lock(1)", 1},
		"a word inside": {"SELECT updated_at, deleted FROM t", 0},
	} {
		if got := sqlWrite.FindAllString(c.text, -1); len(got) != c.want {
			t.Errorf("%s: %v, want %d", name, got, c.want)
		}
	}
}

// proposalBanned names a word no field, statement, identifier or property of the proposal may hold: the roster is proposed on
// the coverage and the rules, never on what an associate earns, costs or has done.
var proposalBanned = []string{"wage", "wages", "salary", "pay", "payroll", "cost", "costs", "rate", "score", "scores", "performance", "adherence", "attendance", "productivity", "rank", "ranking", "rating", "bonus", "hourly"}

var wordsOf = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+`)

// proposalBannedIn returns the banned words that a name or a text holds as whole words: a camel case or snake case name is cut into
// its words, so `PerformanceScore` and `performance_score` hold two and `separate` and `operate` none.
func proposalBannedIn(where, text string) []string {
	var found []string
	words := map[string]bool{}
	for _, w := range wordsOf.FindAllString(text, -1) {
		words[strings.ToLower(w)] = true
	}
	for _, b := range proposalBanned {
		if words[b] {
			found = append(found, where+" names "+b)
		}
	}
	return found
}

// proposalNames returns the banned words among the identifiers, the field tags and the string literals of a Go file (its comments
// are the place the rule is explained and are left alone).
func proposalNames(name string, src any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			found = append(found, proposalBannedIn(name+" identifier "+x.Name, x.Name)...)
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				found = append(found, proposalBannedIn(name+" string", sqlComment2.ReplaceAllString(x.Value, ""))...)
			}
		}
		return true
	})
	return found, nil
}

// proposalFiles are the non-test Go files of the proposal in every layer.
func proposalFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, glob := range []string{
		filepath.Join("..", "domain", "proposal", "*.go"),
		filepath.Join("..", "application", "usecases", "proposals*.go"),
		filepath.Join("..", "application", "views", "proposals.go"),
		filepath.Join("..", "application", "repository", "proposals.go"),
		filepath.Join("..", "application", "ports", "proposals.go"),
		filepath.Join("..", "adapters", "inbound", "http", "proposals*.go"),
		filepath.Join("..", "adapters", "outbound", "postgres", "proposals*.go"),
		filepath.Join("..", "adapters", "outbound", "postgres", "snapshot.go"),
		filepath.Join("..", "adapters", "outbound", "memory", "proposals.go"),
	} {
		paths, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			if !strings.HasSuffix(p, "_test.go") {
				out = append(out, p)
			}
		}
	}
	return out
}

// No wage, cost, score, performance or adherence is named anywhere in the Go of the proposal, in its SQL, in its specs or in a
// migration: the ordering uses the minutes already in the window, the shifts already on the day and the associate id, and
// the document of the contract says so.
func TestNoWageCostScorePerformanceOrAdherenceIsAnInputOfAProposal(t *testing.T) {
	files := proposalFiles(t)
	if len(files) < 14 {
		t.Fatalf("the sensor looked at %d Go files: it is not looking where the proposal is", len(files))
	}
	for _, path := range files {
		found, err := proposalNames(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			t.Errorf("%s (ADR 0020, ADR 0001 invariant 4: no performance score, adherence, wage or cost is an input)", f)
		}
	}
	migrations, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*proposal*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations { // the proposal stores nothing: a migration for it would be a table of something
		t.Errorf("%s: a proposal is stateless, it has no table (ADR 0020)", m)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "apis", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	props, err := proposalSchemaProperties(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(props) < 15 {
		t.Fatalf("the sensor read %d properties of the proposal schemas: it is not looking where they are", len(props))
	}
	for _, p := range props {
		for _, f := range proposalBannedIn("openapi.yaml property "+p, p) {
			t.Errorf("%s (ADR 0020)", f)
		}
	}
}

// proposalSchemaProperties returns the property names under the schemas of the proposal (ProposeRequest, Proposal, UnfilledGap and
// what they hold) and the names of its parameters, at any depth.
func proposalSchemaProperties(src []byte) ([]string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	comps, _ := doc["components"].(map[string]any)
	schemas, _ := comps["schemas"].(map[string]any)
	var out []string
	for _, name := range []string{"ProposeRequest", "Proposal", "UnfilledGap"} {
		out = append(out, schemaProperties(schemas[name])...)
	}
	slices.Sort(out)
	return out, nil
}

// schemaProperties collects the names under every `properties` of a decoded schema, at any depth.
func schemaProperties(node any) []string {
	var out []string
	switch n := node.(type) {
	case map[string]any:
		for k, v := range n {
			if props, ok := v.(map[string]any); ok && k == "properties" {
				for name := range props {
					out = append(out, name)
				}
			}
			out = append(out, schemaProperties(v)...)
		}
	case []any:
		for _, v := range n {
			out = append(out, schemaProperties(v)...)
		}
	}
	return out
}

func TestTheProposalSensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"a field":              {"package x\ntype T struct{ HourlyWage int }", 2},
		"a score tag":          {"package x\ntype T struct{ A int `json:\"performance_score\"` }", 2},
		"adherence":            {"package x\nvar _ = adherence.Late", 1},
		"a sql column":         {"package x\nconst q = `SELECT cost FROM t`", 1},
		"a word inside a word": {"package x\nvar separate, operate, pathological int", 0},
		"a comment says it":    {"package x\n// no wage, no score\nvar x int", 0},
		"a rank":               {"package x\nfunc rank() {}", 1},
		"attendance":           {"package x\nvar attendanceRecords int", 1},
	} {
		got, err := proposalNames("x.go", c.src)
		if err != nil || len(got) != c.want {
			t.Errorf("%s: found %v, %v; want %d", name, got, err, c.want)
		}
	}
	props, err := proposalSchemaProperties([]byte("components:\n  schemas:\n    Proposal:\n      type: object\n      properties:\n        heads: {type: integer}\n        nested:\n          type: object\n          properties:\n            score: {type: integer}\n    Other:\n      properties:\n        wage: {type: integer}\n"))
	if err != nil || len(props) != 3 {
		t.Fatalf("properties = %v, %v: want the three of Proposal and none of Other", props, err)
	}
}
