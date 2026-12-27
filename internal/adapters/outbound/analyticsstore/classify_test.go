package analyticsstore

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
)

// A refusal of the data itself (SQLSTATE class 22 or 23) is one no retry can fix; every other failure is the environment's.
func TestClassifyTellsTheDatasRefusalFromTheEnvironmentsFailure(t *testing.T) {
	for code, rejected := range map[string]bool{
		"22001": true, "22021": true, "23502": true, "23505": true, "23514": true,
		"40001": false, "57014": false, "08006": false, "53300": false, "25006": false, "42P01": false, "2": false,
	} {
		err := classify(fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code}))
		if got := errors.Is(err, ports.ErrStoreRejected); got != rejected {
			t.Errorf("SQLSTATE %s: rejected = %v, want %v", code, got, rejected)
		}
	}
	plain := errors.New("connection reset by peer")
	if classify(plain) != plain {
		t.Error("an error that is not a database error is returned as it is")
	}
}

func TestMigrationsURLNamesItsOwnTable(t *testing.T) {
	got, err := MigrationsURL("postgres://u:p@h:5432/analytics?sslmode=disable")
	if err != nil || got != "postgres://u:p@h:5432/analytics?sslmode=disable&x-migrations-table=kpi_schema_migrations" {
		t.Fatalf("MigrationsURL = %q, %v", got, err)
	}
	if _, err := MigrationsURL("://nope"); err == nil {
		t.Error("a malformed url is refused")
	}
}
