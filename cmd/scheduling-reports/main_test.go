package main

import (
	"context"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
)

// The process refuses to start without the analytical database, before a pool is opened or a listener bound.
func TestRunRefusesAnEnvironmentWithoutTheAnalyticalDatabase(t *testing.T) {
	bound := false
	err := runWith(context.Background(), env(map[string]string{"HTTP_ADDR": "127.0.0.1:0"}), func(string) { bound = true }, system.Clock{})
	if err == nil || bound || !strings.Contains(err.Error(), "ANALYTICS_DATABASE_URL") {
		t.Fatalf("runWith = %v (listener bound: %v), want a refusal naming ANALYTICS_DATABASE_URL", err, bound)
	}
}
