package proposal

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// how names what a proposal does with each Err* of the roster's package.
type how string

const (
	asReason how = "a reason of an unfilled gap"
	asFull   how = "the schedule is full"
	asShift  how = "the shift cannot be in the schedule"
	// asDefect: Assign can answer it for an input a proposal never builds (a zero instant, an id that is not one): the
	// request fails as unclassified, and a defect is what that is.
	asDefect how = "a defect of the caller, never a reason"
	// elsewhere: no assignment answers it.
	elsewhere how = "answered by another command of the roster, never by Assign"
)

// rosterRefusals is every Err* of the roster's package, and what a proposal does with it. A new one fails
// TestEveryRefusalTheRosterCanGiveIsClassified until somebody decides, here, which it is: a rule added to the roster cannot become
// a 500 of a proposal by being forgotten.
var rosterRefusals = map[string]struct {
	err error
	how how
}{
	"ErrInvalidPeriod":           {schedule.ErrInvalidPeriod, elsewhere},
	"ErrInvalidInstant":          {schedule.ErrInvalidInstant, asDefect},
	"ErrAlreadyPublished":        {schedule.ErrAlreadyPublished, elsewhere},
	"ErrAlreadyAssigned":         {schedule.ErrAlreadyAssigned, asReason},
	"ErrNotAssigned":             {schedule.ErrNotAssigned, elsewhere},
	"ErrTooManyAssignments":      {schedule.ErrTooManyAssignments, asFull},
	"ErrShiftOutsideSite":        {schedule.ErrShiftOutsideSite, asShift},
	"ErrShiftOutsidePeriod":      {schedule.ErrShiftOutsidePeriod, asShift},
	"ErrInvalidSnapshot":         {schedule.ErrInvalidSnapshot, elsewhere},
	"ErrScheduleExists":          {schedule.ErrScheduleExists, elsewhere},
	"ErrScheduleOverlaps":        {schedule.ErrScheduleOverlaps, elsewhere},
	"ErrConcurrentUpdate":        {schedule.ErrConcurrentUpdate, elsewhere},
	"ErrNoProfile":               {schedule.ErrNoProfile, asReason},
	"ErrShiftNotSchedulable":     {schedule.ErrShiftNotSchedulable, asShift},
	"ErrHomeSiteMismatch":        {schedule.ErrHomeSiteMismatch, asReason},
	"ErrQualificationMissing":    {schedule.ErrQualificationMissing, asReason},
	"ErrAssociateUnavailable":    {schedule.ErrAssociateUnavailable, asReason},
	"ErrAssignmentInsideTimeOff": {schedule.ErrAssignmentInsideTimeOff, asReason},
	"ErrDoubleBooked":            {schedule.ErrDoubleBooked, asReason},
	"ErrRestRule":                {schedule.ErrRestRule, asReason},
	"ErrWeeklyMinutes":           {schedule.ErrWeeklyMinutes, asReason},
	"ErrConsecutiveDays":         {schedule.ErrConsecutiveDays, asReason},
	"ErrNotPublishable":          {schedule.ErrNotPublishable, elsewhere},
}

// errNames lists the exported Err* variables declared in the non-test files of a package directory.
func errNames(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files in %s: %v", dir, err)
	}
	var names []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, errVars(file)...)
	}
	slices.Sort(names)
	return names
}

// errVars is the exported Err* variables a file declares.
func errVars(file *ast.File) []string {
	var names []string
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			for _, n := range spec.(*ast.ValueSpec).Names {
				if strings.HasPrefix(n.Name, "Err") && n.IsExported() {
					names = append(names, n.Name)
				}
			}
		}
	}
	return names
}

func TestEveryRefusalTheRosterCanGiveIsClassified(t *testing.T) {
	declared := errNames(t, filepath.Join("..", "schedule"))
	if len(declared) < 20 {
		t.Fatalf("the sensor read %d Err* of the roster's package: it is not looking where they are", len(declared))
	}
	var listed []string
	for name := range rosterRefusals {
		listed = append(listed, name)
	}
	slices.Sort(listed)
	for _, name := range declared {
		if _, ok := rosterRefusals[name]; !ok {
			t.Errorf("schedule.%s is new: say in rosterRefusals what a proposal does with it (a reason in classify, or one of the other kinds)", name)
		}
	}
	for _, name := range listed {
		if !slices.Contains(declared, name) {
			t.Errorf("rosterRefusals names schedule.%s, which no longer exists", name)
		}
	}
	for name, c := range rosterRefusals {
		v, _, _ := judge(c.err)
		want := map[how]verdict{asReason: verdictReason, asFull: verdictFull, asShift: verdictShift, asDefect: verdictUnknown, elsewhere: verdictUnknown}[c.how]
		if v != want {
			t.Errorf("schedule.%s is declared %q and judged %d, want %d", name, c.how, v, want)
		}
		wrapped := errors.Join(errors.New("context"), c.err)
		if got, _, _ := judge(wrapped); got != v {
			t.Errorf("schedule.%s is judged differently when wrapped", name)
		}
	}
}

// The ids of the shared kernel that validate an assignment are defects too: Assign answers them for a zero value, which no
// proposal builds.
func TestTheValidationErrorsOfAnAssignmentAreDefectsNotReasons(t *testing.T) {
	for _, err := range []error{shared.ErrInvalidAssociateId, shared.ErrInvalidScheduledShiftId, shared.ErrInvalidQualificationName} {
		if v, _, _ := judge(err); v != verdictUnknown {
			t.Errorf("%v is judged %d", err, v)
		}
	}
}
