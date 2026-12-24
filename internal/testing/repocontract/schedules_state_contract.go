package repocontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Each command reaches the store: an assignment in a draft, its removal, the publication (which also takes the
// window of a shift as the calendar has it now), an amendment inside the notice days and one far from it.
func schedulesChangesPersist(t *testing.T, e Env) {
	ctx := context.Background()
	s1 := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	s2 := seedShift(t, e, 2, "WH1", "S2", "2027-01-13T08:00:00Z", "2027-01-13T16:00:00Z")
	s3 := seedShift(t, e, 3, "WH1", "S3", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	s := openSched(t, "WH1", "2026-12-21", "2027-01-17")
	saveSched(t, e, s)
	check := func(step string, v int64) {
		t.Helper()
		got, err := e.Schedules.Get(ctx, s.Key())
		must(t, err)
		if diff := scheduleDiff(got, s); diff != "" || int64(got.Version()) != v || got.LateChanges() != s.LateChanges() || got.Status() != s.Status() {
			t.Fatalf("%s was not stored as saved (version %d): %s", step, got.Version(), diff)
		}
	}
	save := func(loaded int64) { must(t, e.Schedules.Save(ctx, s, loaded)) }
	assignTo(t, s, "A1", s1, "")
	assignTo(t, s, "A2", s2, "PICK")
	save(1)
	check("two assignments", 3)
	must(t, s.Unassign("A1", s1.Id, schedule.Facts{}, created))
	save(3)
	check("a removal", 4)
	moved := s2
	moved.Window = schedule.Window{Start: s2.Window.Start.Add(time.Hour), End: s2.Window.End.Add(time.Hour)}
	facts := factsOf(s, moved)
	facts.Associates["A2"] = schedule.AssociateFact{HomeSite: "WH1", Qualifications: held(t, "PICK")}
	must(t, s.Publish(facts, created.Add(time.Hour)))
	save(4)
	check("the publication", 5)
	if got, _ := e.Schedules.Get(ctx, s.Key()); !got.Entries()[0].Window.Start.Equal(moved.Window.Start) {
		t.Fatalf("the window of the shift was not refreshed: %v", got.Entries()[0].Window)
	}
	policy := factsOf(s, s3)
	std := rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 6, PublishNoticeDays: 7}
	policy.Rules = &std
	must(t, s.Assign(schedule.Assignment{Associate: "A1", Shift: s3.Id}, withAssociate(policy, "A1"), instant(t, "2026-12-20T12:00:00Z")))
	save(5)
	check("a late amendment", 6)
	if s.LateChanges() != 1 {
		t.Fatalf("late changes = %d", s.LateChanges())
	}
	must(t, s.Unassign("A2", s2.Id, policy, instant(t, "2026-12-20T13:00:00Z")))
	save(6)
	check("an amendment far from the shift", 7)
}

func withAssociate(f schedule.Facts, a shared.AssociateId) schedule.Facts {
	f.Associates[a] = schedule.AssociateFact{HomeSite: "WH1"}
	return f
}

// Instants keep their microseconds, in any zone, on the schedule and on its assignments: a column that rounds to the
// millisecond or the second fails. A store hands them back in UTC.
func schedulesMicroseconds(t *testing.T, e Env) {
	ctx := context.Background()
	zone := time.FixedZone("", -3*3600)
	opened := created.Add(123456 * time.Microsecond).In(zone)
	s, err := schedule.Open(schedKey(t, "WH1", "2026-12-21", "2027-01-17"), opened)
	must(t, err)
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00-03:00", "2027-01-12T16:00:00-03:00")
	assignAt := opened.Add(24*time.Hour + 654321*time.Microsecond)
	facts := factsOf(openSched(t, "WH1", "2026-12-21", "2027-01-17"), sh)
	facts.Associates["A1"] = schedule.AssociateFact{HomeSite: "WH1"}
	must(t, s.Assign(schedule.Assignment{Associate: "A1", Shift: sh.Id}, facts, assignAt))
	must(t, s.Publish(facts, assignAt.Add(time.Hour+111*time.Microsecond).UTC()))
	saveSched(t, e, s)
	got, err := e.Schedules.Get(ctx, s.Key())
	must(t, err)
	if !got.OpenedAt().Equal(opened) || !got.UpdatedAt().Equal(s.UpdatedAt()) || !got.PublishedAt().Equal(s.PublishedAt()) {
		t.Fatalf("instants %s %s %s, want %s %s %s", got.OpenedAt().Format(time.RFC3339Nano), got.UpdatedAt().Format(time.RFC3339Nano),
			got.PublishedAt().Format(time.RFC3339Nano), opened.Format(time.RFC3339Nano), s.UpdatedAt().Format(time.RFC3339Nano), s.PublishedAt().Format(time.RFC3339Nano))
	}
	if loc := got.UpdatedAt().Location(); loc != time.UTC || got.PublishedAt().Location() != time.UTC {
		t.Fatalf("instants read back in %v, want UTC", loc)
	}
}

// Sites compare byte for byte: case, a look-alike spelling and the longest site are each their own, and an exact
// lookup of one never finds another.
func schedulesSitesCompareExactly(t *testing.T, e Env) {
	ctx := context.Background()
	long := shared.SiteCode(make([]byte, shared.MaxSiteCodeLength))
	b := []byte(long)
	for i := range b {
		b[i] = 'x'
	}
	sites := []shared.SiteCode{"wh1", "WH1", "Wh1", "\u00e9", "e\u0301", shared.SiteCode(b)}
	for _, site := range sites {
		saveSched(t, e, openSched(t, site, "2026-12-21", "2027-01-17"))
	}
	for _, site := range sites {
		got, err := e.Schedules.Get(ctx, schedKey(t, site, "2026-12-21", "2027-01-17"))
		must(t, err)
		if got.Key().Site != site {
			t.Fatalf("Get(%q) found %q", site, got.Key().Site)
		}
	}
	if _, err := e.Schedules.Get(ctx, schedKey(t, "wH1", "2026-12-21", "2027-01-17")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a site that differs by case was found: %v", err)
	}
}

// A unit of work that fails after a save leaves no schedule and no assignment behind, and one that commits keeps
// them; a later one that updates and fails leaves it as the earlier unit committed it.
func schedulesRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	sh := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Schedules.Save(ctx, openSched(t, "WH1", "2026-12-21", "2027-01-17"), 0))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	key := schedKey(t, "WH1", "2026-12-21", "2027-01-17")
	if _, err := e.Schedules.Get(ctx, key); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back schedule is stored: %v", err)
	}
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		return e.Schedules.Save(ctx, openSched(t, "WH1", "2026-12-21", "2027-01-17"), 0)
	}))
	err = e.UoW.Do(ctx, func(ctx context.Context) error {
		s, err := e.Schedules.GetForUpdate(ctx, key)
		must(t, err)
		assignTo(t, s, "A1", sh, "")
		must(t, e.Schedules.Save(ctx, s, 1))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if kept, err := e.Schedules.Get(ctx, key); err != nil || kept.Version() != 1 || len(kept.Entries()) != 0 {
		t.Fatalf("the rolled-back update is stored: %v, %+v", err, kept)
	}
	// The assignment of the rolled-back unit does not hold the associate: another schedule can take the hours.
	other := openSched(t, "WH2", "2026-12-21", "2027-01-17")
	assignTo(t, other, "A1", seedShift(t, e, 2, "WH2", "S2", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z"), "")
	must(t, e.Schedules.Save(ctx, other, 0))
}
