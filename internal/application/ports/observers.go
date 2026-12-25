package ports

import "context"

// ScheduleObserver is told how a command on a work schedule ended; err is nil when it succeeded.
type ScheduleObserver interface {
	AssociateAssigned(ctx context.Context, err error)
	SchedulePublished(ctx context.Context, err error)
}
