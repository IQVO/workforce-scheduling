//go:build integration

package analyticsstore_test

import (
	"os"
	"testing"

	// Every test of this package boots its own analytical database through internal/testing/pgtest; the testcontainers module
	// imported here is the package's anchor for the TestPostgresIntegrationTestsUseTestcontainers sensor.
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pgtest.Shutdown()
	os.Exit(code)
}
