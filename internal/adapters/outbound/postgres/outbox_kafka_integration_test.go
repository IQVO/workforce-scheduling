//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// wireRow is the value of the rows these tests write: the key and the sequence number of the event of
// that key, so a test can read the order back from the topic.
type wireRow struct {
	ID  string `json:"id"`
	Key string `json:"key"`
	Seq int    `json:"seq"`
}

func putWireRow(t *testing.T, pool *pgxpool.Pool, topic, key string, seq int) {
	t.Helper()
	val, err := json.Marshal(wireRow{ID: fmt.Sprintf("%s-%d", key, seq), Key: key, Seq: seq})
	if err != nil {
		t.Fatal(err)
	}
	insertValueRow(t, pool, topic, key, fmt.Sprintf("%s-%d", key, seq), val)
}

func decodeWire(t *testing.T, m kafkatest.Message) wireRow {
	t.Helper()
	var r wireRow
	if err := json.Unmarshal(m.Value, &r); err != nil {
		t.Fatalf("value %s: %v", m.Value, err)
	}
	if m.Key != r.Key {
		t.Fatalf("Kafka key %q differs from the key in the value %q", m.Key, r.Key)
	}
	return r
}

// Three relays drain one outbox into a topic of three partitions: every message arrives once, and the
// events of one key sit on one partition in the order they were written. The other ordering tests read
// a single partition; this is the one that proves the hash of the key and the claim gate together.
func TestThreeRelaysKeepThePerKeyOrderOnAThreePartitionTopic(t *testing.T) {
	const keys, perKey, partitions = 40, 5, 3
	dsn := pgtest.URL(t)
	topic := fmt.Sprintf("ordering.%d", time.Now().UnixNano())
	kafkatest.CreateTopicWithPartitions(t, topic, partitions)
	seed := pgtest.Open(t, dsn)
	// The events of a key are written side by side, so the batch one relay claims and the batch another
	// claims at the same moment would both hold events of the same key were it not for the claim gate.
	for k := 0; k < keys; k++ {
		for seq := 1; seq <= perKey; seq++ {
			putWireRow(t, seed, topic, fmt.Sprintf("shift-%02d", k), seq)
		}
	}
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	for range 3 {
		sink := outboundkafka.NewSink(kafkatest.Brokers(t))
		relay := postgres.NewOutboxRelay(pgtest.Open(t, dsn), sink, nil,
			postgres.WithBatchSize(7), postgres.WithInterval(10*time.Millisecond), postgres.WithMaxAttempts(0))
		wg.Add(1)
		go func() { defer wg.Done(); _ = relay.Run(ctx) }()
	}
	pool := seed
	eventuallyWithin(t, "the three relays to drain the outbox", 90*time.Second, func() bool { return unpublished(t, pool) == 0 })
	cancel()
	wg.Wait()

	placed := kafkatest.ReadAll(t, topic, partitions, 30*time.Second)
	if len(placed) != keys*perKey {
		t.Fatalf("messages on the topic = %d, want %d: each exactly once", len(placed), keys*perKey)
	}
	byKey := map[string][]struct {
		partition int
		offset    int64
		seq       int
	}{}
	for _, p := range placed {
		r := decodeWire(t, p.Message)
		byKey[r.Key] = append(byKey[r.Key], struct {
			partition int
			offset    int64
			seq       int
		}{p.Partition, p.Offset, r.Seq})
	}
	used := map[int]bool{}
	for key, rs := range byKey {
		sort.Slice(rs, func(i, j int) bool { return rs[i].offset < rs[j].offset })
		for i, r := range rs {
			if r.partition != rs[0].partition || r.seq != i+1 {
				t.Fatalf("key %s: position %d holds event %d on partition %d (the first was on %d): %+v", key, i, r.seq, r.partition, rs[0].partition, rs)
			}
		}
		used[rs[0].partition] = true
	}
	if len(byKey) != keys || len(used) < 2 {
		t.Fatalf("%d keys on %d partitions: the keys should spread over the partitions", len(byKey), len(used))
	}
}

// crashAfter is how many sends the helper process makes before it dies.
const crashAfter = 3

// A relay that dies between a send and its mark leaves the whole claimed batch unpublished (the claim
// transaction dies with the process), so the next relay sends it all again: up to OUTBOX_BATCH_SIZE
// duplicates, every one with the same CloudEvents id as the first copy. That bound is the reason
// consumers dedupe on the id.
func TestACrashRepublishesTheClaimedBatchWithTheSameIds(t *testing.T) {
	const batch = 8
	dsn := pgtest.URL(t)
	topic := kafkatest.Topic(t, "crash")
	pool := pgtest.Open(t, dsn)
	for k := 0; k < batch; k++ {
		putWireRow(t, pool, topic, fmt.Sprintf("shift-%02d", k), 1)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRelayThatCrashes$", "-test.v")
	cmd.Env = append(os.Environ(), "RELAY_CRASH_CHILD=1", "RELAY_CRASH_DSN="+dsn, "RELAY_CRASH_BROKERS="+strings.Join(kafkatest.Brokers(t), ","),
		fmt.Sprintf("RELAY_CRASH_BATCH=%d", batch))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 9 {
		t.Fatalf("the helper exited with %v, want status 9 (killed after send %d)\n%s", err, crashAfter, out.String())
	}
	if n := unpublished(t, pool); n != batch {
		t.Fatalf("rows unpublished after the crash = %d, want the whole batch of %d: the marks died with the claim", n, batch)
	}
	relay := postgres.NewOutboxRelay(pool, outboundkafka.NewSink(kafkatest.Brokers(t)), nil, postgres.WithBatchSize(batch), postgres.WithMaxAttempts(0))
	eventuallyWithin(t, "the next relay to publish the whole batch", 30*time.Second, func() bool {
		if _, err := relay.RelayOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		return unpublished(t, pool) == 0
	})

	placed := kafkatest.ReadAll(t, topic, 1, 30*time.Second)
	copies := map[string]int{}
	for _, p := range placed {
		copies[decodeWire(t, p.Message).ID]++
	}
	duplicates := 0
	for id, n := range copies {
		if n > 1 {
			duplicates += n - 1
		}
		if n > 2 {
			t.Errorf("event %s was sent %d times", id, n)
		}
	}
	if len(copies) != batch || duplicates != crashAfter || len(placed) != batch+crashAfter {
		t.Fatalf("%d messages, %d distinct ids, %d duplicates; want %d, %d and %d (the %d sends made before the crash)",
			len(placed), len(copies), duplicates, batch+crashAfter, batch, crashAfter, crashAfter)
	}
	if duplicates > batch {
		t.Fatalf("a crash repeated %d messages, more than the batch size %d", duplicates, batch)
	}
}

// crashingSink dies like a killed process right after its Nth successful send.
type crashingSink struct {
	inner *outboundkafka.Sink
	n     int
}

func (c *crashingSink) Send(ctx context.Context, m events.Message) error {
	if err := c.inner.Send(ctx, m); err != nil {
		return err
	}
	if c.n++; c.n == crashAfter {
		os.Exit(9)
	}
	return nil
}

// TestHelperRelayThatCrashes is the child process of TestACrashRepublishesTheClaimedBatch...; run
// alone it does nothing.
func TestHelperRelayThatCrashes(t *testing.T) {
	if os.Getenv("RELAY_CRASH_CHILD") != "1" {
		t.Skip("helper process of the crash test")
	}
	var batch int
	if _, err := fmt.Sscan(os.Getenv("RELAY_CRASH_BATCH"), &batch); err != nil {
		t.Fatal(err)
	}
	sink := &crashingSink{inner: outboundkafka.NewSink(strings.Split(os.Getenv("RELAY_CRASH_BROKERS"), ","))}
	relay := postgres.NewOutboxRelay(pgtest.Open(t, os.Getenv("RELAY_CRASH_DSN")), sink, nil, postgres.WithBatchSize(batch), postgres.WithMaxAttempts(0))
	_, _ = relay.RelayOnce(context.Background())
}
