//go:build integration

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/kpistream"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const dlqTopic = inboundkafka.KPITopic + inboundkafka.KPIDLQTopicSuffix

// booted is one projector process-in-a-goroutine over a fresh analytical database and the real broker.
type booted struct {
	t      *testing.T
	admin  string
	dsn    string
	group  string
	cancel context.CancelFunc
	done   chan error
}

var groups int

var seeds int64

// newSeed is a seed no earlier test of this binary used: with -count=2 a stream of a fixed seed would be a redelivery of the first
// iteration's, which the projector rightly applies once, and a test of a failure would never meet it.
func newSeed() int64 { seeds++; return seeds }

func newGroup() string {
	groups++
	return fmt.Sprintf("kpi-projector-itest-%d-%d", time.Now().UnixNano(), groups)
}

func boot(t *testing.T, dsn, group string) *booted {
	t.Helper()
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic)
	kafkatest.EnsureTopic(t, dlqTopic)
	env := map[string]string{
		"ANALYTICS_DATABASE_URL": dsn, "KAFKA_BROKERS": strings.Join(kafkatest.Brokers(t), ","), "ANALYTICS_CONSUMER_GROUP": group,
		"ADMIN_ADDR": "127.0.0.1:0", "SHUTDOWN_DRAIN_DELAY": "0s", "LOG_LEVEL": "error",
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &booted{t: t, dsn: dsn, group: group, cancel: cancel, done: make(chan error, 1)}
	addr := make(chan string, 1)
	go func() { b.done <- runWith(ctx, func(k string) string { return env[k] }, func(a string) { addr <- a }) }()
	select {
	case a := <-addr:
		b.admin = "http://" + a
	case err := <-b.done:
		t.Fatalf("the projector stopped before it listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("the projector did not listen within 60s")
	}
	t.Cleanup(func() { cancel(); <-time.After(50 * time.Millisecond) })
	return b
}

// stop asks for the shutdown and waits for the process to end cleanly.
func (b *booted) stop() {
	b.t.Helper()
	b.cancel()
	select {
	case err := <-b.done:
		if err != nil {
			b.t.Fatalf("the projector ended with %v", err)
		}
	case <-time.After(30 * time.Second):
		b.t.Fatal("the projector did not stop")
	}
}

func (b *booted) get(path string) (int, string) {
	b.t.Helper()
	resp, err := http.Get(b.admin + path)
	if err != nil {
		b.t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func eventually(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

// history is every valid message this test binary has put on the topic, in order: the topic is the service's own and is shared by
// every test of the package, and a group that starts anew reads it from offset 0, so what a database must hold is the
// recomputation over all of it.
var history [][]byte

// produce puts valid messages on the topic and remembers them; it returns the end offset the group must commit past.
func produce(t *testing.T, messages ...[]byte) int64 {
	t.Helper()
	history = append(history, messages...)
	return put(t, messages...)
}

// put puts messages on the topic, valid or not, and returns the end offset.
func put(t *testing.T, messages ...[]byte) int64 {
	t.Helper()
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic)
	before := kafkatest.EndOffset(t, inboundkafka.KPITopic)
	out := make([]kafkatest.Message, len(messages))
	for i, m := range messages {
		out[i] = kafkatest.Message{Key: "k", Value: m}
	}
	kafkatest.Produce(t, inboundkafka.KPITopic, out...)
	return before + int64(len(messages))
}

// handled waits until the group has committed past the offset: every message up to it was applied, ignored or dead-lettered.
func (b *booted) handled(upTo int64) {
	b.t.Helper()
	eventually(b.t, "the group to commit every message", 120*time.Second, func() bool {
		return kafkatest.CommittedOffset(b.t, b.group, inboundkafka.KPITopic) >= upTo
	})
}

// reports renders the reports of the database the way the recomputation does.
func reports(t *testing.T, dsn, site string) string {
	t.Helper()
	pool, err := analyticsstore.NewReadOnlyPool(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := analyticsstore.NewReader(pool)
	w, err := kpi.NewWindow(shared.LocalDate{Year: 2027, Month: 1, Day: 1}, shared.LocalDate{Year: 2027, Month: 1, Day: 31})
	if err != nil {
		t.Fatal(err)
	}
	f := repository.KPIFilter{Site: shared.SiteCode(site), Window: w, AsOf: kpistream.AsOf, Limit: 100000}
	ctx := context.Background()
	cov, e1 := r.Coverage(ctx, f)
	stab, e2 := r.Stability(ctx, f)
	adh, e3 := r.Adherence(ctx, f)
	flex, e4 := r.Flex(ctx, f)
	days, e5 := r.OvertimeDays(ctx, f)
	weeks, e6 := r.OvertimeWeeks(ctx, f)
	for _, err := range []error{e1, e2, e3, e4, e5, e6} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return kpistream.Render(cov, stab, adh, flex, days, weeks)
}

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// Events in, reports out: the stream goes through a real broker, the real consumer and the real Postgres, and the reports of the
// database equal what is recomputed from the stream alone. The probes answer and the metrics carry no associate.
func TestTheProjectorFoldsTheTopicIntoWhatARecomputationFromTheStreamSays(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, newGroup())
	messages := kpistream.Generate(newSeed(), 60)
	b.handled(produce(t, messages...))
	for _, site := range []string{kpistream.SiteA, kpistream.SiteB} {
		if got, want := reports(t, dsn, site), kpistream.Expected(site, history); got != want {
			t.Fatalf("site %s: the database differs from the recomputation\n--- database\n%s\n--- recomputed\n%s", site, got, want)
		}
	}
	if code, _ := b.get("/healthz"); code != 200 {
		t.Errorf("/healthz = %d", code)
	}
	if code, body := b.get("/readyz"); code != 200 || !strings.Contains(body, "ready") {
		t.Errorf("/readyz = %d %s", code, body)
	}
	code, metrics := b.get("/metrics")
	if code != 200 || !strings.Contains(metrics, `workforce_scheduling_kpi_messages_total{outcome="applied"}`) || !strings.Contains(metrics, "workforce_scheduling_kpi_last_applied_timestamp_seconds") {
		t.Errorf("/metrics = %d, without the series of the projector", code)
	}
	for n := 1; n <= kpistream.Associates; n++ {
		if strings.Contains(metrics, kpistream.AssociateID(n)) {
			t.Errorf("/metrics holds an associate id")
		}
	}
	if code, _ := b.get("/reports/coverage"); code != 404 {
		t.Errorf("the projector serves a report: %d", code)
	}
	b.stop()
}

// The rebuild procedure of the docs: stop, empty the database, start on a new group, replay from offset 0: the same figures.
func TestAReplayIntoAnEmptyDatabaseRebuildsTheSameFigures(t *testing.T) {
	first, second := pgtest.EmptyURL(t), pgtest.EmptyURL(t)
	messages := kpistream.Generate(newSeed(), 50)
	a := boot(t, first, newGroup())
	a.handled(produce(t, messages...))
	want := reports(t, first, kpistream.SiteA)
	if want != kpistream.Expected(kpistream.SiteA, history) {
		t.Fatalf("the first run differs from the recomputation:\n%s", want)
	}
	a.stop()
	b := boot(t, second, newGroup())
	b.handled(kafkatest.EndOffset(t, inboundkafka.KPITopic)) // the first run produced, so the topic is not empty
	if got := reports(t, second, kpistream.SiteA); got != want || want == "" {
		t.Fatalf("the replay differs from the first run\n--- replay\n%s\n--- first\n%s", got, want)
	}
}

// What the projection does not read is committed past; what breaks the contract is dead-lettered with the raw message, and the
// messages around it are applied.
func TestAnUnknownTypeIsCommittedPastAndAMalformedMessageIsDeadLettered(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, newGroup())
	dlqBefore := kafkatest.EndOffset(t, dlqTopic)
	good := kpistream.Generate(newSeed(), 10)
	malformed := []byte(`{"specversion":"1.0","id":"x","type":"com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled","dataschema":"urn:warehouse:workforce-scheduling:events:ShiftScheduled:v1","time":"2027-01-01T00:00:00Z","data":{"site":"WH1"}}`)
	history = append(history, good...)
	b.handled(put(t, append([][]byte{[]byte("{not json"), malformed}, good...)...))
	dead := kafkatest.ReadFrom(t, dlqTopic, dlqBefore, 2, 30*time.Second)
	if string(dead[0].Value) != "{not json" || string(dead[1].Value) != string(malformed) {
		t.Errorf("the dead letters do not hold the raw messages: %q %q", dead[0].Value, dead[1].Value)
	}
	if got, want := reports(t, dsn, kpistream.SiteA), kpistream.Expected(kpistream.SiteA, history); got != want {
		t.Errorf("the messages around the poison ones were not applied\n%s\nwant\n%s", got, want)
	}
	pool := pgtest.Open(t, dsn)
	if n := count(t, pool, `SELECT count(*) FROM kpi_consumed_events`); n == 0 {
		t.Error("no event was claimed")
	}
}

// A failure of the environment is retried until it passes and never dead-lettered: with a table missing, the writes fail with
// a failure the data did not cause; once it is back every message is applied, and the dead-letter topic did not move.
func TestAFailureOfTheDatabaseIsRetriedAndNeverDeadLettered(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	b := boot(t, dsn, newGroup()) // the boot migrates the database
	pool := pgtest.Open(t, dsn)
	if end := kafkatest.EndOffset(t, inboundkafka.KPITopic); end > 0 {
		b.handled(end) // what earlier tests left on the topic is applied first
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE kpi_shifts RENAME TO kpi_shifts_away`); err != nil {
		t.Fatal(err)
	}
	dlqBefore := kafkatest.EndOffset(t, dlqTopic)
	messages := kpistream.Generate(newSeed(), 30)
	end := produce(t, messages...)
	eventually(t, "the projector to hit the missing table and retry", 60*time.Second, func() bool {
		_, metrics := b.get("/metrics")
		return strings.Contains(metrics, `workforce_scheduling_kpi_messages_total{outcome="retried"} `) && !strings.Contains(metrics, `workforce_scheduling_kpi_messages_total{outcome="retried"} 0`)
	})
	if got := kafkatest.CommittedOffset(t, b.group, inboundkafka.KPITopic); got >= end {
		t.Fatalf("the group committed %d past a message it could not apply", got)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE kpi_shifts_away RENAME TO kpi_shifts`); err != nil {
		t.Fatal(err)
	}
	b.handled(end)
	if got := kafkatest.EndOffset(t, dlqTopic); got != dlqBefore {
		t.Errorf("the dead-letter topic moved from %d to %d on a failure of the environment", dlqBefore, got)
	}
	if got, want := reports(t, dsn, kpistream.SiteA), kpistream.Expected(kpistream.SiteA, history); got != want {
		t.Errorf("after the retries the figures differ from the recomputation\n%s\nwant\n%s", got, want)
	}
}

// A second member joining the group rebalances the first: neither ends, and every message is applied once.
func TestAConsumerGroupRebalanceDoesNotEndTheProjectorNorDoubleCount(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	group := newGroup()
	a := boot(t, dsn, group)
	messages := kpistream.Generate(newSeed(), 40)
	half := len(messages) / 2
	a.handled(produce(t, messages[:half]...))
	b := boot(t, dsn, group) // the second member: the group rebalances
	end := produce(t, messages[half:]...)
	a.handled(end)
	for name, p := range map[string]*booted{"first": a, "second": b} {
		select {
		case err := <-p.done:
			t.Fatalf("the %s projector ended on a rebalance: %v", name, err)
		default:
		}
	}
	if got, want := reports(t, dsn, kpistream.SiteA), kpistream.Expected(kpistream.SiteA, history); got != want {
		t.Errorf("a rebalance changed the figures\n%s\nwant\n%s", got, want)
	}
}
