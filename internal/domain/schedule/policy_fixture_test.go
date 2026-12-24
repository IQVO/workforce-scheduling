package schedule_test

import "github.com/claudioed/workforce-scheduling/internal/domain/rules"

// rulesTight is a policy every rule of which is easy to break: 8 hours of rest, 7 hours a week, 2 days in a row.
var rulesTight = rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 480, MaxWeeklyMinutes: 700, MaxConsecutiveDays: 2, PublishNoticeDays: 0}
