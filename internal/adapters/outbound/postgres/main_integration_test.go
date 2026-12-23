//go:build integration

package postgres_test

import (
	"os"
	"testing"
	"time"

	// Every Postgres test in this package boots its own database through
	// internal/testing/pgtest, and the relay tests that need a broker get one through
	// internal/testing/kafkatest; the testcontainers modules imported here are the package's shared
	// anchor for the TestPostgresIntegrationTestsUseTestcontainers and
	// TestKafkaIntegrationTestsUseTestcontainers sensors.
	_ "github.com/testcontainers/testcontainers-go/modules/kafka"
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// processZone is the zone every test of this package runs in. It is set once, here, before any goroutine
// exists: time.Local is a package-level variable that pgx's background goroutines read, so a test that
// assigned it would race with them. pgx reads a timestamptz in time.Local, so a non-UTC zone is what makes
// "the repository hands out UTC instants" observable (TestInstantsComeBackInUTC).
var processZone = time.FixedZone("far", 5*3600+1800)

func TestMain(m *testing.M) {
	time.Local = processZone
	code := m.Run()
	kafkatest.Shutdown()
	pgtest.Shutdown()
	os.Exit(code)
}
