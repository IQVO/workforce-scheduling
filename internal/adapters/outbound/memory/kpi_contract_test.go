package memory_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

func TestTheMemoryKPIStoreSatisfiesTheKPIContract(t *testing.T) {
	repocontract.RunKPIContract(t, func(*testing.T) repocontract.KPIEnv {
		s := memory.NewKPIStore()
		return repocontract.KPIEnv{Projection: s, Reader: s}
	})
}
