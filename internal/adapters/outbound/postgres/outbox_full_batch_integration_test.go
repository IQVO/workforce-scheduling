//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

// A pass that filled its batch is followed at once by another: three rows of three keys, batch size one and an
// interval of one hour are all published within seconds.
func TestAFullBatchIsFollowedAtOnceByAnotherPass(t *testing.T) {
	pool := newLeakSafePool(t)
	for i := 1; i <= 3; i++ {
		insertRow(t, pool, tagN("k", i), tagN("r", i))
	}
	sink := &scriptedSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = newRelay(pool, sink, postgres.WithBatchSize(1), postgres.WithInterval(time.Hour)).Run(ctx)
		close(done)
	}()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(sink.tags()) < 3 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := sink.tags(); len(got) != 3 {
		t.Fatalf("sent %v within five seconds, want all three rows: a full batch must not wait the interval", got)
	}
}
