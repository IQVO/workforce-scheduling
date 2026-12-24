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

// clockCalls are the functions of package time that read the clock or wait on it. A domain package takes the instant
// as an argument (every command of an aggregate receives `now`), so that what it decides is a function of its inputs and
// a test, and the use case that reads the clock once, are in charge of time.
var clockCalls = map[string]bool{"Now": true, "Since": true, "Until": true, "Sleep": true, "After": true, "Tick": true, "NewTimer": true, "NewTicker": true, "AfterFunc": true}

// clockCallsIn returns the calls to the clock functions of package time in the source of one file, as file:line.
func clockCallsIn(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && clockCalls[sel.Sel.Name] {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" {
				found = append(found, fset.Position(call.Pos()).String())
			}
		}
		return true
	})
	return found, nil
}

// TestNoDomainPackageReadsTheClock fails when a non-test file under internal/domain calls time.Now or another function
// that reads or waits on the clock.
func TestNoDomainPackageReadsTheClock(t *testing.T) {
	root := filepath.Join("..", "domain")
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		found, err := clockCallsIn(path, nil)
		if err != nil {
			return err
		}
		for _, at := range found {
			t.Errorf("%s reads the clock: a domain package takes the instant as an argument", at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Fatalf("the sensor looked at %d domain files: it is not looking where the domain is", checked)
	}
}

// The sensor finds the clock reads it exists for, and leaves the use of the package's types and constants alone.
func TestTheClockSensorFindsWhatItLooksFor(t *testing.T) {
	bad := "package x\nimport \"time\"\nfunc f() time.Time { return time.Now() }\nfunc g(t time.Time) time.Duration { return time.Since(t) }\n"
	if found, err := clockCallsIn("bad.go", bad); err != nil || len(found) != 2 {
		t.Fatalf("found %v, %v in a file that reads the clock twice", found, err)
	}
	good := "package x\nimport \"time\"\nfunc f(now time.Time) time.Time { return now.Add(24 * time.Hour).Truncate(time.Minute) }\nfunc g() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }\n"
	if found, err := clockCallsIn("good.go", good); err != nil || len(found) != 0 {
		t.Fatalf("found %v, %v in a file that only does arithmetic on an instant it was given", found, err)
	}
}
