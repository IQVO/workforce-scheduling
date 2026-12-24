package usecases

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

func toScheduleView(sc *schedule.WorkSchedule, cancelled int) views.ScheduleView {
	return summaryView(repository.ScheduleSummary{
		Key: sc.Key(), Status: sc.Status(), Version: int64(sc.Version()), LateChanges: sc.LateChanges(),
		AssignmentCount: len(sc.Entries()), OpenedAt: sc.OpenedAt(), UpdatedAt: sc.UpdatedAt(), PublishedAt: sc.PublishedAt(),
	}, cancelled)
}

func toAssignmentView(e schedule.Entry) views.AssignmentView {
	return views.AssignmentView{
		AssociateId: e.Associate.String(), ScheduledShiftId: e.Shift.String(), IntendedPath: e.IntendedPath.String(),
		ShiftDate: e.Date.String(), ShiftStart: e.Window.Start.UTC().Format(time.RFC3339), ShiftEnd: e.Window.End.UTC().Format(time.RFC3339),
	}
}

func toScheduleDetail(sc *schedule.WorkSchedule, cancelled int) views.ScheduleDetailView {
	entries := sc.Entries()
	out := views.ScheduleDetailView{ScheduleView: toScheduleView(sc, cancelled), Assignments: make([]views.AssignmentView, 0, len(entries))}
	for _, e := range entries {
		out.Assignments = append(out.Assignments, toAssignmentView(e))
	}
	return out
}

// toAssignedView is the answer of an assignment: the assignment as the shift fact gives it and the version of the schedule.
func toAssignedView(a schedule.Assignment, shift schedule.ShiftFact, version int64) views.AssignedView {
	return views.AssignedView{
		AssignmentView: toAssignmentView(schedule.Entry{
			Associate: a.Associate, Shift: a.Shift, IntendedPath: a.IntendedPath, Date: shift.Date, Window: windowOf(shift),
		}),
		ScheduleVersion: version,
	}
}
