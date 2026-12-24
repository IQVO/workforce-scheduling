//go:build integration

package main

import (
	"os"
	"testing"

	// Every Postgres-touching integration test of this package boots its database through internal/testing/pgtest, and
	// every one that reads the topic gets a real broker through internal/testing/kafkatest: the testcontainers modules
	// imported here are the package's anchor for the TestPostgresIntegrationTestsUseTestcontainers and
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
