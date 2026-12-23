package telemetry_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

func TestTheOutboxCountersAreExposedAndAdd(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"published_total", "failed_total", "purged_rows_total", "relay_passes_total", "purge_passes_total"} {
		if got := scrape(t, m); !strings.Contains(got, "workforce_scheduling_outbox_"+name+" 0\n") {
			t.Fatalf("outbox_%s is not exposed at zero:\n%.600s", name, got)
		}
	}
	m.OutboxPublished(3)
	m.OutboxPublished(4)
	m.OutboxFailed()
	m.OutboxFailed()
	m.OutboxPurged(500)
	m.OutboxPurged(5)
	m.OutboxRelayPass()
	m.OutboxRelayPass()
	m.OutboxRelayPass()
	m.OutboxPurgePass()
	got := scrape(t, m)
	for _, want := range []string{
		"workforce_scheduling_outbox_published_total 7\n", "workforce_scheduling_outbox_failed_total 2\n", "workforce_scheduling_outbox_purged_rows_total 505\n",
		"workforce_scheduling_outbox_relay_passes_total 3\n", "workforce_scheduling_outbox_purge_passes_total 1\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("scrape lacks %q:\n%.800s", want, got)
		}
	}
}

func TestTheBacklogGaugesAreReadAtEveryScrape(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	b := telemetry.Backlog{Pending: 4, Parked: 1, OldestAge: 90 * time.Second}
	if err := m.WatchOutbox(func(context.Context) (telemetry.Backlog, error) { return b, nil }); err != nil {
		t.Fatal(err)
	}
	got := scrape(t, m)
	for _, want := range []string{
		"workforce_scheduling_outbox_pending 4\n", "workforce_scheduling_outbox_parked 1\n", "workforce_scheduling_outbox_oldest_unpublished_age_seconds 90\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("scrape lacks %q:\n%.1000s", want, got)
		}
	}
	b = telemetry.Backlog{}
	got = scrape(t, m)
	for _, want := range []string{
		"workforce_scheduling_outbox_pending 0\n", "workforce_scheduling_outbox_parked 0\n", "workforce_scheduling_outbox_oldest_unpublished_age_seconds 0\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("gauges after the backlog drained lack %q:\n%.1000s", want, got)
		}
	}
}

// A backlog that cannot be read exposes no gauge, and every other metric keeps answering.
func TestAFailingBacklogReadLeavesTheGaugesOutAndTheScrapeAlive(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WatchOutbox(func(context.Context) (telemetry.Backlog, error) {
		return telemetry.Backlog{Pending: 9, Parked: 9, OldestAge: time.Hour}, errors.New("db down")
	}); err != nil {
		t.Fatal(err)
	}
	got := scrape(t, m)
	if strings.Contains(got, "workforce_scheduling_outbox_pending") || strings.Contains(got, "workforce_scheduling_outbox_parked") ||
		!strings.Contains(got, "workforce_scheduling_outbox_published_total") {
		t.Fatalf("scrape:\n%.800s", got)
	}
}
