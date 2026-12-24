package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const adherenceImport = modulePath + "/internal/domain/adherence"

// importsOfAdherence returns the file:line of an import of the adherence domain package in the source of one file.
func importsOfAdherence(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, "\"") == adherenceImport {
			found = append(found, fset.Position(imp.Pos()).String())
		}
	}
	return found, nil
}

// TestAdherenceIsNeverAnInputOfTheSchedule keeps the rule of ADR 0016: adherence is a report and an alert for the
// planner, never an input of the work rules, the schedule aggregate, the calendar, the profiles or the use cases that
// decide an assignment. A non-test file of those packages that imports the adherence domain package fails here.
func TestAdherenceIsNeverAnInputOfTheSchedule(t *testing.T) {
	checked := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || !guardedFromAdherence(path) {
			return err
		}
		checked++
		found, err := importsOfAdherence(path, nil)
		if err != nil {
			return err
		}
		for _, at := range found {
			t.Errorf("%s imports the adherence domain: adherence is a report, never an input of a scheduling decision (ADR 0016)", at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 30 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the schedule is", checked)
	}
}

func TestTheAdherenceSensorFindsTheImport(t *testing.T) {
	bad := "package x\nimport (\n\t\"fmt\"\n\t\"" + adherenceImport + "\"\n)\nvar _ = fmt.Sprint\nvar _ = adherence.Late\n"
	if found, err := importsOfAdherence("bad.go", bad); err != nil || len(found) != 1 {
		t.Fatalf("found %v, %v in a file that imports the adherence domain", found, err)
	}
	good := "package x\nimport \"" + modulePath + "/internal/domain/coverage\"\nvar _ = coverage.Key{}\n"
	if found, err := importsOfAdherence("good.go", good); err != nil || len(found) != 0 {
		t.Fatalf("found %v, %v in a file that does not", found, err)
	}
}

// guardedFromAdherence names the files that decide a roster, a rule, a shift or a profile: the packages of the
// domain and the use cases of the schedule, the rules, the calendar and the profiles.
func guardedFromAdherence(path string) bool {
	rel := filepath.ToSlash(path)
	for _, dir := range []string{"../domain/schedule/", "../domain/rules/", "../domain/calendar/", "../domain/profile/", "../domain/coverage/"} {
		if strings.HasPrefix(rel, dir) {
			return true
		}
	}
	if !strings.HasPrefix(rel, "../application/usecases/") {
		return false
	}
	base := filepath.Base(rel)
	for _, prefix := range []string{"schedules", "rules", "site_maximum", "shifts", "patterns", "profiles"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}
