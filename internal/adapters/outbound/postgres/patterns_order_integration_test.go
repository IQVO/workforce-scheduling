//go:build integration

package postgres_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Patterns list by shift code, whatever the order they were stored in and whatever their names
// say: the contract stores equal names, which an index scan on the key would hide.
func TestPatternsListByCodeWhateverTheirNamesAndInsertOrder(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewPatternRepo(pgtest.NewPool(t))
	for _, p := range []struct{ code, name string }{{"Z", "first by name"}, {"M", "second by name"}, {"A", "third by name"}} {
		pattern, err := calendar.NewShiftPattern("WH1", shared.ShiftCode(p.code), calendar.PatternDefinition{
			Name: p.name, Zone: "UTC", Weekdays: []time.Weekday{time.Monday}, Start: shared.TimeOfDay{Hour: 6}, End: shared.TimeOfDay{Hour: 14},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.Save(ctx, pattern, 0); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.ListBySite(ctx, "WH1", true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, p.Code().String())
	}
	if want := []string{"A", "M", "Z"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ListBySite = %v, want %v", got, want)
	}
}
