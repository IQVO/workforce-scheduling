package memory_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

func TestMemoryStoreSatisfiesTheRepositoryContract(t *testing.T) {
	repocontract.Run(t, func(t *testing.T) repocontract.Env {
		s := memory.NewStore()
		return repocontract.Env{
			Patterns: s.Patterns(), Shifts: s.Shifts(), UoW: s, Events: s, Idempotency: s.Idempotency(),
			Recorded: func(*testing.T) []string { return s.EventNames() },
		}
	})
}
