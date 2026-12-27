package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The overtime of the KPIs is a threshold of a SHIFT. A weekly overtime needs the weekly sum of each associate, which is a
// per-associate series: the rule that no individual measure is an input of the schedule keeps it out of the projection, so nothing of the KPIs may be able to hold one. These
// sensors make it impossible by construction, in three ways: no name pairs a person with a week or an accumulation, no report
// statement reads the reference of an associate, and no statement groups, partitions or orders by it.

var (
	kpiPersonWords = map[string]bool{"associate": true, "associates": true, "employee": true, "employees": true, "person": true, "people": true, "worker": true, "workers": true, "ref": true, "refs": true}
	kpiWeekWords   = map[string]bool{"week": true, "weeks": true, "weekly": true, "accumulated": true, "accumulate": true, "cumulative": true, "running": true, "overtime": true}
)

// kpiPersonWeek reports whether a name or a text pairs a person with a week, an accumulation or the overtime: the shape of a
// per-associate weekly series.
func kpiPersonWeek(s string) bool {
	var person, week bool
	for _, w := range kpiWords(s) {
		person = person || kpiPersonWords[w]
		week = week || kpiWeekWords[w]
	}
	return person && week
}

var kpiPerAssociateSQL = regexp.MustCompile(`(?is)\b(group|partition|order)\s+by\b[^;]*\bassociate_ref\b`)

// kpiPerPersonInGo returns the identifiers and the SQL of a Go file that pair a person with a week, and the statements that
// group, partition or order by the reference of an associate.
func kpiPerPersonInGo(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if kpiPersonWeek(x.Name) {
				found = append(found, fset.Position(x.Pos()).String()+": "+x.Name)
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				s, _ := strconv.Unquote(x.Value)
				if kpiPerAssociateSQL.MatchString(s) {
					found = append(found, fset.Position(x.Pos()).String()+": a statement grouped by an associate")
				}
			}
		}
		return true
	})
	return found, nil
}

// kpiPerPersonInSQL is the same for a migration (its statements, not its comments).
func kpiPerPersonInSQL(src string) []string {
	src = kpiSQLComment.ReplaceAllString(src, "")
	var out []string
	for _, tok := range regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`).FindAllString(src, -1) {
		if kpiPersonWeek(tok) {
			out = append(out, tok)
		}
	}
	if kpiPerAssociateSQL.MatchString(src) {
		out = append(out, "a statement grouped by an associate")
	}
	return out
}

func TestNothingOfTheKPIsCanHoldAWeeklyOrAnAccumulatedFigureOfAnAssociate(t *testing.T) {
	files := kpiGoFiles(t)
	if len(files) < 20 {
		t.Fatalf("the sensor looked at %d Go files of the KPIs: it is not looking where they are", len(files))
	}
	for _, f := range files {
		found, err := kpiPerPersonInGo(f, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range found {
			t.Errorf("%s: %s pairs a person with a week or an accumulation; weekly overtime is a per-associate series and is out of scope (ADR 0023)", f, hit)
		}
	}
	migrations, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "analytics", "*.up.sql"))
	if len(migrations) < 2 {
		t.Fatalf("the analytical migrations are %v", migrations)
	}
	for _, f := range migrations {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range kpiPerPersonInSQL(string(raw)) {
			t.Errorf("%s: %s", f, hit)
		}
	}
}

// The statements of the reports never read the reference of an associate: only the projection writes it, once per assignment, and
// nothing a report returns or joins on is a person.
func TestNoReportStatementReadsAnAssociate(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "adapters", "outbound", "analyticsstore", "reader*.go"))
	files = append(files, kpiMemoryReads(t)...)
	if len(files) < 3 {
		t.Fatalf("the report readers are %v", files)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		code := regexp.MustCompile(`(?m)//[^\n]*`).ReplaceAllString(string(raw), "")
		if m := regexp.MustCompile(`(?i)associate|\bref\b`).FindString(code); m != "" {
			t.Errorf("%s reads %q: a report statement and the twin's reads never touch an associate", f, m)
		}
	}
}

// kpiMemoryReads are the files of the in-memory twin that answer the reports.
func kpiMemoryReads(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "adapters", "outbound", "memory", "kpi_read.go"))
	more, _ := filepath.Glob(filepath.Join("..", "adapters", "outbound", "memory", "kpi_overtime.go"))
	return append(files, more...)
}

func TestTheWeeklyPersonDetectorsBite(t *testing.T) {
	for src, want := range map[string]bool{
		"weeklyMinutesByAssociate": true, "associate_week_minutes": true, "overtimePerEmployee": true, "runningHoursOfWorker": true,
		"AssociateRef": false, "WeekStart": false, "OvertimeOf": false, "overtime_minutes": false, "associate_ref": false,
		"stabilityWeek": false, "weekBound": false, "refOfWeek": true,
	} {
		if got := kpiPersonWeek(src); got != want {
			t.Errorf("kpiPersonWeek(%q) = %v, want %v", src, got, want)
		}
	}
	for src, want := range map[string]int{
		"SELECT sum(minutes) FROM t GROUP BY associate_ref, week":          1,
		"SELECT sum(minutes) OVER (PARTITION BY associate_ref) FROM t":     1,
		"SELECT * FROM t ORDER BY associate_ref":                           1,
		"SELECT sum(minutes) FROM t GROUP BY shift_date":                   0,
		"INSERT INTO t (associate_ref) VALUES ($1) ON CONFLICT DO NOTHING": 0,
		"CREATE TABLE weekly_overtime_by_associate (n int);":               1,
		"-- no weekly overtime per associate\nCREATE TABLE t (n int);":     0,
	} {
		if got := len(kpiPerPersonInSQL(src)); got != want {
			t.Errorf("kpiPerPersonInSQL(%q) = %d, want %d", src, got, want)
		}
	}
	for src, want := range map[string]int{
		"package x\nvar weeklyByAssociate = map[string]int{}":         1,
		"package x\nvar q = `SELECT 1 FROM t GROUP BY associate_ref`": 1,
		"package x\n// weekly per associate is banned\nvar ok = 1":    0,
		"package x\nfunc WeekStart() {}":                              0,
	} {
		got, err := kpiPerPersonInGo("x.go", src)
		if err != nil || len(got) != want {
			t.Errorf("kpiPerPersonInGo(%q) = %v, %v; want %d", src, got, err, want)
		}
	}
}
