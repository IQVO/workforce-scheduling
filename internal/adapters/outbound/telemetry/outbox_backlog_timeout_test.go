package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

// A backlog read that never returns must not hang the scrape: it is cut at the read deadline and /metrics answers.
func TestABacklogReadThatNeverReturnsDoesNotHangTheScrape(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WatchOutbox(func(ctx context.Context) (telemetry.Backlog, error) {
		<-ctx.Done()
		return telemetry.Backlog{}, ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- scrape(t, m) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the scrape was still waiting for the backlog read after five seconds")
	}
}
