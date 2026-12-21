//go:build integration

package postgres_test

import (
	"os"
	"testing"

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

func TestMain(m *testing.M) {
	code := m.Run()
	kafkatest.Shutdown()
	pgtest.Shutdown()
	os.Exit(code)
}
