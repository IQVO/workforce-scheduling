package http

import "github.com/claudioed/workforce-scheduling/internal/application/views"

// proposalBody is a proposed roster. schedule names the work schedule the assignments are for and the version it had when the
// proposal was read: the planner applies each assignment of proposed, in order, to that schedule.
type proposalBody struct {
	Site      string           `json:"site"`
	From      string           `json:"from"`
	To        string           `json:"to"`
	Schedule  proposalSchedule `json:"schedule"`
	Proposed  []assignmentBody `json:"proposed"`
	Unfilled  []unfilledBody   `json:"unfilled"`
	Truncated bool             `json:"truncated"`
}

type proposalSchedule struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Status  string `json:"status"`
	Version int64  `json:"version"`
}

// unfilledBody is what is left of a gap and why. rule is present only for ALL_QUALIFIED_BREAK_A_WORK_RULE.
type unfilledBody struct {
	ScheduledShiftID string `json:"scheduled_shift_id"`
	PathID           string `json:"path_id"`
	Missing          int    `json:"missing"`
	Reason           string `json:"reason"`
	Rule             string `json:"rule,omitempty"`
}

func toProposalBody(v views.ProposalView) proposalBody {
	b := proposalBody{
		Site: v.Site, From: v.From, To: v.To, Truncated: v.Truncated,
		Schedule: proposalSchedule{From: v.ScheduleFrom, To: v.ScheduleTo, Status: v.ScheduleStatus, Version: v.ScheduleVersion},
		Proposed: make([]assignmentBody, 0, len(v.Proposed)), Unfilled: make([]unfilledBody, 0, len(v.Unfilled)),
	}
	for _, p := range v.Proposed {
		b.Proposed = append(b.Proposed, assignmentBody{
			AssociateID: p.AssociateId, ScheduledShiftID: p.ScheduledShiftId, IntendedPath: p.IntendedPath,
			ShiftDate: p.ShiftDate, ShiftStart: p.ShiftStart, ShiftEnd: p.ShiftEnd,
		})
	}
	for _, u := range v.Unfilled {
		b.Unfilled = append(b.Unfilled, unfilledBody{ScheduledShiftID: u.ScheduledShiftId, PathID: u.PathId, Missing: u.Missing, Reason: u.Reason, Rule: u.Rule})
	}
	return b
}
