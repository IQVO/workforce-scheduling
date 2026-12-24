package availability_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
)

func TestNoTimeOffBlocksNobodyEver(t *testing.T) {
	from := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	got, err := availability.NoTimeOff{}.Blocked(context.Background(), "A1", from, from.Add(8*time.Hour))
	if err != nil || len(got) != 0 {
		t.Fatalf("Blocked = %v, %v; want no window and no error", got, err)
	}
}
