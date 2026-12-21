//go:build integration

// Package kafkatest boots ONE real Kafka broker through testcontainers per
// test binary. It never reads KAFKA_BROKERS, never hardcodes a broker
// address and never skips: a missing Docker is a test failure (fleet rule,
// TestKafkaIntegrationTestsUseTestcontainers).
package kafkatest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mobycontainer "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	kafkago "github.com/segmentio/kafka-go"
	"github.com/testcontainers/testcontainers-go"
	tckafka "github.com/testcontainers/testcontainers-go/modules/kafka"
)

var (
	once      sync.Once
	container *tckafka.KafkaContainer
	brokers   []string
	errStart  error
	seq       atomic.Int64
)

// freePort returns a TCP port nothing listens on.
func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}

// Brokers starts the shared broker on first use and returns its addresses.
// The broker has topic auto-creation OFF so a test controls when a topic
// appears (the cluster broker auto-creates topics on first write, the fleet
// convention, and the service's writers ask for it). A test that needs a
// topic creates it explicitly (CreateTopic). The service never calls a
// topic-admin API.
func Brokers(t *testing.T) []string {
	t.Helper()
	once.Do(func() {
		ctx := context.Background()
		// The host port is fixed, so a broker that is stopped and started again (Stop, Start) is reachable
		// at the address it advertised the first time.
		hostPort, err := freePort()
		if err != nil {
			errStart = err
			return
		}
		container, errStart = tckafka.Run(ctx, "confluentinc/confluent-local:7.6.1",
			tckafka.WithClusterID("workforce-scheduling-itest"),
			testcontainers.WithEnv(map[string]string{"KAFKA_AUTO_CREATE_TOPICS_ENABLE": "false"}),
			testcontainers.WithHostConfigModifier(func(hc *mobycontainer.HostConfig) {
				hc.PortBindings = network.PortMap{network.MustParsePort("9093/tcp"): {{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: hostPort}}}
			}))
		if errStart != nil {
			return
		}
		brokers, errStart = container.Brokers(ctx)
	})
	if errStart != nil {
		t.Fatalf("start kafka container: %v", errStart)
	}
	return brokers
}

// CreateTopic creates a one-partition topic and waits for its leader
// (CreateTopics returns before the broker is done).
func CreateTopic(t *testing.T, topic string) { CreateTopicWithPartitions(t, topic, 1) }

// CreateTopicWithPartitions creates a topic of n partitions and waits until every partition has a leader.
func CreateTopicWithPartitions(t *testing.T, topic string, n int) {
	t.Helper()
	conn, err := kafkago.Dial("tcp", Brokers(t)[0])
	if err != nil {
		t.Fatalf("dial broker: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.CreateTopics(kafkago.TopicConfig{Topic: topic, NumPartitions: n, ReplicationFactor: 1}); err != nil {
		t.Fatalf("create topic %s: %v", topic, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		parts, err := conn.ReadPartitions(topic)
		ready := err == nil && len(parts) == n
		for _, p := range parts {
			ready = ready && p.Leader.ID != 0
		}
		if ready {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("topic %s never got %d leaders", topic, n)
}

// Message is a consumed Kafka message in neutral terms, so test files need
// not touch the Kafka client themselves.
type Message struct {
	Key     string
	Value   []byte
	Headers map[string]string
}

// ReadN reads exactly n messages from the single partition of topic, from
// the start, and fails the test if they do not arrive within timeout.
func ReadN(t *testing.T, topic string, n int, timeout time.Duration) []Message {
	t.Helper()
	reader := kafkago.NewReader(kafkago.ReaderConfig{Brokers: Brokers(t), Topic: topic, Partition: 0, MinBytes: 1, MaxBytes: 1 << 20})
	defer func() { _ = reader.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out := make([]Message, 0, n)
	for len(out) < n {
		m, err := reader.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("read message %d of %d from %s: %v", len(out)+1, n, topic, err)
		}
		headers := make(map[string]string, len(m.Headers))
		for _, h := range m.Headers {
			headers[h.Key] = string(h.Value)
		}
		out = append(out, Message{Key: string(m.Key), Value: m.Value, Headers: headers})
	}
	return out
}

// EndOffset returns how many messages topic's single partition holds.
func EndOffset(t *testing.T, topic string) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := kafkago.DialLeader(ctx, "tcp", Brokers(t)[0], topic, 0)
	if err != nil {
		t.Fatalf("dial the leader of %s: %v", topic, err)
	}
	defer func() { _ = conn.Close() }()
	_, last, err := conn.ReadOffsets()
	if err != nil {
		t.Fatalf("read the offsets of %s: %v", topic, err)
	}
	return last
}

// Topic creates a unique one-partition topic named "<prefix>.itest-<n>" and
// waits until it has a leader (CreateTopics returns before the broker is
// done), then returns its name.
func Topic(t *testing.T, prefix string) string {
	t.Helper()
	topic := fmt.Sprintf("%s.itest-%d-%d", prefix, time.Now().UnixNano(), seq.Add(1))
	CreateTopic(t, topic)
	return topic
}

// Produce writes messages to topic (key and headers as given) and waits for
// the broker's acknowledgement.
func Produce(t *testing.T, topic string, msgs ...Message) {
	t.Helper()
	w := &kafkago.Writer{Addr: kafkago.TCP(Brokers(t)...), Topic: topic, Balancer: &kafkago.Hash{}, RequiredAcks: kafkago.RequireAll, BatchTimeout: 10 * time.Millisecond}
	defer func() { _ = w.Close() }()
	out := make([]kafkago.Message, len(msgs))
	for i, m := range msgs {
		out[i] = kafkago.Message{Key: []byte(m.Key), Value: m.Value}
		for k, v := range m.Headers {
			out[i].Headers = append(out[i].Headers, kafkago.Header{Key: k, Value: []byte(v)})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A just-created topic can still be unknown to the broker that serves
	// the produce request even once its leader is visible, so retry that
	// one error until the context deadline.
	var err error
	for ctx.Err() == nil {
		if err = w.WriteMessages(ctx, out...); err == nil || !errors.Is(err, kafkago.UnknownTopicOrPartition) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("produce to %s: %v", topic, err)
	}
}

// CommittedOffset returns the offset the consumer group has committed on
// partition 0 of topic (-1 when it committed nothing yet): the next offset
// the group will read, so after N messages were handled and committed it is
// N.
// A missing partition, or an error on it, is a transient answer right after a topic
// appears: both read as -1 so the caller polls through `eventually`.
func CommittedOffset(t *testing.T, group, topic string) int64 {
	t.Helper()
	client := &kafkago.Client{Addr: kafkago.TCP(Brokers(t)...), Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := client.OffsetFetch(ctx, &kafkago.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: {0}}})
	if err != nil {
		t.Fatalf("fetch the committed offset of %s on %s: %v", group, topic, err)
	}
	for _, p := range resp.Topics[topic] {
		if p.Partition == 0 {
			if p.Error != nil {
				// a transient answer (the group or the partition is not known to the broker yet): read as
				// "committed nothing yet" so the caller's `eventually` keeps polling until its deadline
				t.Logf("committed offset of %s on %s not available yet: %v", group, topic, p.Error)
				return -1
			}
			return p.CommittedOffset
		}
	}
	// right after a topic appears the broker may answer without the partition: same transient shape
	t.Logf("no partition 0 in the offset response for %s on %s yet", group, topic)
	return -1
}

// BootstrapGroupCoordinator joins a throwaway group on a throwaway topic and
// commits one offset, so the broker's group coordinator (the internal offsets
// topic) is fully up. On a fresh cluster the FIRST group join fails for
// several seconds with "Group Coordinator Not Available"; a test that starts a
// consumer before its topic exists calls this first, so the consumer's join
// succeeds immediately while its topic is still missing instead of being
// masked by the bootstrap delay.
func BootstrapGroupCoordinator(t *testing.T) {
	t.Helper()
	topic := Topic(t, "bootstrap")
	Produce(t, topic, Message{Key: "boot", Value: []byte("bootstrap")})
	r := kafkago.NewReader(kafkago.ReaderConfig{Brokers: Brokers(t), Topic: topic, GroupID: topic + "-group", StartOffset: kafkago.FirstOffset})
	defer func() { _ = r.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	m, err := r.FetchMessage(ctx)
	if err != nil {
		t.Fatalf("bootstrap reader: %v", err)
	}
	if err := r.CommitMessages(ctx, m); err != nil {
		t.Fatalf("bootstrap commit: %v", err)
	}
}

// Shutdown terminates the shared broker; call it from TestMain.
func Shutdown() {
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
}

// Stop stops the shared broker (the container stays, so Start and Shutdown still work) to prove how a
// service behaves while Kafka is DOWN.
func Stop(t *testing.T) {
	t.Helper()
	Brokers(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := container.Stop(ctx, nil); err != nil {
		t.Fatalf("stop kafka container: %v", err)
	}
}

// Start starts the broker Stop stopped, on the same address, and waits until it answers metadata
// requests for a topic it kept.
func Start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if err := container.Start(ctx); err != nil {
		t.Fatalf("start kafka container: %v", err)
	}
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := kafkago.Dial("tcp", Brokers(t)[0]); err == nil {
			_, rerr := conn.ReadPartitions()
			_ = conn.Close()
			if rerr == nil {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatal("the kafka broker did not answer after it was started again")
}

// EnsureTopic creates the one-partition topic when it does not exist yet and waits for its leader;
// asking for a topic that exists is not an error. Tests of the service itself use it for the topic the
// service names (the broker has topic auto-creation off).
func EnsureTopic(t *testing.T, topic string) {
	t.Helper()
	conn, err := kafkago.Dial("tcp", Brokers(t)[0])
	if err != nil {
		t.Fatalf("dial broker: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if parts, err := conn.ReadPartitions(topic); err == nil && len(parts) > 0 {
		return
	}
	if err := conn.CreateTopics(kafkago.TopicConfig{Topic: topic, NumPartitions: 1, ReplicationFactor: 1}); err != nil && !errors.Is(err, kafkago.TopicAlreadyExists) {
		t.Fatalf("create topic %s: %v", topic, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if parts, err := conn.ReadPartitions(topic); err == nil && len(parts) == 1 && parts[0].Leader.ID != 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("topic %s never got a leader", topic)
}

// ReadFrom reads exactly n messages from the single partition of topic, starting at offset, and fails
// the test if they do not arrive within timeout. A test takes the offset (EndOffset) before its
// stimulus, so it reads only what the stimulus caused.
func ReadFrom(t *testing.T, topic string, offset int64, n int, timeout time.Duration) []Message {
	t.Helper()
	Brokers(t)
	out, err := TryReadFrom(topic, offset, n, timeout)
	if err != nil {
		t.Fatalf("read %d messages from %s at %d: %v (got %d)", n, topic, offset, err, len(out))
	}
	return out
}

// TryReadFrom is ReadFrom that returns what it read and the error instead of failing the test.
func TryReadFrom(topic string, offset int64, n int, timeout time.Duration) ([]Message, error) {
	reader := kafkago.NewReader(kafkago.ReaderConfig{Brokers: brokers, Topic: topic, Partition: 0, MinBytes: 1, MaxBytes: 1 << 20})
	defer func() { _ = reader.Close() }()
	if err := reader.SetOffset(offset); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out := make([]Message, 0, n)
	for len(out) < n {
		m, err := reader.ReadMessage(ctx)
		if err != nil {
			return out, err
		}
		headers := make(map[string]string, len(m.Headers))
		for _, h := range m.Headers {
			headers[h.Key] = string(h.Value)
		}
		out = append(out, Message{Key: string(m.Key), Value: m.Value, Headers: headers})
	}
	return out, nil
}

// Placed is a message with where the broker put it.
type Placed struct {
	Message
	Partition int
	Offset    int64
}

// ReadAll reads every message of every partition of topic, from the start to the end offset the
// partition had when the call began.
func ReadAll(t *testing.T, topic string, partitions int, timeout time.Duration) []Placed {
	t.Helper()
	var out []Placed
	for p := 0; p < partitions; p++ {
		conn, err := kafkago.DialLeader(context.Background(), "tcp", Brokers(t)[0], topic, p)
		if err != nil {
			t.Fatalf("dial the leader of %s/%d: %v", topic, p, err)
		}
		end, err := conn.ReadLastOffset()
		_ = conn.Close()
		if err != nil {
			t.Fatalf("end offset of %s/%d: %v", topic, p, err)
		}
		reader := kafkago.NewReader(kafkago.ReaderConfig{Brokers: Brokers(t), Topic: topic, Partition: p, MinBytes: 1, MaxBytes: 10 << 20})
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		for off := int64(0); off < end; off++ {
			m, err := reader.ReadMessage(ctx)
			if err != nil {
				t.Fatalf("read %s/%d offset %d: %v", topic, p, off, err)
			}
			headers := make(map[string]string, len(m.Headers))
			for _, h := range m.Headers {
				headers[h.Key] = string(h.Value)
			}
			out = append(out, Placed{Message: Message{Key: string(m.Key), Value: m.Value, Headers: headers}, Partition: p, Offset: m.Offset})
		}
		cancel()
		_ = reader.Close()
	}
	return out
}
