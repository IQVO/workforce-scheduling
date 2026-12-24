//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// racer is the roster use cases over real Postgres with the helpers the concurrency tests share: profiles, one-off
// shifts and the commands, each returning its error to the goroutine that ran it.
type racer struct {
	*rosterWired
	n int
}

func newRacer(t *testing.T) *racer {
	w := newRosterWired(t, nil)
	w.define(t, "DAY", lisbonDays())
	return &racer{rosterWired: w}
}

func (w *racer) profile(t *testing.T, id string) {
	t.Helper()
	cmd := usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}}
	if _, err := w.profiles.RegisterProfile(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
}

func (w *racer) shift(t *testing.T, date, start, end string) string {
	t.Helper()
	w.n++
	v, err := w.svc.DeclareShift(context.Background(), usecases.DeclareShiftCmd{Site: "WH1", Code: fmt.Sprintf("X%d", w.n), Date: date, Window: usecases.WindowInput{Start: start, End: end}})
	if err != nil {
		t.Fatal(err)
	}
	return v.Id
}

func refOf(from, to string) usecases.ScheduleRef {
	return usecases.ScheduleRef{Site: "WH1", From: from, To: to}
}

func (w *racer) open(t *testing.T, r usecases.ScheduleRef) {
	t.Helper()
	if _, err := w.schedules.OpenSchedule(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func (w *racer) assign(r usecases.ScheduleRef, who, shift string) error {
	_, err := w.schedules.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: r, AssociateId: who, ScheduledShiftId: shift})
	return err
}

func (w *racer) unassign(r usecases.ScheduleRef, who, shift string) error {
	_, err := w.schedules.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: r, AssociateId: who, ScheduledShiftId: shift})
	return err
}

// fanOut runs f on n goroutines released together by one channel, and returns when all have ended.
func fanOut(n int, f func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f(i)
		}()
	}
	close(start)
	wg.Wait()
}
