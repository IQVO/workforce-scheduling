package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// AttendanceConsumer names the claims of the attendance consumer in the table of consumed event ids.
const AttendanceConsumer = "attendance"

// RecordAttendance applies one AssociateShiftStarted or AssociateShiftEnded of workforce-management: the claim on
// the CloudEvents id, the copy of the fact and the recompute of the adherence rows it can move, with the events
// they raise, all in ONE unit of work. A failure rolls every one of them back, so the redelivered message is applied
// again, and a committed claim makes every redelivery a no-op.
type RecordAttendance struct {
	Attendance ports.AttendanceCopy
	Consumed   ports.ConsumedEvents
	Adherence  *AdherenceProjector
	UoW        ports.UnitOfWork
	Clock      ports.Clock
}

// Execute validates the fact, claims its id and stores it. A fact that breaks the contract (or lies in the future
// beyond the allowed skew) returns an error wrapping adherence.ErrInvalidAttendance before anything is claimed. The
// outcome is OutcomeDuplicate for an id already processed, OutcomeUnmatched for a fact without a site (kept and
// counted, it feeds no row) and OutcomeApplied otherwise.
func (uc *RecordAttendance) Execute(ctx context.Context, r adherence.Record) (outcome string, err error) {
	now := uc.Clock.Now()
	r = r.Normalised()
	if err := r.Validate(now); err != nil {
		return "", err
	}
	err = uc.UoW.Do(ctx, func(ctx context.Context) error {
		outcome, err = uc.apply(ctx, r, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

func (uc *RecordAttendance) apply(ctx context.Context, r adherence.Record, now time.Time) (string, error) {
	isNew, err := uc.Consumed.Claim(ctx, AttendanceConsumer, r.ID)
	if err != nil {
		return "", err
	}
	if !isNew {
		return OutcomeDuplicate, nil
	}
	if err := uc.Attendance.Record(ctx, r, now); err != nil {
		return "", err
	}
	if !r.Matched() {
		return OutcomeUnmatched, nil
	}
	if err := uc.Adherence.ForAssociate(ctx, r.Site, r.Associate, r.At, now); err != nil {
		return "", err
	}
	return OutcomeApplied, nil
}

// IsPermanentAttendance tells a failure no retry can fix (the fact breaks the contract, or the store refused the
// data itself) from one that is the environment's.
func IsPermanentAttendance(err error) bool {
	return errors.Is(err, adherence.ErrInvalidAttendance) || errors.Is(err, ports.ErrStoreRejected)
}
