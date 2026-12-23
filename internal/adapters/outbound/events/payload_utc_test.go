package events_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The payload carries the name as it was granted (case and non-ASCII kept) and the instant in UTC, whatever
// zone the clock of the process reads in.
func TestTheQualificationPayloadKeepsTheNameAndTheInstantInUTC(t *testing.T) {
	at := time.Date(2026, 12, 1, 18, 30, 0, 123456000, time.FixedZone("far", 5*3600+1800))
	name := "Forklift-Ünï"
	granted := profile.QualificationGranted{AssociateId: associateID, Qualification: shared.QualificationName(name), ValidFrom: day(t, "2026-12-01"), Version: 2, OccurredAt: at}
	revoked := profile.QualificationRevoked{AssociateId: associateID, Qualification: shared.QualificationName(name), Version: 3, OccurredAt: at}
	for _, ev := range []profile.Event{granted, revoked} {
		m, err := fixedEncoder().Encode(context.Background(), ev)
		check(t, err)
		var env struct {
			Time string
			Data map[string]any
		}
		check(t, json.Unmarshal(m.Value, &env))
		if env.Data["qualification"] != name || env.Data["occurred_at"] != "2026-12-01T13:00:00.123456Z" {
			t.Errorf("%T: qualification %q occurred_at %q, want %q and 2026-12-01T13:00:00.123456Z", ev, env.Data["qualification"], env.Data["occurred_at"], name)
		}
		if env.Time != "2026-12-01T13:00:00.123456Z" {
			t.Errorf("%T: time = %q", ev, env.Time)
		}
		if _, has := env.Data["valid_from"]; has == (reflect.TypeOf(ev) == reflect.TypeOf(revoked)) {
			t.Errorf("%T: valid_from present = %v", ev, has)
		}
	}
}
