// Package repocontract is the behavioural contract every implementation of the outbound ports
// must satisfy: the in-memory twin and the Postgres adapter both run it, so they cannot drift
// apart. A factory hands the suite one fresh, empty implementation per test.
//
// The suite is split by concern to stay under the fleet's 300-line code cap: this file holds the
// harness and the shared builders; patterns_contract.go the pattern repository;
// shifts_contract.go the shift repository's keys and version guard; paging_contract.go the
// keyset listing and its filters; order_contract.go what the listing sorts by;
// fidelity_contract.go the snapshot round trip across zones and offset changes;
// concurrency_contract.go racing writers; profiles_contract.go, profiles_paging_contract.go and
// profiles_concurrency_contract.go the work profile repository; schedules_*_contract.go and roster_contract.go the work schedule
// repository and the facts read for it; timeoff_contract.go and timeoff_facts_contract.go the time off repository and the facts
// of the roster that rest on it; flex_contract.go and flex_reads_contract.go the flex offer repository and the finder of a shift's schedule; uow_contract.go the unit of work, its panics and the
// event sink; idempotency_contract.go the store of answers kept under an Idempotency-Key; outbox_contract.go the
// messages the event sink encodes and when they exist.
package repocontract

import (
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Env is one fresh, empty implementation under test.
type Env struct {
	Patterns ports.PatternRepo
	Shifts   ports.ShiftRepo
	// Profiles is the work profile repository; Run exercises it (RunProfileRepoContract), so an
	// implementation that has none cannot pass.
	Profiles ports.ProfileRepo
	// Rules is the work rule policy repository; Run exercises it (RunRulePolicyRepoContract), so an
	// implementation that has none cannot pass.
	Rules ports.RulePolicyRepo
	// Schedules is the work schedule repository and Roster the reader of the facts a roster is judged by (the shifts,
	// the bookings in other schedules, the cancelled assignments); Run exercises both (RunScheduleRepoContract), so an
	// implementation that has none cannot pass.
	Schedules ports.ScheduleRepo
	Roster    ports.RosterFacts
	// TimeOff is the time off request repository; Run exercises it (RunTimeOffContract) together with the facts of the roster
	// that rest on time off (Roster.ApprovedTimeOff, PublishedAssignments, LockAssociates, LockForPublication, LockForApproval), so an implementation that has
	// none cannot pass.
	TimeOff ports.TimeOffRepo
	// Flex is the flex offer repository and FlexSchedules the finder of the roster a shift belongs to; Run exercises both
	// (RunFlexContract), so an implementation that has none cannot pass.
	Flex          ports.FlexOfferRepo
	FlexSchedules ports.FlexSchedules
	UoW           ports.UnitOfWork
	Events        ports.EventSink
	// Idempotency is the store of answers kept under an Idempotency-Key.
	Idempotency ports.IdempotencyStore
	// Coverage is the projector of the coverage rows, Requirements the local copy of the labour plans, Consumed the
	// claims on consumed event ids and CoverageRead the reader of the read model; RunCoverageContract exercises them.
	Coverage     ports.CoverageProjector
	Requirements ports.RequirementCopy
	Consumed     ports.ConsumedEvents
	CoverageRead ports.CoverageReader
	// Adherence is the store of the adherence rows and the facts a recompute reads, Attendance the local copy of the
	// attendance facts and AdherenceRead the reader of the read model; RunAdherenceContract exercises them.
	Adherence     ports.AdherenceStore
	Attendance    ports.AttendanceCopy
	AdherenceRead ports.AdherenceReader
	// Proposals is the reader of what a schedule proposal is computed from and Snapshot the read-only view it reads them in;
	// RunProposalContract exercises both.
	Proposals ports.ProposalReader
	Snapshot  ports.ReadSnapshot
	// Recorded returns the names of the events appended and committed so far, in order.
	Recorded func(t *testing.T) []string
	// Messages returns the outbox messages committed so far, in order.
	Messages func(t *testing.T) []events.Message
}

// Factory builds a fresh Env per test.
type Factory func(t *testing.T) Env

// Run executes the whole contract.
func Run(t *testing.T, f Factory) {
	t.Helper()
	RunPatternRepoContract(t, f)
	RunShiftRepoContract(t, f)
	RunProfileRepoContract(t, f)
	RunRulePolicyRepoContract(t, f)
	RunScheduleRepoContract(t, f)
	RunTimeOffContract(t, f)
	RunFlexContract(t, f)
	RunCoverageContract(t, f)
	RunAdherenceContract(t, f)
	RunProposalContract(t, f)
	RunUnitOfWorkContract(t, f)
	RunIdempotencyContract(t, f)
	RunOutboxContract(t, f)
}

// created is the instant every aggregate of the suite is built at.
var created = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

const site shared.SiteCode = "WH1"

func id(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

func shiftCode(t *testing.T, s string) shared.ShiftCode {
	t.Helper()
	c, err := shared.NewShiftCode(s)
	must(t, err)
	return c
}

func localDate(t *testing.T, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	must(t, err)
	return d
}

func clock(t *testing.T, s string) shared.TimeOfDay {
	t.Helper()
	v, err := shared.ParseTimeOfDay(s)
	must(t, err)
	return v
}

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	must(t, err)
	return v
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func everyDay() []time.Weekday {
	return []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday}
}

// definition is an every-day pattern in the zone from start to end with one unpaid break.
func definition(t *testing.T, zone, start, end string, crosses bool) calendar.PatternDefinition {
	t.Helper()
	return calendar.PatternDefinition{
		Name: "Contract " + start, Zone: zone, Weekdays: everyDay(), Start: clock(t, start), End: clock(t, end),
		CrossesMidnight: crosses, Breaks: []calendar.PlannedBreak{{OffsetMinutes: 120, Minutes: 30, Paid: true}},
	}
}

func newPattern(t *testing.T, code string, def calendar.PatternDefinition) *calendar.ShiftPattern {
	t.Helper()
	p, err := calendar.NewShiftPattern(site, shiftCode(t, code), def)
	must(t, err)
	return p
}

// fromPattern schedules the pattern's occurrence on the local date as shift n.
func fromPattern(t *testing.T, n int, p *calendar.ShiftPattern, date string) *calendar.ScheduledShift {
	t.Helper()
	s, err := calendar.ScheduleFromPattern(created, id(n), p, localDate(t, date))
	must(t, err)
	return s
}

// declared declares a one-off shift of the site; its local date is the date of start.
func declared(t *testing.T, n int, code, start, end string) *calendar.ScheduledShift {
	t.Helper()
	return declaredAt(t, n, site, code, start, end)
}

func declaredAt(t *testing.T, n int, siteCode shared.SiteCode, code, start, end string) *calendar.ScheduledShift {
	t.Helper()
	w := calendar.Window{Start: instant(t, start), End: instant(t, end)}
	s, err := calendar.DeclareShift(created, id(n), siteCode, localDate(t, start[:10]), shiftCode(t, code), w, nil)
	must(t, err)
	return s
}
