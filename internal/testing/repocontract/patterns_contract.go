package repocontract

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// RunPatternRepoContract runs the contract of ports.PatternRepo against fresh implementations.
func RunPatternRepoContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"pattern-miss": patternMiss, "pattern-round-trip": patternRoundTrip, "pattern-version-guard": patternVersionGuard,
		"pattern-list": patternList, "pattern-list-order": patternListOrder,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func patternMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.Patterns.Get(ctx, site, shiftCode(t, "S1")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing pattern: %v", err)
	}
	if _, err := e.Patterns.GetForUpdate(ctx, site, shiftCode(t, "S1")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of a missing pattern: %v", err)
	}
	got, err := e.Patterns.ListBySite(ctx, site, true)
	if err != nil || len(got) != 0 {
		t.Fatalf("ListBySite of an empty store = %v, %v", got, err)
	}
}

// A pattern comes back as it went in, in the zone it was defined in, with its breaks.
func patternRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	for _, p := range []*calendar.ShiftPattern{
		newPattern(t, "NIGHT", definition(t, "America/Sao_Paulo", "22:00", "06:00", true)),
		newPattern(t, "S1", definition(t, "Europe/Lisbon", "06:00", "14:00", false)),
	} {
		must(t, e.Patterns.Save(ctx, p, 0))
		for _, forUpdate := range []bool{false, true} {
			got, err := loadPattern(e, p, forUpdate)
			must(t, err)
			if !reflect.DeepEqual(got.Snapshot(), p.Snapshot()) {
				t.Fatalf("stored pattern differs:\n%+v\n%+v", got.Snapshot(), p.Snapshot())
			}
		}
	}
}

// An update is guarded by the version the caller loaded; an insert never overwrites.
func patternVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	p := newPattern(t, "S1", definition(t, "Europe/Lisbon", "06:00", "14:00", false))
	must(t, e.Patterns.Save(ctx, p, 0))
	if err := e.Patterns.Save(ctx, p, 0); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("insert over an existing pattern: %v", err)
	}
	other := newPattern(t, "S9", definition(t, "UTC", "06:00", "14:00", false))
	if err := e.Patterns.Save(ctx, other, 1); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("update of a pattern that was never stored: %v", err)
	}
	if _, err := e.Patterns.Get(ctx, site, other.Code()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a refused update stored the pattern: %v", err)
	}
	first, err := e.Patterns.GetForUpdate(ctx, site, p.Code())
	must(t, err)
	second, err := e.Patterns.GetForUpdate(ctx, site, p.Code())
	must(t, err)
	must(t, first.Retire())
	must(t, e.Patterns.Save(ctx, first, 1))
	must(t, second.Redefine(definition(t, "UTC", "07:00", "15:00", false)))
	if err := e.Patterns.Save(ctx, second, 1); !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("a stale update: %v", err)
	}
	stored, err := e.Patterns.Get(ctx, site, p.Code())
	must(t, err)
	if stored.Status() != calendar.PatternRetired || stored.Version() != 2 || stored.Zone() != "Europe/Lisbon" {
		t.Fatalf("a refused update changed the stored pattern: %+v", stored.Snapshot())
	}
}

// ListBySite lists one site, hides retired patterns unless asked.
func patternList(t *testing.T, e Env) {
	ctx := context.Background()
	retired := newPattern(t, "OLD", definition(t, "UTC", "06:00", "14:00", false))
	must(t, retired.Retire())
	foreign, err := calendar.NewShiftPattern("WH2", shiftCode(t, "S1"), definition(t, "UTC", "06:00", "14:00", false))
	must(t, err)
	must(t, e.Patterns.Save(ctx, newPattern(t, "S1", definition(t, "UTC", "06:00", "14:00", false)), 0))
	must(t, e.Patterns.Save(ctx, foreign, 0))
	must(t, e.Patterns.Save(ctx, retired, 0))
	if got := codes(t, e, true); !reflect.DeepEqual(got, []string{"OLD", "S1"}) {
		t.Fatalf("with retired = %v", got)
	}
	if got := codes(t, e, false); !reflect.DeepEqual(got, []string{"S1"}) {
		t.Fatalf("without retired = %v", got)
	}
	if got, err := e.Patterns.ListBySite(ctx, "WH2", false); err != nil || len(got) != 1 || got[0].Site() != "WH2" {
		t.Fatalf("another site = %v, %v", got, err)
	}
}

// Codes sort bytewise: upper case before lower case, a prefix before its extensions.
func patternListOrder(t *testing.T, e Env) {
	ctx := context.Background()
	for _, c := range []string{"a1", "S2", "S10", "NIGHT", "S1", "x1", "A-1"} {
		must(t, e.Patterns.Save(ctx, newPattern(t, c, definition(t, "UTC", "06:00", "14:00", false)), 0))
	}
	want := []string{"A-1", "NIGHT", "S1", "S10", "S2", "a1", "x1"}
	if got := codes(t, e, true); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func codes(t *testing.T, e Env, includeRetired bool) []string {
	t.Helper()
	list, err := e.Patterns.ListBySite(context.Background(), site, includeRetired)
	must(t, err)
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Code().String())
	}
	return out
}

func loadPattern(e Env, p *calendar.ShiftPattern, forUpdate bool) (*calendar.ShiftPattern, error) {
	if forUpdate {
		return e.Patterns.GetForUpdate(context.Background(), p.Site(), p.Code())
	}
	return e.Patterns.Get(context.Background(), p.Site(), p.Code())
}
