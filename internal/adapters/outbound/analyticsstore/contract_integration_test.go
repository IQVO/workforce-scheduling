//go:build integration

package analyticsstore_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

// The Postgres adapter satisfies the same contract as the in-memory twin: claims, version order, windows, byte order, paging
// and the summary equal to the sum of the rows.
func TestThePostgresKPIStoreSatisfiesTheKPIContract(t *testing.T) {
	repocontract.RunKPIContract(t, func(t *testing.T) repocontract.KPIEnv {
		db := newAnalyticalDB(t)
		return repocontract.KPIEnv{Projection: analyticsstore.NewProjection(db.writer), Reader: analyticsstore.NewReader(db.reader)}
	})
}
