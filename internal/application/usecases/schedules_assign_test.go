package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ready is an environment with one open schedule, two associates of WH1, the standard policy and a shift each day.
func ready(t *testing.T) (*senv, map[string]string) { return readyWith(t, floorConfig()) }

// readyWith is ready with the configuration of the adherence chosen.
func readyWith(t *testing.T, cfg adherence.Config) (*senv, map[string]string) {
	t.Helper()
	e := newSchedEnvCfg(t, cfg, func(*usecases.ScheduleDeps) {})
	e.person("A1", "WH1")
	e.person("A2", "WH1")
	e.person("FOREIGN", "WH2")
	e.policy(func(*usecases.SetWorkRulesCmd) {})
	e.open(ref)
	shifts := map[string]string{
		"mon": e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00"), "tue": e.shift("WH1", "TUE", "2026-12-29", "08:00", "16:00"),
		"mon-late": e.shift("WH1", "MONL", "2026-12-28", "15:00", "23:00"), "next-year": e.shift("WH1", "NY", "2027-01-18", "08:00", "16:00"),
		"other-site": e.shift("WH2", "OTH", "2026-12-28", "08:00", "16:00"), "short-rest": e.shift("WH1", "REST", "2026-12-29", "02:00", "08:00"),
	}
	return e, shifts
}

func TestAssignAnswersWithTheAssignmentAndTheVersionItProduced(t *testing.T) {
	e, sh := ready(t)
	e.qualify("A1", "PICK", "2026-01-01", "")
	setupEvents := len(e.store.EventNames())
	v, err := e.assign(ref, "A1", sh["mon"], "PICK")
	must(t, err)
	if v.AssociateId != "A1" || v.ScheduledShiftId != sh["mon"] || v.IntendedPath != "PICK" || v.ShiftDate != "2026-12-28" ||
		v.ShiftStart != "2026-12-28T08:00:00Z" || v.ShiftEnd != "2026-12-28T16:00:00Z" || v.ScheduleVersion != 2 {
		t.Fatalf("view = %+v", v)
	}
	if n := len(e.store.EventNames()); n != setupEvents {
		t.Fatalf("a draft assignment raised %d events", n-setupEvents)
	}
	if got, _ := e.svc.GetSchedule(context.Background(), ref); got.Version != 2 || got.AssignmentCount != 1 || got.Assignments[0].IntendedPath != "PICK" {
		t.Fatalf("stored = %+v", got)
	}
}

func TestAssignRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		run  func(e *senv, sh map[string]string) error
		want error
	}{
		"no such schedule": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(usecases.ScheduleRef{Site: "WH1", From: "2027-03-01", To: "2027-03-07"}, "A1", sh["mon"], "")
			return err
		}, usecases.ErrScheduleNotFound},
		"no such shift": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A1", "01900000-0000-7000-8000-0000000000ff", "")
			return err
		}, ports.ErrNotFound},
		"a shift of another site": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A1", sh["other-site"], "")
			return err
		}, schedule.ErrShiftOutsideSite},
		"a shift outside the period": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A1", sh["next-year"], "")
			return err
		}, schedule.ErrShiftOutsidePeriod},
		"an associate without a profile": {func(e *senv, sh map[string]string) error { _, err := e.assign(ref, "GHOST", sh["mon"], ""); return err }, schedule.ErrNoProfile},
		"an associate of another site": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "FOREIGN", sh["mon"], "")
			return err
		}, schedule.ErrHomeSiteMismatch},
		"a path the associate is not qualified for": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A1", sh["mon"], "PICK")
			return err
		}, schedule.ErrQualificationMissing},
		"an assignment already there": {func(e *senv, sh map[string]string) error {
			e.mustAssign(ref, "A1", sh["mon"])
			_, err := e.assign(ref, "A1", sh["mon"], "")
			return err
		}, schedule.ErrAlreadyAssigned},
		"overlapping shifts of one associate": {func(e *senv, sh map[string]string) error {
			e.mustAssign(ref, "A1", sh["mon"])
			_, err := e.assign(ref, "A1", sh["mon-late"], "")
			return err
		}, schedule.ErrDoubleBooked},
		"less than the rest between shifts": {func(e *senv, sh map[string]string) error {
			e.mustAssign(ref, "A1", sh["mon"])
			_, err := e.assign(ref, "A1", sh["short-rest"], "")
			return err
		}, schedule.ErrRestRule},
		"a cancelled shift": {func(e *senv, sh map[string]string) error {
			_, _ = e.cal.CancelShift(context.Background(), sh["mon"], "SITE_CLOSED")
			_, err := e.assign(ref, "A1", sh["mon"], "")
			return err
		}, schedule.ErrShiftNotSchedulable},
		"a malformed associate": {func(e *senv, sh map[string]string) error { _, err := e.assign(ref, " ", sh["mon"], ""); return err }, shared.ErrInvalidAssociateId},
		"a malformed shift id":  {func(e *senv, sh map[string]string) error { _, err := e.assign(ref, "A1", "nope", ""); return err }, shared.ErrInvalidScheduledShiftId},
		"a malformed path": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(ref, "A1", sh["mon"], "bad\x00name")
			return err
		}, shared.ErrInvalidQualificationName},
		"a malformed schedule": {func(e *senv, sh map[string]string) error {
			_, err := e.assign(usecases.ScheduleRef{Site: "WH1", From: "x", To: "y"}, "A1", sh["mon"], "")
			return err
		}, shared.ErrInvalidLocalDate},
	} {
		t.Run(name, func(t *testing.T) {
			e, sh := ready(t)
			err := tc.run(e, sh)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

// A refused assignment leaves the store as it was: it saves nothing and appends nothing.
func TestARefusedAssignmentChangesNothing(t *testing.T) {
	e, sh := ready(t)
	e.mustAssign(ref, "A1", sh["mon"])
	before := e.fingerprint()
	if _, err := e.assign(ref, "A1", sh["mon-late"], ""); !errors.Is(err, schedule.ErrDoubleBooked) {
		t.Fatalf("err = %v", err)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused assignment changed the store")
	}
}

// Without a policy for the site no rule of the policy applies; every other rule still does.
func TestAssignWithoutAPolicyJudgesOnlyTheRulesThatNeedNone(t *testing.T) {
	e := newSchedEnv(t)
	e.person("A1", "WH1")
	e.open(ref)
	mon, late := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00"), e.shift("WH1", "REST", "2026-12-29", "03:00", "09:00")
	e.mustAssign(ref, "A1", mon)
	if _, err := e.assign(ref, "A1", late, ""); err != nil {
		t.Fatalf("without a policy a short rest is allowed: %v", err)
	}
}

func TestTheAvailabilityPortIsAskedForTheSpanOfTheShiftAndItsAnswerIsEnforced(t *testing.T) {
	e, sh := ready(t)
	e.avail.blocked["A1"] = []schedule.Window{{Start: mustTime(t, "2026-12-28T15:00:00Z"), End: mustTime(t, "2026-12-28T17:00:00Z")}}
	if _, err := e.assign(ref, "A1", sh["mon"], ""); !errors.Is(err, schedule.ErrAssociateUnavailable) {
		t.Fatalf("err = %v, want ErrAssociateUnavailable", err)
	}
	if len(e.avail.calls) != 1 || e.avail.calls[0] != "A1 2026-12-28T08:00:00Z 2026-12-28T16:00:00Z" {
		t.Fatalf("availability calls = %v", e.avail.calls)
	}
	e.avail.blocked["A1"] = nil
	e.mustAssign(ref, "A1", sh["mon"])
}

func TestAnAssignmentReadsTheClockOnceAndTheFailureOfAPortIsReturnedAsIs(t *testing.T) {
	e, sh := ready(t)
	reads := e.clock.reads
	e.mustAssign(ref, "A1", sh["mon"])
	if e.clock.reads != reads+1 {
		t.Fatalf("the clock was read %d times", e.clock.reads-reads)
	}
	e.avail.err = errBoom
	if _, err := e.assign(ref, "A2", sh["tue"], ""); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the availability failure", err)
	}
}
