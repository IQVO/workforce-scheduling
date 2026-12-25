package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// A failure of the event sink after the save rolls the whole command back: no schedule change survives without its events.
func TestAFailingSinkRollsAScheduleCommandBack(t *testing.T) {
	for name, run := range map[string]func(e *senv, sh map[string]string) error{
		"publish": func(e *senv, sh map[string]string) error { _, err := e.publish(ref); return err },
		"assign to a published schedule": func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A2", sh["tue"], "")
			return err
		},
		"unassign from a published schedule": func(e *senv, sh map[string]string) error {
			_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: sh["mon"]})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			sink := &failingSink{}
			e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) { sink.EventSink = d.Events; d.Events = sink })
			e.person("A1", "WH1")
			e.person("A2", "WH1")
			e.open(ref)
			sh := map[string]string{"mon": e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00"), "tue": e.shift("WH1", "TUE", "2026-12-29", "08:00", "16:00")}
			e.mustAssign(ref, "A1", sh["mon"])
			if name != "publish" {
				if _, err := e.publish(ref); err != nil {
					t.Fatal(err)
				}
			}
			sink.failAt = sink.calls + 1
			before := e.fingerprint()
			if err := run(e, sh); !errors.Is(err, errBoom) {
				t.Fatalf("err = %v, want the sink failure", err)
			}
			if e.fingerprint() != before {
				t.Fatal("the failed command left a change behind")
			}
		})
	}
}

// failingSchedules fails the save and keeps the rest of the repository.
type failingSchedules struct {
	ports.ScheduleRepo
	saveErr error
}

func (f failingSchedules) Save(ctx context.Context, s *schedule.WorkSchedule, v int64) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	return f.ScheduleRepo.Save(ctx, s, v)
}

func TestTheFailuresOfTheStoreAreReturnedAsTheyAre(t *testing.T) {
	for name, err := range map[string]error{"a double booking": schedule.ErrDoubleBooked, "a concurrent update": shared.ErrConcurrentUpdate, "an outage": errBoom} {
		t.Run(name, func(t *testing.T) {
			var fail failingSchedules
			e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) { fail.ScheduleRepo = d.Schedules; d.Schedules = &fail })
			e.person("A1", "WH1")
			e.open(ref)
			sh := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00")
			before := e.fingerprint()
			fail.saveErr = err
			if _, got := e.assign(ref, "A1", sh, ""); !errors.Is(got, err) {
				t.Fatalf("assign: %v", got)
			}
			if _, got := e.publish(ref); !errors.Is(got, err) {
				t.Fatalf("publish: %v", got)
			}
			if _, got := e.svc.OpenSchedule(context.Background(), usecases.ScheduleRef{Site: "WH2", From: "2026-12-21", To: "2026-12-27"}); !errors.Is(got, err) {
				t.Fatalf("open: %v", got)
			}
			if e.fingerprint() != before {
				t.Fatal("a failed save left a change behind")
			}
		})
	}
}

func TestAServiceWithoutAFactReaderIsRefusedAtConstruction(t *testing.T) {
	good := newSchedEnv(t)
	_ = good
	s := good.store
	base := func() usecases.ScheduleDeps {
		return usecases.ScheduleDeps{
			Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: good.avail, UoW: s, Clock: good.clock, Events: s, Coverage: s.Coverage(),
			Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, adherence.DefaultConfig()),
		}
	}
	for name, mutate := range map[string]func(*usecases.ScheduleDeps){
		"no roster": func(d *usecases.ScheduleDeps) { d.Roster = nil }, "no profiles": func(d *usecases.ScheduleDeps) { d.Profiles = nil },
		"no rules": func(d *usecases.ScheduleDeps) { d.Rules = nil }, "no availability": func(d *usecases.ScheduleDeps) { d.Availability = nil },
		// changed because: the roster projects the coverage, so a service without the projector is refused as it is without a fact reader
		"no coverage projector": func(d *usecases.ScheduleDeps) { d.Coverage = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := base()
			mutate(&d)
			defer func() {
				if recover() == nil {
					t.Fatal("NewScheduleService accepted it")
				}
			}()
			usecases.NewScheduleService(d)
		})
	}
	usecases.NewScheduleService(base())
}
