package repocontract

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunShiftRepoContract runs the contract of ports.ShiftRepo against fresh implementations.
func RunShiftRepoContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"shift-miss": shiftMiss, "shift-round-trip": shiftRoundTrip, "shift-version-guard": shiftVersionGuard,
		"shift-natural-key": shiftNaturalKey, "shift-cancelled-holds-key": shiftCancelledHoldsKey,
		"shift-paging": shiftPaging, "shift-paging-with-inserts": shiftPagingWithInserts, "shift-filters": shiftFilters,
		"shift-fidelity": shiftFidelity, "shift-update-fidelity": shiftUpdateFidelity,
		"shift-update-fidelity-across-daylight-saving": shiftUpdateAcrossDaylightSaving,
		"shift-natural-key-per-site":                   shiftNaturalKeyPerSite, "shift-malformed-id-is-a-miss": shiftMalformedIdIsAMiss,
		"shift-order-date-before-instant": orderDateBeforeInstant, "shift-order-instant-not-wall-clock": orderInstantNotWallClock,
		"shift-offset-changes-inside-a-shift": offsetChangesInsideAShift,
		"shift-concurrent-same-natural-key":   concurrentSameKey, "shift-concurrent-locked-updates": concurrentLockedUpdates,
		"shift-concurrent-stale-updates": concurrentStaleUpdates,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func shiftMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.Shifts.Get(ctx, id(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing shift: %v", err)
	}
	if _, err := e.Shifts.GetForUpdate(ctx, id(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of a missing shift: %v", err)
	}
	if _, err := e.Shifts.GetByNaturalKey(ctx, site, localDate(t, "2026-12-21"), shiftCode(t, "S1")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetByNaturalKey of a missing shift: %v", err)
	}
}

// A saved shift is found by id, by id under lock and by natural key, with nothing pending.
func shiftRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	s := declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	must(t, e.Shifts.Save(ctx, s, 0))
	byId, err := e.Shifts.Get(ctx, id(1))
	must(t, err)
	locked, err := e.Shifts.GetForUpdate(ctx, id(1))
	must(t, err)
	byKey, err := e.Shifts.GetByNaturalKey(ctx, site, localDate(t, "2026-12-21"), shiftCode(t, "S1"))
	must(t, err)
	for _, got := range []*calendar.ScheduledShift{byId, locked, byKey} {
		if diff := differences(got, s); diff != "" {
			t.Fatalf("stored shift differs: %s", diff)
		}
		if pending := got.PullEvents(); len(pending) != 0 {
			t.Fatalf("a loaded shift carries %d pending events", len(pending))
		}
	}
}

// An update is guarded by the version the caller loaded; an insert never overwrites.
func shiftVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	s := declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	must(t, e.Shifts.Save(ctx, s, 0))
	if err := e.Shifts.Save(ctx, s, 0); !errors.Is(err, calendar.ErrConcurrentUpdate) && !errors.Is(err, calendar.ErrShiftAlreadyScheduled) {
		t.Fatalf("a second insert of the same shift: %v", err)
	}
	// An id that exists, reused for a shift with another natural key, can only be the id that
	// clashes: the refusal is ErrConcurrentUpdate and the stored shift is untouched.
	reused := declared(t, 1, "S2", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	if err := e.Shifts.Save(ctx, reused, 0); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("an existing id reused for another natural key: %v", err)
	}
	if kept, err := e.Shifts.Get(ctx, id(1)); err != nil || kept.Code() != s.Code() {
		t.Fatalf("a refused insert changed the stored shift: %v, %v", kept, err)
	}
	ghost := declared(t, 2, "S2", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	if err := e.Shifts.Save(ctx, ghost, 1); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("update of a shift that was never stored: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, id(2)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a refused update stored the shift: %v", err)
	}
	first, err := e.Shifts.GetForUpdate(ctx, id(1))
	must(t, err)
	second, err := e.Shifts.GetForUpdate(ctx, id(1))
	must(t, err)
	must(t, first.Cancel(created, "SITE_CLOSED"))
	must(t, e.Shifts.Save(ctx, first, 1))
	must(t, second.Reschedule(created, calendar.Window{Start: instant(t, "2026-12-21T09:00:00Z"), End: instant(t, "2026-12-21T17:00:00Z")}, nil))
	if err := e.Shifts.Save(ctx, second, 1); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("a stale update: %v", err)
	}
	stored, err := e.Shifts.Get(ctx, id(1))
	must(t, err)
	if stored.Status() != calendar.ShiftStatusCancelled || stored.Version() != 2 || !stored.Window().Start.Equal(instant(t, "2026-12-21T08:00:00Z")) {
		t.Fatalf("a refused update changed the stored shift: %+v", stored.Snapshot())
	}
}

// The natural key (site, local date, code) is unique; any one of the three differing makes a new key.
func shiftNaturalKey(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Shifts.Save(ctx, declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"), 0))
	dup := declared(t, 2, "S1", "2026-12-21T10:00:00Z", "2026-12-21T18:00:00Z")
	if err := e.Shifts.Save(ctx, dup, 0); !errors.Is(err, calendar.ErrShiftAlreadyScheduled) {
		t.Fatalf("a second shift with the same natural key: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, id(2)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the refused shift was stored: %v", err)
	}
	for n, s := range []*calendar.ScheduledShift{
		declared(t, 3, "S2", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
		declared(t, 4, "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z"),
		declaredAt(t, 5, "WH2", "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"),
	} {
		if err := e.Shifts.Save(ctx, s, 0); err != nil {
			t.Fatalf("a different natural key (case %d): %v", n, err)
		}
	}
}

// The natural key belongs to a site: the same date and code at another site is another shift, and
// a lookup answers for its own site only.
func shiftNaturalKeyPerSite(t *testing.T, e Env) {
	ctx := context.Background()
	a := declaredAt(t, 1, "WH1", "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	b := declaredAt(t, 2, "WH2", "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	must(t, e.Shifts.Save(ctx, a, 0))
	must(t, e.Shifts.Save(ctx, b, 0))
	for _, want := range []*calendar.ScheduledShift{a, b} {
		got, err := e.Shifts.GetByNaturalKey(ctx, want.Site(), want.Date(), want.Code())
		must(t, err)
		if got.Id() != want.Id() {
			t.Fatalf("the shift of %s on that key is %s, want %s", want.Site(), got.Id(), want.Id())
		}
	}
	if _, err := e.Shifts.GetByNaturalKey(ctx, "WH3", a.Date(), a.Code()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a third site finds a shift of another site: %v", err)
	}
}

// An id that is not a canonical lower-case uuid is a miss on both reads, never a store error, and
// the upper-case spelling of a stored id is a miss too.
func shiftMalformedIdIsAMiss(t *testing.T, e Env) {
	ctx := context.Background()
	s := declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	must(t, e.Shifts.Save(ctx, s, 0))
	for _, bad := range []shared.ScheduledShiftId{"not-a-uuid", "", shared.ScheduledShiftId(strings.ToUpper(id(1).String()))} {
		if _, err := e.Shifts.Get(ctx, bad); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q) = %v, want not found", bad, err)
		}
		if _, err := e.Shifts.GetForUpdate(ctx, bad); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetForUpdate(%q) = %v, want not found", bad, err)
		}
	}
}

// A cancelled shift keeps its natural key: it cannot be scheduled again on that day and code.
func shiftCancelledHoldsKey(t *testing.T, e Env) {
	ctx := context.Background()
	s := declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	must(t, e.Shifts.Save(ctx, s, 0))
	must(t, s.Cancel(created, "SITE_CLOSED"))
	must(t, e.Shifts.Save(ctx, s, 1))
	again := declared(t, 2, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	if err := e.Shifts.Save(ctx, again, 0); !errors.Is(err, calendar.ErrShiftAlreadyScheduled) {
		t.Fatalf("a shift on the key of a cancelled one: %v", err)
	}
	held, err := e.Shifts.GetByNaturalKey(ctx, site, localDate(t, "2026-12-21"), shiftCode(t, "S1"))
	must(t, err)
	if held.Id() != id(1) || held.Status() != calendar.ShiftStatusCancelled || held.CancelReason() != shared.ReasonCode("SITE_CLOSED") {
		t.Fatalf("the cancelled shift is not found by its key: %+v", held.Snapshot())
	}
}

// differences describes how two shifts differ, "" when they are the same shift: every field,
// both instants and the offsets they carry.
func differences(got, want *calendar.ScheduledShift) string {
	g, w := got.Snapshot(), want.Snapshot()
	if g.Id != w.Id || g.Site != w.Site || g.Date != w.Date || g.Code != w.Code || g.Status != w.Status || g.CancelReason != w.CancelReason ||
		g.PatternVersion != w.PatternVersion || g.Version != w.Version || !reflect.DeepEqual(g.Breaks, w.Breaks) {
		return fmt.Sprintf("%+v vs %+v", g, w)
	}
	if !g.Start.Equal(w.Start) || !g.End.Equal(w.End) || offset(g.Start) != offset(w.Start) || offset(g.End) != offset(w.End) {
		return fmt.Sprintf("window %v-%v (offsets %d, %d) vs %v-%v (offsets %d, %d)", g.Start, g.End, offset(g.Start), offset(g.End), w.Start, w.End, offset(w.Start), offset(w.End))
	}
	return ""
}

// offset is the zone offset a time carries, in seconds east of UTC.
func offset(v interface{ Zone() (string, int) }) int {
	_, off := v.Zone()
	return off
}
