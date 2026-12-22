package profile

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by a WorkProfile.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// QualificationGranted is raised when a qualification is granted and again when its window is
// renewed. It carries the full window and the version the command produced: a consumer keeps the
// highest version. ValidUntil is the zero date when the qualification does not expire.
type QualificationGranted struct {
	AssociateId   shared.AssociateId
	Qualification shared.QualificationName
	ValidFrom     shared.LocalDate
	ValidUntil    shared.LocalDate
	Version       shared.Version
	OccurredAt    time.Time
}

// EventName returns "QualificationGranted".
func (QualificationGranted) EventName() string { return "QualificationGranted" }

// QualificationRevoked is raised when a qualification is taken away.
type QualificationRevoked struct {
	AssociateId   shared.AssociateId
	Qualification shared.QualificationName
	Version       shared.Version
	OccurredAt    time.Time
}

// EventName returns "QualificationRevoked".
func (QualificationRevoked) EventName() string { return "QualificationRevoked" }
