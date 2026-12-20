package repocontract

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// The listing orders by the LOCAL date first: a shift dated the 22nd that starts at an earlier
// instant (+14:00) still sorts after one dated the 21st. Paging across them must not skip either.
func orderDateBeforeInstant(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Shifts.Save(ctx, declared(t, 1, "A", "2026-12-22T01:00:00+14:00", "2026-12-22T09:00:00+14:00"), 0)) // 2026-12-21T11:00Z
	must(t, e.Shifts.Save(ctx, declared(t, 2, "B", "2026-12-21T22:00:00Z", "2026-12-22T06:00:00Z"), 0))
	for _, limit := range []int{1, 2, 10} {
		if got := pageAll(t, e, repository.ShiftFilter{Site: site, Limit: limit}); !reflect.DeepEqual(got, idsOf(2, 1)) {
			t.Fatalf("limit %d served %v, want %v", limit, got, idsOf(2, 1))
		}
	}
}

// Within one local date the order is the instant, not the wall-clock reading: 05:00 at +05:30 is
// the 20th 23:30Z, before 02:00Z.
func orderInstantNotWallClock(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Shifts.Save(ctx, declared(t, 1, "A", "2026-12-21T02:00:00Z", "2026-12-21T10:00:00Z"), 0))
	must(t, e.Shifts.Save(ctx, declared(t, 2, "B", "2026-12-21T05:00:00+05:30", "2026-12-21T13:00:00+05:30"), 0))
	for _, limit := range []int{1, 5} {
		if got := pageAll(t, e, repository.ShiftFilter{Site: site, Limit: limit}); !reflect.DeepEqual(got, idsOf(2, 1)) {
			t.Fatalf("limit %d served %v, want %v", limit, got, idsOf(2, 1))
		}
	}
}
