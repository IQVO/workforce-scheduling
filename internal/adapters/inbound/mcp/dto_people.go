package mcp

import "github.com/claudioed/workforce-scheduling/internal/application/views"

type qualificationOut struct {
	Name       string `json:"name"`
	ValidFrom  string `json:"valid_from"`
	ValidUntil string `json:"valid_until,omitempty"`
}

type profileOut struct {
	AssociateID             string             `json:"associate_id"`
	HomeSite                string             `json:"home_site"`
	Employment              string             `json:"employment"`
	ContractedWeeklyMinutes int                `json:"contracted_weekly_minutes"`
	EngagementEndsOn        string             `json:"engagement_ends_on,omitempty"`
	Qualifications          []qualificationOut `json:"qualifications"`
	Version                 int64              `json:"version"`
	RegisteredAt            string             `json:"registered_at"`
	UpdatedAt               string             `json:"updated_at"`
}

func toProfile(v views.WorkProfileView) profileOut {
	quals := make([]qualificationOut, 0, len(v.Qualifications))
	for _, q := range v.Qualifications {
		quals = append(quals, qualificationOut{Name: q.Name, ValidFrom: q.ValidFrom, ValidUntil: q.ValidUntil})
	}
	return profileOut{
		AssociateID: v.AssociateId, HomeSite: v.HomeSite, Employment: v.Employment, ContractedWeeklyMinutes: v.ContractedWeeklyMinutes,
		EngagementEndsOn: v.EngagementEndsOn, Qualifications: quals, Version: v.Version, RegisteredAt: v.RegisteredAt, UpdatedAt: v.UpdatedAt,
	}
}

func profilePage(p views.WorkProfilePage) pageOut[profileOut] {
	items := make([]profileOut, 0, len(p.Items))
	for _, v := range p.Items {
		items = append(items, toProfile(v))
	}
	return pageOut[profileOut]{Items: items, NextCursor: p.NextCursor}
}

type workRulesOut struct {
	Site               string `json:"site"`
	MaxShiftMinutes    int    `json:"max_shift_minutes"`
	MinRestMinutes     int    `json:"min_rest_minutes"`
	MaxWeeklyMinutes   int    `json:"max_weekly_minutes"`
	MaxConsecutiveDays int    `json:"max_consecutive_days"`
	PublishNoticeDays  int    `json:"publish_notice_days"`
	// RegularShiftMinutes is null when the site defines none.
	RegularShiftMinutes *int   `json:"regular_shift_minutes"`
	Version             int64  `json:"version"`
	DefinedAt           string `json:"defined_at"`
	UpdatedAt           string `json:"updated_at"`
}

func toWorkRules(v views.WorkRulesView) workRulesOut {
	return workRulesOut{
		Site: v.Site, MaxShiftMinutes: v.MaxShiftMinutes, MinRestMinutes: v.MinRestMinutes, MaxWeeklyMinutes: v.MaxWeeklyMinutes,
		MaxConsecutiveDays: v.MaxConsecutiveDays, PublishNoticeDays: v.PublishNoticeDays, RegularShiftMinutes: optionalMinutes(v.RegularShiftMinutes),
		Version: v.Version, DefinedAt: v.DefinedAt, UpdatedAt: v.UpdatedAt,
	}
}

// optionalMinutes is a number the site may not define: zero is none, which a tool answers as null.
func optionalMinutes(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func workRulesPage(p views.WorkRulesPage) pageOut[workRulesOut] {
	items := make([]workRulesOut, 0, len(p.Items))
	for _, v := range p.Items {
		items = append(items, toWorkRules(v))
	}
	return pageOut[workRulesOut]{Items: items, NextCursor: p.NextCursor}
}
