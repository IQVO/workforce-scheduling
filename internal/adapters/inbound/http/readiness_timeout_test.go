package http_test

import (
	"context"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
)

// One round of dependency checks is bounded by its timeout: a Postgres that never answers makes
// /readyz not ready, it does not hang the probe.
func TestAHangingDependencyCheckIsBoundedByTheReadinessTimeout(t *testing.T) {
	g := inboundhttp.NewReadiness(time.Hour, 50*time.Millisecond, inboundhttp.Dependency{
		Name:  "postgres",
		Check: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	})
	done := make(chan []string, 1)
	go func() { done <- g.Failing(context.Background()) }()
	select {
	case failing := <-done:
		if len(failing) != 1 || failing[0] != "postgres" {
			t.Fatalf("failing = %v", failing)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Failing did not return: the check timeout is not applied")
	}
}
