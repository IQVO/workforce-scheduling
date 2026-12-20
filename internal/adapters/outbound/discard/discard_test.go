package discard_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/discard"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

func TestAppendAcceptsEventsAndKeepsNothing(t *testing.T) {
	var sink discard.EventSink
	if err := sink.Append(context.Background()); err != nil {
		t.Fatalf("append of nothing: %v", err)
	}
	if err := sink.Append(context.Background(), calendar.ShiftScheduled{}, calendar.ShiftCancelled{}); err != nil {
		t.Fatalf("append: %v", err)
	}
}
