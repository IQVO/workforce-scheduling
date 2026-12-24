package usecases_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// monStart is the scheduled start of the shift "mon" of ready(): Monday 2026-12-28 08:00 UTC, 8 hours long.
var monStart = time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)

func (e *senv) projector() *usecases.AdherenceProjector {
	return usecases.NewAdherenceProjector(e.store.Adherence(), e.store, e.cfg)
}

func (e *senv) attender() *usecases.RecordAttendance {
	s := e.store
	return &usecases.RecordAttendance{Attendance: s.AttendanceCopy(), Consumed: s.ConsumedEvents(), Adherence: e.projector(), UoW: s, Clock: e.clock}
}

func (e *senv) sweeper() *usecases.SweepAdherence {
	s := e.store
	return &usecases.SweepAdherence{Store: s.Adherence(), Events: s, UoW: s, Clock: e.clock, Config: e.cfg}
}

// readyPublished is ready() with A1 on "mon" and A2 on "tue", both published, and the clock at the start of "mon".
func readyPublished(t *testing.T) (*senv, map[string]string) {
	return readyPublishedWith(t, floorConfig())
}

// readyPublishedWith is readyPublished with the configuration of the adherence chosen.
func readyPublishedWith(t *testing.T, cfg adherence.Config) (*senv, map[string]string) {
	t.Helper()
	e, sh := readyWith(t, cfg)
	e.mustAssign(ref, "A1", sh["mon"])
	e.mustAssign(ref, "A2", sh["tue"])
	_, err := e.publish(ref)
	must(t, err)
	e.clock.Set(monStart.Add(-time.Hour))
	return e, sh
}

func fact(id string, kind adherence.Kind, who, site string, at time.Time) adherence.Record {
	return adherence.Record{ID: id, Associate: shared.AssociateId(who), Site: shared.SiteCode(site), Kind: kind, At: at}
}

func (e *senv) attend(r adherence.Record) string {
	e.t.Helper()
	out, err := e.attender().Execute(context.Background(), r)
	must(e.t, err)
	return out
}

func (e *senv) row(shift, who string) adherence.Row {
	e.t.Helper()
	got, err := e.store.AdherenceReader().Get(context.Background(), adherence.Key{Shift: shared.ScheduledShiftId(shift), Associate: shared.AssociateId(who)})
	must(e.t, err)
	return got.Row
}

func (e *senv) missed() []adherence.ScheduleAdherenceMissed {
	var out []adherence.ScheduleAdherenceMissed
	for _, ev := range e.store.Appended() {
		if m, ok := ev.(adherence.ScheduleAdherenceMissed); ok {
			out = append(out, m)
		}
	}
	return out
}
