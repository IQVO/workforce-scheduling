package schedule_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func agentInitiator(t *testing.T) shared.Initiator {
	t.Helper()
	by, err := shared.NewInitiator(shared.ViaMCP, "planner-7")
	if err != nil {
		t.Fatal(err)
	}
	return by
}

func publishedBy(t *testing.T, by *shared.Initiator) []schedule.Event {
	t.Helper()
	w := newWorld(t)
	a := w.person("A1")
	s1 := w.shift("2026-12-21", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(schedule.Assignment{Associate: a, Shift: s1}, w.facts, t0))
	s.PullEvents()
	at := t0.Add(2 * time.Hour)
	if by == nil {
		must(t, s.Publish(w.facts, at))
	} else {
		must(t, s.PublishBy(w.facts, at, *by))
	}
	return s.PullEvents()
}

func TestPublishByStampsTheInitiatorOnThePublicationAndOnNothingElse(t *testing.T) {
	by := agentInitiator(t)
	evs := publishedBy(t, &by)
	if len(evs) != 2 {
		t.Fatalf("%d events: %v", len(evs), evs)
	}
	if got := evs[0].(schedule.SchedulePublished).InitiatedBy; got != by {
		t.Fatalf("SchedulePublished.InitiatedBy = %+v, want %+v", got, by)
	}
	if _, ok := evs[1].(schedule.AssociateScheduled); !ok {
		t.Fatalf("second event %T", evs[1])
	}
}

func TestPublishAndPublishByTheZeroInitiatorStampNothing(t *testing.T) {
	zero := shared.Initiator{}
	for name, evs := range map[string][]schedule.Event{"Publish": publishedBy(t, nil), "PublishBy(zero)": publishedBy(t, &zero)} {
		if got := evs[0].(schedule.SchedulePublished).InitiatedBy; !got.IsZero() {
			t.Errorf("%s stamped %+v", name, got)
		}
	}
}

func TestARefusedPublishByRaisesAndStampsNothing(t *testing.T) {
	w := newWorld(t)
	s := w.open()
	must(t, s.Publish(w.facts, t0))
	s.PullEvents()
	err := s.PublishBy(w.facts, t0.Add(time.Hour), agentInitiator(t))
	if !errors.Is(err, schedule.ErrAlreadyPublished) || len(s.PullEvents()) != 0 {
		t.Fatalf("second publication: err %v", err)
	}
	if err := w.open().PublishBy(w.facts, time.Time{}, agentInitiator(t)); !errors.Is(err, schedule.ErrInvalidInstant) {
		t.Fatalf("zero instant: %v", err)
	}
}
