package postgres_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

func TestMigrationsURLPrefersTheDirectURL(t *testing.T) {
	if got := postgres.MigrationsURL("pooled", "direct"); got != "direct" {
		t.Fatalf("MigrationsURL with a direct URL = %q, want direct", got)
	}
	if got := postgres.MigrationsURL("pooled", ""); got != "pooled" {
		t.Fatalf("MigrationsURL without a direct URL = %q, want pooled", got)
	}
}
