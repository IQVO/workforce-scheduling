package rules_test

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
)

// t0 is the instant of the first command of a test.
var t0 = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

// standard is a policy that is valid and well inside every bound.
func standard() rules.Rules {
	return rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}
}

func defined(t tb) *rules.WorkRulePolicy {
	t.Helper()
	p, err := rules.Define("WH1", standard(), t0)
	if err != nil {
		t.Fatalf("Define: %v", err)
	}
	return p
}

// tb is the part of testing.TB that both *testing.T and *rapid.T provide.
type tb interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}
