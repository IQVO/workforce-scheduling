package events

import "github.com/claudioed/workforce-scheduling/internal/domain/rules"

// workRulePolicyChangedData is the payload of WorkRulePolicyChanged: the whole policy of the site, the
// five values, and the version the command produced. The first definition and every change are the same
// event; a consumer keeps the highest version per site.
type workRulePolicyChangedData struct {
	Site               string `json:"site"`
	MaxShiftMinutes    int    `json:"max_shift_minutes"`
	MinRestMinutes     int    `json:"min_rest_minutes"`
	MaxWeeklyMinutes   int    `json:"max_weekly_minutes"`
	MaxConsecutiveDays int    `json:"max_consecutive_days"`
	PublishNoticeDays  int    `json:"publish_notice_days"`
	// RegularShiftMinutes is OPTIONAL and additive: the key is absent when the site defines no regular shift, so a message of a
	// site without one is byte for byte what it was before the field existed.
	RegularShiftMinutes int    `json:"regular_shift_minutes,omitempty"`
	Version             int64  `json:"version"`
	OccurredAt          string `json:"occurred_at"`
}

func workRulePolicyChanged(v rules.WorkRulePolicyChanged) workRulePolicyChangedData {
	return workRulePolicyChangedData{
		Site: v.Site.String(), MaxShiftMinutes: v.Rules.MaxShiftMinutes, MinRestMinutes: v.Rules.MinRestMinutes,
		MaxWeeklyMinutes: v.Rules.MaxWeeklyMinutes, MaxConsecutiveDays: v.Rules.MaxConsecutiveDays,
		PublishNoticeDays: v.Rules.PublishNoticeDays, RegularShiftMinutes: v.Rules.RegularShiftMinutes, Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}
