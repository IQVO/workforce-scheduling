package composition_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// NewUseCases hands both binaries every use case and the idempotency guard. A field left out would be a nil the binary
// finds out about when a tool or a route is called, so each one of them is checked here, with a pool that connects to
// nothing (pgxpool dials lazily: no database is needed to build the use cases).
func TestEveryFieldOfTheUseCasesIsWired(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody:nothing@127.0.0.1:1/none?sslmode=disable")
	if err != nil {
		t.Fatalf("build a lazy pool: %v", err)
	}
	t.Cleanup(pool.Close)
	uc := composition.NewUseCases(pool, adherence.DefaultConfig(), system.Clock{})
	v := reflect.ValueOf(uc)
	if v.NumField() < 8 {
		t.Fatalf("UseCases has %d fields: the sensor reads a different struct than the one the binaries use", v.NumField())
	}
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).IsNil() {
			t.Errorf("UseCases.%s is nil: a binary that calls it would panic", v.Type().Field(i).Name)
		}
	}
}
