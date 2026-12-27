package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

var errBrokerDown = errors.New("kafka: broker not available")

// A rebalance (error 27) of a fetch is a pause: the loop carries on and the messages after it are applied.
func TestAConsumerGroupRebalanceOnAFetchIsRiddenOut(t *testing.T) {
	h := newKPIHarness(t)
	err := h.run(
		fetchStep{err: segmentio.RebalanceInProgress},
		fetchStep{err: segmentio.RebalanceInProgress},
		fetchStep{msg: kpiMsg(golden(t, "shift_scheduled"))},
		fetchStep{err: segmentio.RebalanceInProgress},
		fetchStep{msg: kpiMsg(golden(t, "coverage_evaluated_partial"))},
	)
	if err != nil {
		t.Fatalf("Run = %v: a rebalance ended the consumer", err)
	}
	if h.observer.count(usecases.OutcomeApplied) != 2 || h.committed() != 2 {
		t.Fatalf("applied %d, committed %d; want 2 and 2", h.observer.count(usecases.OutcomeApplied), h.committed())
	}
	if n := strings.Count(h.logs.String(), "consumer group is rebalancing, carrying on"); n != 3 {
		t.Errorf("the rebalance was logged %d times, want 3 (one WARN each)", n)
	}
}

// A rebalance that refuses a commit leaves the message uncommitted; the redelivery is a duplicate and applies nothing twice.
func TestAConsumerGroupRebalanceOnACommitIsRiddenOutAndTheRedeliveryIsAbsorbed(t *testing.T) {
	h := newKPIHarness(t)
	h.reader.commitErrs = []error{segmentio.RebalanceInProgress}
	m := kpiMsg(golden(t, "shift_scheduled"))
	err := h.run(fetchStep{msg: m}, fetchStep{msg: m}) // the broker redelivers what it never saw committed
	if err != nil {
		t.Fatalf("Run = %v: a rebalance on a commit ended the consumer", err)
	}
	if h.observer.count(usecases.OutcomeApplied) != 1 || h.observer.count(usecases.OutcomeDuplicate) != 1 || h.committed() != 1 {
		t.Fatalf("outcomes %v, committed %d; want one applied, one duplicate, one commit", h.observer.outcomes, h.committed())
	}
}

// Anything but a rebalance still ends the loop with the error, so the process exits and the pod restarts.
func TestAnyOtherFailureOfAFetchOrACommitStillEndsTheLoop(t *testing.T) {
	h := newKPIHarness(t)
	if err := h.run(fetchStep{err: errBrokerDown}); !errors.Is(err, errBrokerDown) {
		t.Errorf("a failed fetch ended Run with %v, want the error", err)
	}
	h = newKPIHarness(t)
	h.reader.commitErrs = []error{errBrokerDown}
	if err := h.run(fetchStep{msg: kpiMsg(golden(t, "shift_scheduled"))}); !errors.Is(err, errBrokerDown) {
		t.Errorf("a failed commit ended Run with %v, want the error", err)
	}
}

func TestOnlyARebalanceIsRiddenOut(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx := context.Background()
	if !rideOutRebalance(ctx, logger, "t", opFetch, segmentio.RebalanceInProgress) || !rideOutRebalance(ctx, nil, "t", opCommit, segmentio.RebalanceInProgress) {
		t.Error("a rebalance is ridden out, with a logger or without")
	}
	for _, err := range []error{nil, errBrokerDown, context.Canceled, segmentio.NotLeaderForPartition} {
		if rideOutRebalance(ctx, logger, "t", opFetch, err) {
			t.Errorf("%v is not a rebalance", err)
		}
	}
	if strings.Contains(logs.String(), "offset") || strings.Contains(logs.String(), "payload") {
		t.Errorf("the rebalance line names more than the topic and the operation: %s", logs.String())
	}
}
