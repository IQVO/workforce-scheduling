package repocontract

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// The qualification events of a work profile leave through the same outbox as the events of a shift: one
// message each, keyed by the associate, in the order they were raised, and only when the unit of work that
// raised them commits.

// raiseQualificationEvents registers the profile of the n-th associate and grants, renews and revokes
// qualifications on it, saving it over the version it loaded each time, as a use case does. It returns
// the profile and the events raised (a grant, a renewal and a revoke), pulled once.
func raiseQualificationEvents(ctx context.Context, t *testing.T, e Env) (*profile.WorkProfile, []profile.Event) {
	t.Helper()
	p := newProfile(t, profileAssociate(1), site, "")
	must(t, e.Profiles.Save(ctx, p, 0))
	var raised []profile.Event
	for _, step := range []func(){
		func() { grantQualification(t, p, "forklift", "2026-12-01", "2027-06-30") },
		func() { grantQualification(t, p, "forklift", "2026-12-01", "2027-12-31") },
		func() { must(t, p.RevokeQualification(created, "forklift")) },
	} {
		loaded := int64(p.Version())
		step()
		must(t, e.Profiles.Save(ctx, p, loaded))
		raised = append(raised, p.PullEvents()...)
	}
	return p, raised
}

func asEvents(evs []profile.Event) []calendar.Event {
	out := make([]calendar.Event, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev)
	}
	return out
}

// The messages of the qualification events are keyed by the associate, typed `associate.<Event>`, carry the
// version the command produced, and follow the order of the commands.
func outboxProfileMessages(t *testing.T, e Env) {
	var p *profile.WorkProfile
	must(t, e.UoW.Do(context.Background(), func(ctx context.Context) error {
		var raised []profile.Event
		p, raised = raiseQualificationEvents(ctx, t, e)
		return e.Events.Append(ctx, asEvents(raised)...)
	}))
	msgs := e.Messages(t)
	want := []string{
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked",
	}
	var got []string
	for i, m := range msgs {
		got = append(got, m.EventType)
		if m.Topic != events.TopicEvents || string(m.Key) != p.AssociateId().String() {
			t.Fatalf("message %d: topic %q key %q, want the integration topic keyed by the associate", i, m.Topic, m.Key)
		}
		ev, err := cloudevents.Decode(m.Value)
		if err != nil || ev.Subject() != p.AssociateId().String() || ev.ID() != m.EventID {
			t.Fatalf("message %d: %v, subject %q id %q (row %q)", i, err, ev.Subject(), ev.ID(), m.EventID)
		}
		var data struct {
			Version int64 `json:"version"`
		}
		if err := json.Unmarshal(ev.Data(), &data); err != nil || data.Version != int64(i)+2 {
			t.Fatalf("message %d: data %s (%v), want version %d", i, ev.Data(), err, i+2)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %v, want %v", got, want)
	}
}

// A unit of work that fails after saving the profile and appending its events leaves neither the profile
// nor a message: an event row exists if and only if its unit of work commits.
func outboxProfileRollbackLeavesNothing(t *testing.T, e Env) {
	err := e.UoW.Do(context.Background(), func(ctx context.Context) error {
		_, raised := raiseQualificationEvents(ctx, t, e)
		must(t, e.Events.Append(ctx, asEvents(raised)...))
		return errors.New("boom")
	})
	if err == nil {
		t.Fatal("the unit of work did not fail")
	}
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("messages after a rollback = %d", len(got))
	}
	if _, err := e.Profiles.Get(context.Background(), profileAssociate(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back profile is stored: %v", err)
	}
}
