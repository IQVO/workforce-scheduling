package usecases_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// countingProfiles counts the reads of profiles the schedule use cases make, by kind.
type countingProfiles struct {
	ports.ProfileRepo
	gets, manys int
	asked       int
}

func (c *countingProfiles) Get(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	c.gets++
	return c.ProfileRepo.Get(ctx, id)
}

func (c *countingProfiles) GetMany(ctx context.Context, ids []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	c.manys++
	c.asked += len(ids)
	return c.ProfileRepo.GetMany(ctx, ids)
}

// The profiles of a roster are read in one call whatever its size: a publication of N associates asks for N profiles
// once, and an assignment asks for the one profile once. A read per associate would cost a roster of five thousand as
// many round trips inside one transaction.
func TestTheProfilesOfARosterAreReadInOneCall(t *testing.T) {
	var counted *countingProfiles
	e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) {
		counted = &countingProfiles{ProfileRepo: d.Profiles}
		d.Profiles = counted
	})
	e.policy(func(*usecases.SetWorkRulesCmd) {})
	e.open(ref)
	mon := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00")
	for _, who := range []string{"A1", "A2", "A3"} {
		e.person(who, "WH1")
		e.mustAssign(ref, who, mon)
	}
	if counted.gets != 0 || counted.manys != 3 || counted.asked != 3 {
		t.Fatalf("three assignments read %d profiles one by one and made %d batch reads for %d ids, want 0, 3 and 3", counted.gets, counted.manys, counted.asked)
	}
	*counted = countingProfiles{ProfileRepo: counted.ProfileRepo}
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	if counted.gets != 0 || counted.manys != 1 || counted.asked != 3 {
		t.Fatalf("a publication of three associates read %d profiles one by one and made %d batch reads for %d ids, want 0, 1 and 3", counted.gets, counted.manys, counted.asked)
	}
}
