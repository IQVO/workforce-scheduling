package postgres_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

// The wait after a failed pass doubles with every consecutive failure, starting from the interval,
// and stops growing at MaxRelayBackoff.
func TestBackoffDoublesFromTheIntervalAndIsCapped(t *testing.T) {
	const base = 500 * time.Millisecond
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{1, base}, {2, time.Second}, {3, 2 * time.Second}, {4, 4 * time.Second}, {5, 8 * time.Second},
		{6, 16 * time.Second}, {7, 30 * time.Second}, {8, 30 * time.Second}, {50, 30 * time.Second},
	}
	for _, c := range cases {
		if got := postgres.Backoff(base, c.failures); got != c.want {
			t.Errorf("Backoff(%v, %d) = %v, want %v", base, c.failures, got, c.want)
		}
	}
	if got := postgres.Backoff(time.Minute, 1); got != postgres.MaxRelayBackoff {
		t.Errorf("an interval above the cap waits %v, want the cap %v", got, postgres.MaxRelayBackoff)
	}
	if postgres.MaxRelayBackoff != 30*time.Second {
		t.Errorf("MaxRelayBackoff = %v", postgres.MaxRelayBackoff)
	}
}
