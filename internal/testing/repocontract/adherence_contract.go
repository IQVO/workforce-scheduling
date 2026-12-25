package repocontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunAdherenceContract runs the contract of the adherence stores (ports.AdherenceStore, ports.AttendanceCopy,
// ports.AdherenceReader) against fresh implementations.
func RunAdherenceContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"adherence-a-draft-and-an-unknown-schedule-are-empty": adherenceDraftIsEmpty, "adherence-schedule-scope": adherenceScheduleScope,
		"adherence-save-round-trip": adherenceSaveRoundTrip, "adherence-save-version-guard": adherenceSaveVersionGuard,
		"adherence-associate-scope": adherenceAssociateScope, "adherence-claim-due": adherenceClaimDue,
		"adherence-claim-flags-a-cancelled-shift": adherenceClaimFlagsCancelled, "adherence-rolled-back-leaves-nothing": adherenceRolledBack,
		"adherence-vanished-assignments-stay-stored": adherenceVanishedStored, "adherence-reader-get": adherenceReaderGet,
		"adherence-reader-list": adherenceReaderList, "adherence-reader-filters": adherenceReaderFilters,
		"adherence-reader-invalid-filters": adherenceReaderInvalid, "adherence-reader-cancelled-shift": adherenceReaderCancelledShift,
		"adherence-attendance-and-unmatched": adherenceAttendanceUnmatched, "adherence-attendance-keys-by-bytes": adherenceAttendanceBytes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

var (
	adhStart = time.Date(2027, 1, 12, 8, 0, 0, 0, time.UTC)
	adhNow   = time.Date(2027, 1, 12, 7, 0, 0, 0, time.UTC)
)

func adhKey(shift schedule.ShiftFact, who string) adherence.Key {
	return adherence.Key{Shift: shift.Id, Associate: shared.AssociateId(who)}
}

// publishedRoster publishes WH1 over covFrom..covTo with the associates on the shifts and returns its key.
func publishedRoster(t *testing.T, e Env, seats ...seat) schedule.ScheduleKey {
	t.Helper()
	roster(t, e, true, seats...)
	return schedKey(t, "WH1", covFrom, covTo)
}

func inUnit(t *testing.T, e Env, fn func(ctx context.Context) error) {
	t.Helper()
	must(t, e.UoW.Do(context.Background(), fn))
}

func loadSchedule(t *testing.T, e Env, key schedule.ScheduleKey) (sc adherence.Scope) {
	t.Helper()
	inUnit(t, e, func(ctx context.Context) (err error) { sc, err = e.Adherence.LoadSchedule(ctx, key); return err })
	return sc
}

func loadAssociate(t *testing.T, e Env, site shared.SiteCode, who string, at time.Time) (sc adherence.Scope) {
	t.Helper()
	inUnit(t, e, func(ctx context.Context) (err error) {
		sc, err = e.Adherence.LoadAssociate(ctx, site, shared.AssociateId(who), at)
		return err
	})
	return sc
}

func saveRows(t *testing.T, e Env, rows ...adherence.Row) {
	t.Helper()
	inUnit(t, e, func(ctx context.Context) error { return e.Adherence.Save(ctx, rows) })
}

func recordFact(t *testing.T, e Env, r adherence.Record) {
	t.Helper()
	inUnit(t, e, func(ctx context.Context) error { return e.Attendance.Record(ctx, r, adhNow) })
}

func fact(id string, kind adherence.Kind, who string, site shared.SiteCode, at time.Time) adherence.Record {
	return adherence.Record{ID: id, Associate: shared.AssociateId(who), Site: site, Kind: kind, At: at}
}

// rowFor is the row a recompute makes for the assignment of a scope, judged without facts at the instant.
func rowFor(t *testing.T, sc adherence.Scope, key adherence.Key, at time.Time) adherence.Row {
	t.Helper()
	for _, o := range adherence.Recompute(sc, at, adherence.DefaultConfig()) {
		if o.Row.Key == key {
			return o.Row
		}
	}
	t.Fatalf("no row for %+v", key)
	return adherence.Row{}
}

func adherenceDraftIsEmpty(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	roster(t, e, false, seat{"A1", "", sh})
	for name, key := range map[string]schedule.ScheduleKey{"a draft": schedKey(t, "WH1", covFrom, covTo), "no schedule": schedKey(t, "WH9", covFrom, covTo)} {
		if sc := loadSchedule(t, e, key); len(sc.Assignments)+len(sc.Stored)+len(sc.Events) != 0 {
			t.Fatalf("%s: %+v", name, sc)
		}
	}
}

func adherenceScheduleScope(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", sh}, seat{"A2", "", sh})
	in := []adherence.Record{
		fact("e1", adherence.Started, "A1", "WH1", adhStart), fact("e2", adherence.Ended, "A1", "WH1", adhStart.Add(8*time.Hour)),
		fact("e3", adherence.Started, "A2", "WH1", adhStart.Add(-adherence.StartLead())), // exactly the lead before: in
	}
	out := []adherence.Record{
		fact("x1", adherence.Started, "A1", "WH2", adhStart),                                                         // another site
		fact("x2", adherence.Started, "A3", "WH1", adhStart),                                                         // not on the roster
		fact("x3", adherence.Started, "A1", "", adhStart),                                                            // no site
		fact("x4", adherence.Started, "A1", "WH1", adhStart.Add(-adherence.StartLead()-time.Microsecond)),            // before the lead
		fact("x5", adherence.Ended, "A1", "WH1", adhStart.Add(8*time.Hour+adherence.MaxPairSpan()+time.Microsecond)), // after the pairing span
	}
	for _, r := range append(append([]adherence.Record{}, in...), out...) {
		recordFact(t, e, r)
	}
	sc := loadSchedule(t, e, key)
	if len(sc.Assignments) != 2 || len(sc.Stored) != 0 || len(sc.Events) != len(in) {
		t.Fatalf("assignments %d stored %d events %d (%+v)", len(sc.Assignments), len(sc.Stored), len(sc.Events), sc.Events)
	}
	a := sc.Assignments[0]
	if a.Site != "WH1" || a.From != key.From || a.To != key.To || a.Day.String() != "2027-01-12" || !a.Start.Equal(adhStart) || !a.End.Equal(adhStart.Add(8*time.Hour)) || a.ShiftCancel {
		t.Fatalf("%+v", a)
	}
}

// roundTripped says whether the stored row carries what was saved: the instants as UTC instants and every field as written.
func roundTripped(got, saved adherence.Row, started, ended time.Time) bool {
	if got.StartedAt == nil || got.EndedAt == nil {
		return false
	}
	return got.Status == adherence.Late && got.StartedAt.Equal(started) && got.EndedAt.Equal(ended) && got.StartedAt.Location() == time.UTC &&
		got.MinutesLate == 25 && got.MinutesEarly == 20 && got.Version == 2 && got.LastMissed == adherence.Late && got.EvaluatedAt.Equal(saved.EvaluatedAt)
}

func adherenceSaveRoundTrip(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", sh})
	k := adhKey(sh, "A1")
	r := rowFor(t, loadSchedule(t, e, key), k, adhNow)
	if r.Status != adherence.Pending || r.Version != 1 {
		t.Fatalf("%+v", r)
	}
	saveRows(t, e, r)
	// the next version carries the facts, the minutes and the announcement
	sc := loadSchedule(t, e, key)
	if len(sc.Stored) != 1 || sc.Stored[0] != r {
		t.Fatalf("stored %+v, saved %+v", sc.Stored, r)
	}
	started, ended := adhStart.Add(25*time.Minute), adhStart.Add(8*time.Hour-20*time.Minute)
	next := r
	next.Status, next.StartedAt, next.EndedAt, next.MinutesLate, next.MinutesEarly = adherence.Late, &started, &ended, 25, 20
	next.Version, next.LastMissed, next.EvaluatedAt = 2, adherence.Late, adhNow.Add(time.Hour)
	saveRows(t, e, next)
	if got := loadSchedule(t, e, key).Stored[0]; !roundTripped(got, next, started, ended) {
		t.Fatalf("%+v", got)
	}
	// and back to nothing matched: the optional instants are null again
	back := next
	back.Status, back.StartedAt, back.EndedAt, back.MinutesLate, back.MinutesEarly, back.Version = adherence.Cancelled, nil, nil, 0, 0, 3
	saveRows(t, e, back)
	if got := loadSchedule(t, e, key).Stored[0]; got.StartedAt != nil || got.EndedAt != nil || got.Status != adherence.Cancelled {
		t.Fatalf("%+v", got)
	}
}

func adherenceSaveVersionGuard(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := publishedRoster(t, e, seat{"A1", "", sh})
	r := rowFor(t, loadSchedule(t, e, key), adhKey(sh, "A1"), adhNow)
	saveRows(t, e, r)
	for name, bad := range map[string]adherence.Row{"the same version again": r, "a version that skips one": func() adherence.Row { x := r; x.Version = 3; return x }()} {
		err := e.UoW.Do(context.Background(), func(ctx context.Context) error { return e.Adherence.Save(ctx, []adherence.Row{bad}) })
		if !errors.Is(err, shared.ErrConcurrentUpdate) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	fresh := r
	fresh.Associate = "A9"
	fresh.Version = 2
	if err := e.UoW.Do(context.Background(), func(ctx context.Context) error { return e.Adherence.Save(ctx, []adherence.Row{fresh}) }); !errors.Is(err, shared.ErrConcurrentUpdate) {
		t.Fatalf("a row that is not stored starts at version 1: %v", err)
	}
}
