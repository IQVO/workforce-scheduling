//go:build integration

package postgres_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

// withSession returns the DSN with runtime parameters set on every connection of a pool: the
// session's time zone and date style are what a deployment or a stray SET could change.
func withSession(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("timezone", "Asia/Tokyo")
	q.Set("datestyle", "SQL,DMY")
	u.RawQuery = q.Encode()
	return u.String()
}

// The session settings reach the connections: the rest of the file would prove nothing if they did not.
func TestTheSessionOfTheTestPoolIsInTokyo(t *testing.T) {
	pool := pgtest.Open(t, withSession(t, pgtest.URL(t)))
	var zone, style string
	if err := pool.QueryRow(context.Background(), `SELECT current_setting('TimeZone'), current_setting('DateStyle')`).Scan(&zone, &style); err != nil {
		t.Fatal(err)
	}
	if zone != "Asia/Tokyo" || style != "SQL, DMY" {
		t.Fatalf("session = %q, %q", zone, style)
	}
}

// Nothing the adapter reads or writes depends on the session: the whole contract passes on
// connections set to Tokyo time and a day-first date style.
func TestTheContractHoldsInATokyoSession(t *testing.T) {
	repocontract.Run(t, func(t *testing.T) repocontract.Env {
		pool := newLeakSafePoolWith(t, withSession)
		sink := newRecordingSink(t, pool)
		return repocontract.Env{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), TimeOff: postgres.NewTimeOffRepo(pool), Flex: postgres.NewFlexOfferRepo(pool), FlexSchedules: postgres.NewRosterRepo(pool), UoW: watched(t, pool), Events: sink, Idempotency: postgres.NewIdempotencyStore(pool),
			Coverage: postgres.NewCoverageProjector(pool), Requirements: postgres.NewRequirementRepo(pool), Consumed: postgres.NewConsumedEventsRepo(pool), CoverageRead: postgres.NewCoverageReader(pool),
			Proposals: postgres.NewProposalReader(pool), Snapshot: postgres.NewSnapshotReader(pool),
			Adherence: postgres.NewAdherenceStore(pool), Attendance: postgres.NewAttendanceRepo(pool), AdherenceRead: postgres.NewAdherenceReader(pool),
			Recorded: func(t *testing.T) []string { return sink.names(t) },
			Messages: sink.messages,
		}
	})
}

// A shift written under one session and read under another comes back identical, and the stored
// columns hold the UTC instant and the local date whatever the session says.
func TestWhatIsWrittenInOneTimeZoneIsReadInAnother(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.URL(t)
	tokyo := pgtest.Open(t, withSession(t, dsn))
	plain := pgtest.Open(t, dsn)
	pattern, err := calendar.NewShiftPattern("WH1", "NIGHT", calendar.PatternDefinition{
		Name: "Night", Zone: "America/Sao_Paulo", Weekdays: []time.Weekday{time.Sunday, time.Monday}, Start: shared.TimeOfDay{Hour: 22},
		End: shared.TimeOfDay{Hour: 6}, CrossesMidnight: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	date := shared.LocalDate{Year: 2026, Month: 12, Day: 21}
	shift, err := calendar.ScheduleFromPattern(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), "0194f3c2-7b1a-7c3e-8a5d-000000000001", pattern, date)
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewShiftRepo(tokyo).Save(ctx, shift, 0); err != nil {
		t.Fatal(err)
	}
	for name, repo := range map[string]*postgres.ShiftRepo{"tokyo": postgres.NewShiftRepo(tokyo), "plain": postgres.NewShiftRepo(plain)} {
		got, err := repo.Get(ctx, shift.Id())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !got.Window().Start.Equal(shift.Window().Start) || got.Date() != date {
			t.Fatalf("%s read %v on %s, want %v on %s", name, got.Window().Start, got.Date(), shift.Window().Start, date)
		}
		if _, off := got.Window().Start.Zone(); off != -3*3600 {
			t.Fatalf("%s restored the start at offset %d, want -10800", name, off)
		}
	}
	var startUTC, day string
	if err := plain.QueryRow(ctx, `SELECT to_char(start_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI'), to_char(shift_date, 'YYYY-MM-DD') FROM scheduled_shifts`).Scan(&startUTC, &day); err != nil {
		t.Fatal(err)
	}
	if startUTC != "2026-12-22T01:00" || day != "2026-12-21" {
		t.Fatalf("stored %s on %s, want 2026-12-22T01:00 UTC on the date 2026-12-21", startUTC, day)
	}
}
