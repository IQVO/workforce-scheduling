// Package discard holds the event sink of this change: it takes the domain events a unit of work
// raised and drops them.
//
// It is a TEMPORARY adapter. The transactional outbox (ADR 0008) replaces it in the next change; until
// then no domain event is published and nothing consumes one. The binary wires it by name so the
// gap is visible in the composition root rather than hidden in a default.
package discard

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// EventSink is a ports.EventSink that publishes nothing.
type EventSink struct{}

var _ ports.EventSink = EventSink{}

// Append drops the events.
func (EventSink) Append(context.Context, ...calendar.Event) error { return nil }
