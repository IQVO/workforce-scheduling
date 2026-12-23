package memory_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var (
	_ ports.PatternRepo = memory.NewStore().Patterns()
	_ ports.ShiftRepo   = memory.NewStore().Shifts()
	_ ports.ProfileRepo = memory.NewStore().Profiles()
	_ ports.UnitOfWork  = memory.NewStore()
	_ ports.EventSink   = memory.NewStore()
	_ ports.Clock       = memory.NewFixedClock(time.Time{})
	_ ports.IdGenerator = memory.NewSeqIds()
)

func TestFixedClockMovesOnlyWhenTold(t *testing.T) {
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	c := memory.NewFixedClock(start)
	first, second := c.Now(), c.Now()
	if !first.Equal(start) || !second.Equal(start) {
		t.Fatalf("Now() moved by itself: %v, %v", first, second)
	}
	c.Advance(90 * time.Minute)
	if want := start.Add(90 * time.Minute); !c.Now().Equal(want) {
		t.Fatalf("after Advance, Now() = %v, want %v", c.Now(), want)
	}
	c.Set(start)
	if !c.Now().Equal(start) {
		t.Fatalf("after Set, Now() = %v", c.Now())
	}
}

func TestSeqIdsAreValidAndPredictable(t *testing.T) {
	g := memory.NewSeqIds()
	first, second := g.NewScheduledShiftId(), g.NewScheduledShiftId()
	if first != memory.SeqId(1) || second != memory.SeqId(2) || g.Minted() != 2 {
		t.Fatalf("ids = %s, %s, minted %d", first, second, g.Minted())
	}
	if !first.Valid() || !second.Valid() || first == second {
		t.Fatalf("ids must be distinct and valid: %s %s", first, second)
	}
	if got, want := memory.SeqId(255).String(), "0194f3c2-7b1a-7c3e-8a5d-0000000000ff"; got != want {
		t.Fatalf("SeqId(255) = %s, want %s", got, want)
	}
}

// A unit of work inside a unit of work joins it: the outer failure takes the inner work down.
func TestNestedUnitsOfWorkShareOneOutcome(t *testing.T) {
	s := memory.NewStore()
	ctx := context.Background()
	boom := errors.New("boom")
	err := s.Do(ctx, func(ctx context.Context) error {
		if err := s.Do(ctx, func(ctx context.Context) error { return s.Append(ctx, cancelledEvent()) }); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || len(s.Appended()) != 0 {
		t.Fatalf("Do = %v, appended %v", err, s.Appended())
	}
	must := s.Do(ctx, func(ctx context.Context) error {
		return s.Append(ctx, cancelledEvent(), scheduledEvent())
	})
	if must != nil || !reflect.DeepEqual(s.EventNames(), []string{"ShiftCancelled", "ShiftScheduled"}) {
		t.Fatalf("Do = %v, events %v", must, s.EventNames())
	}
}

// The slice Appended returns is a copy: changing it changes nothing in the store.
func TestAppendedReturnsACopy(t *testing.T) {
	s := memory.NewStore()
	if err := s.Append(context.Background(), cancelledEvent()); err != nil {
		t.Fatal(err)
	}
	got := s.Appended()
	got[0] = scheduledEvent()
	if names := s.EventNames(); !reflect.DeepEqual(names, []string{"ShiftCancelled"}) {
		t.Fatalf("the store changed through the returned slice: %v", names)
	}
}

// changed because: the store encodes every event it is handed, as the outbox does, and an event
// without a scheduled shift id is refused; these are the smallest events the encoder accepts.
func scheduledEvent() calendar.ShiftScheduled {
	return calendar.ShiftScheduled{ScheduledShiftId: "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"}
}

func cancelledEvent() calendar.ShiftCancelled {
	return calendar.ShiftCancelled{ScheduledShiftId: "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"}
}

// The events of a work profile are recorded in order and each has its outbox message, keyed by the
// associate, as in Postgres; one that cannot be encoded still fails the whole append.
// changed because: the profile events have an encoder now, so the twin makes a message for each of them
// (the test asserted that it made none).
func TestProfileEventsAreRecordedWithTheirMessages(t *testing.T) {
	s := memory.NewStore()
	granted := profile.QualificationGranted{AssociateId: "A1", Qualification: "Forklift", ValidFrom: shared.LocalDate{Year: 2026, Month: 12, Day: 1}, Version: 2, OccurredAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	revoked := profile.QualificationRevoked{AssociateId: "A1", Qualification: "Forklift", Version: 3, OccurredAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}
	if err := s.Append(context.Background(), scheduledEvent(), granted, revoked); err != nil {
		t.Fatal(err)
	}
	if got := s.EventNames(); !reflect.DeepEqual(got, []string{"ShiftScheduled", "QualificationGranted", "QualificationRevoked"}) {
		t.Fatalf("events = %v", got)
	}
	var types, keys []string
	for _, m := range s.Messages() {
		types, keys = append(types, m.EventType), append(keys, string(m.Key))
	}
	if want := []string{
		"com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked",
	}; !reflect.DeepEqual(types, want) || keys[1] != "A1" || keys[2] != "A1" {
		t.Fatalf("types %v keys %v", types, keys)
	}
	if err := s.Append(context.Background(), granted, calendar.ShiftScheduled{}); err == nil || len(s.Appended()) != 3 || len(s.Messages()) != 3 {
		t.Fatalf("an unencodable event must fail the append and record nothing: %v, %d events, %d messages", err, len(s.Appended()), len(s.Messages()))
	}
}

// A profile saved in a unit of work that fails is gone, and one saved in a unit that commits stays.
func TestProfilesRollBackWithTheUnitOfWork(t *testing.T) {
	s := memory.NewStore()
	p, err := profile.Register(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), "A1", profile.Contract{HomeSite: "WH1", Employment: profile.Employee})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err = s.Do(context.Background(), func(ctx context.Context) error {
		if err := s.Profiles().Save(ctx, p, 0); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if _, err := s.Profiles().Get(context.Background(), "A1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back profile is stored: %v", err)
	}
}
