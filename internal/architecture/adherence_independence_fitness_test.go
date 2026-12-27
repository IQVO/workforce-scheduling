package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const adherenceImport = modulePath + "/internal/domain/adherence"

// adherenceUses returns the file:line of every way the source of one file reaches the adherence: an import of the adherence
// domain package, a selector of the ports or the repository package that names the adherence or the attendance copy
// (ports.AdherenceReader, repository.AdherenceEntry, ports.AttendanceCopy ...), and a call on the projector of the use cases
// (a field called Adherence) other than ForSchedule, the one way a decision of the schedule moves it: a write, never a read.
func adherenceUses(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, "\"") == adherenceImport {
			found = append(found, fset.Position(imp.Pos()).String()+": imports the adherence domain")
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && (pkg.Name == "ports" || pkg.Name == "repository") && namesAdherence(sel.Sel.Name) {
			found = append(found, fset.Position(sel.Pos()).String()+": reads "+pkg.Name+"."+sel.Sel.Name)
		}
		if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Adherence" && sel.Sel.Name != "ForSchedule" {
			found = append(found, fset.Position(sel.Pos()).String()+": calls Adherence."+sel.Sel.Name)
		}
		return true
	})
	return found, nil
}

func namesAdherence(name string) bool {
	return strings.HasPrefix(name, "Adherence") || strings.HasPrefix(name, "Attendance") || strings.HasPrefix(name, "UnmatchedAttendance")
}

// TestAdherenceIsNeverAnInputOfTheSchedule keeps the rule of ADR 0016: adherence is a report and an alert for the
// planner, never an input of the work rules, the schedule aggregate, the calendar, the profiles, the coverage or the use
// cases that decide anything. A non-test file of those packages (every file of the use cases except the adherence_* ones)
// that imports the adherence domain package or reads its ports fails here.
func TestAdherenceIsNeverAnInputOfTheSchedule(t *testing.T) {
	checked := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || !guardedFromAdherence(path) {
			return err
		}
		checked++
		found, err := adherenceUses(path, nil)
		if err != nil {
			return err
		}
		for _, at := range found {
			t.Errorf("%s: adherence is a report, never an input of a decision (ADR 0016)", at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 40 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the decisions are", checked)
	}
}

func TestTheAdherenceSensorFindsEveryWayIn(t *testing.T) {
	cases := map[string]struct {
		src  string
		want int
	}{
		"the import":               {"package x\nimport (\n\t\"fmt\"\n\t\"" + adherenceImport + "\"\n)\nvar _ = fmt.Sprint\nvar _ = adherence.Late\n", 1},
		"a port":                   {"package x\nimport \"" + modulePath + "/internal/application/ports\"\nvar _ ports.AdherenceReader\n", 1},
		"the store":                {"package x\nvar _ ports.AdherenceStore\n", 1},
		"the copy":                 {"package x\nvar _ ports.AttendanceCopy\n", 1},
		"a repository type":        {"package x\nvar _ repository.AdherenceEntry\n", 1},
		"the unmatched read":       {"package x\nvar _ repository.UnmatchedAttendance\n", 1},
		"a read of the projector":  {"package x\nfunc f(d D) { d.Adherence.ForAssociate() }\n", 1},
		"a write of the projector": {"package x\nfunc f(d D) { d.Adherence.ForSchedule() }\n", 0},
		"another port":             {"package x\nvar _ ports.CoverageReader\nvar _ repository.CoverageEntry\n", 0},
		"another import":           {"package x\nimport \"" + modulePath + "/internal/domain/coverage\"\nvar _ = coverage.Key{}\n", 0},
	}
	for name, c := range cases {
		if found, err := adherenceUses("x.go", c.src); err != nil || len(found) != c.want {
			t.Errorf("%s: found %v, %v; want %d", name, found, err, c.want)
		}
	}
}

// guardedFromAdherence names the files that decide a roster, a rule, a shift, a profile or a coverage: the packages of the
// domain that are not the adherence and every use case file except the adherence ones (adherence_*.go, which project and
// read it). Which file a decision lives in is not a way out: a new file is guarded by default.
func guardedFromAdherence(path string) bool {
	rel := filepath.ToSlash(path)
	// The proposal package decides who is put on a shift, so the adherence is never an input of it either (ADR 0020).
	for _, dir := range []string{"../domain/schedule/", "../domain/rules/", "../domain/calendar/", "../domain/profile/", "../domain/coverage/", "../domain/proposal/"} {
		if strings.HasPrefix(rel, dir) {
			return true
		}
	}
	return strings.HasPrefix(rel, "../application/usecases/") && !strings.HasPrefix(filepath.Base(rel), "adherence_")
}
