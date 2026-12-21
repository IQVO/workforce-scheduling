//go:build integration

package http_test

import (
	"os"
	"testing"

	// Every Postgres-backed test of this package boots its database through internal/testing/pgtest,
	// which drives the testcontainers postgres module imported here: the package's shared anchor for
	// the TestPostgresIntegrationTestsUseTestcontainers sensor.
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pgtest.Shutdown()
	os.Exit(code)
}
