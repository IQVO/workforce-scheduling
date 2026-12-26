package architecture

import (
	"os"
	"regexp"
	"testing"
)

// A process-exit or background-worker log in cmd/ must describe its error, never record it raw.
func TestCommandLogsDescribeTheirErrors(t *testing.T) {
	raw := regexp.MustCompile(`"(?:[^"]*(?:exited with error|emulator stopped|worker stopped|consumer stopped|relay stopped|scheduler stopped|; retrying)[^"]*)"[^\n]*"(?:error|err)", err\b`)
	rawAttempt := regexp.MustCompile(`"attempt", attempt\+1, "error", err\)`)
	// The patterns must still recognise what they forbid.
	if !raw.MatchString(`log.Error("x exited with error", "error", err)`) {
		t.Fatal("pattern matches nothing")
	}
	for _, f := range []string{"../../cmd/api/main.go", "../../cmd/mcp/main.go", "../../cmd/api/wire.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range append(raw.FindAll(src, -1), rawAttempt.FindAll(src, -1)...) {
			t.Errorf("%s logs a raw error: %s", f, m)
		}
	}
}
