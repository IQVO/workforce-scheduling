package ports

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// KPIProjection is the write side of the KPI projection, held by the analytics projector alone. Apply claims the CloudEvents
// id of the event and applies its fact in ONE unit of work: a redelivery of an id already claimed is a no-op (applied false),
// a fact whose version is not above the one held for its key changes nothing, and a failure rolls the claim back so the
// redelivery is applied again. A write the store refuses because of the data wraps ErrStoreRejected.
type KPIProjection interface {
	Apply(ctx context.Context, ev repository.KPIEvent, fact kpi.Fact) (applied bool, err error)
}

// KPIReader is the read side of the projection, held by the reports process over a read-only connection. Every list is
// ordered by the bytes of its key and keyset paged from f.After for at most f.Limit rows; Summary is the sums of the same
// rows over the window. Nothing it returns names an associate.
type KPIReader interface {
	Coverage(ctx context.Context, f repository.KPIFilter) ([]kpi.CoverageRow, error)
	Stability(ctx context.Context, f repository.KPIFilter) ([]kpi.StabilityRow, error)
	Adherence(ctx context.Context, f repository.KPIFilter) ([]kpi.AdherenceRow, error)
	Flex(ctx context.Context, f repository.KPIFilter) ([]kpi.FlexRow, error)
	// Summary sums every KPI of f.Site over f.Window (f.After and f.Limit are not read).
	Summary(ctx context.Context, f repository.KPIFilter) (kpi.Summary, error)
	// LastEvent is the time of the most recent event applied; false while none was.
	LastEvent(ctx context.Context) (time.Time, bool, error)
}
