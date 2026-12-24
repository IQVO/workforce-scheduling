package schedule

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by a WorkSchedule.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// SchedulePublished is raised once, when a schedule is published, before the AssociateScheduled events of
// the same publication, which carry the same version. It names no assignee: the per-assignment events are
// independent of it.
type SchedulePublished struct {
	Site            shared.SiteCode
	From            shared.LocalDate
	To              shared.LocalDate
	Version         shared.Version
	AssignmentCount int
	OccurredAt      time.Time
	// InitiatedBy is the zero Initiator unless an agent published the schedule through PublishBy.
	InitiatedBy shared.Initiator
}

// EventName returns "SchedulePublished".
func (SchedulePublished) EventName() string { return "SchedulePublished" }

// AssociateScheduled is raised for every assignment of a publication and for every assignment added after it.
// It carries the window of the shift in UTC and the version of the schedule the command produced: a
// consumer keeps the highest version per (schedule, associate, shift). IntendedPath is empty when there
// is none.
type AssociateScheduled struct {
	Site             shared.SiteCode
	From             shared.LocalDate
	To               shared.LocalDate
	AssociateId      shared.AssociateId
	ScheduledShiftId shared.ScheduledShiftId
	IntendedPath     shared.QualificationName
	ShiftStart       time.Time
	ShiftEnd         time.Time
	Late             bool
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "AssociateScheduled".
func (AssociateScheduled) EventName() string { return "AssociateScheduled" }

// AssociateUnscheduled is raised when an assignment of a published schedule is removed; it has the keys of
// AssociateScheduled. An Unscheduled that reaches a consumer before the Scheduled it removes is a tombstone.
type AssociateUnscheduled AssociateScheduled

// EventName returns "AssociateUnscheduled".
func (AssociateUnscheduled) EventName() string { return "AssociateUnscheduled" }

func (s *WorkSchedule) scheduledEvent(e Entry, late bool, at time.Time) AssociateScheduled {
	return AssociateScheduled{
		Site: s.key.Site, From: s.key.From, To: s.key.To, AssociateId: e.Associate, ScheduledShiftId: e.Shift,
		IntendedPath: e.IntendedPath, ShiftStart: e.Window.Start, ShiftEnd: e.Window.End, Late: late,
		Version: s.version, OccurredAt: at,
	}
}
