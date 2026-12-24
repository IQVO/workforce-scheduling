//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const publishedType = "com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished"

// A missing DATABASE_URL is a boot error that names it, raised before the listener binds.
func TestMissingDatabaseURLIsABootErrorBeforeTheListenerBinds(t *testing.T) {
	listened := false
	err := runWith(context.Background(), func(k string) string {
		if k == "MCP_ADDR" {
			return "127.0.0.1:0"
		}
		return ""
	}, func(string) { listened = true })
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || listened {
		t.Fatalf("error = %v, listened = %v", err, listened)
	}
}

// The binary migrates the database it is given, serves the probe, answers the 2026-07-28 handshake with no session, asks
// for no credential and advertises exactly the registry the golden pins: what a client of the real process sees is what the
// unit tests pinned.
func TestTheBootedServerMigratesServesTheProbeAndAdvertisesTheGolden(t *testing.T) {
	b := boot(t)
	status, resp := b.rawPost("server/discover", "", nil)
	if status != 200 || resp["result"] == nil {
		t.Fatalf("server/discover = %d %v", status, resp)
	}
	if probe, err := http.Get(b.base + "/healthz"); err != nil || probe.StatusCode != 200 || probe.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("healthz = %v %v", probe, err)
	} else {
		_ = probe.Body.Close()
	}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "itest", Version: "0"}, nil).Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: b.base + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	listed, err := session.ListTools(context.Background(), nil)
	must(t, err)
	sort.Slice(listed.Tools, func(i, j int) bool { return listed.Tools[i].Name < listed.Tools[j].Name })
	got, err := json.MarshalIndent(listed.Tools, "", "  ")
	must(t, err)
	want, err := os.ReadFile("../../internal/adapters/inbound/mcp/testdata/tool_registry.golden.json")
	must(t, err)
	if string(got)+"\n" != string(want) {
		t.Fatalf("tools/list of the booted server differs from the golden registry:\n%s", got)
	}
	if len(listed.Tools) != 14 {
		t.Fatalf("%d tools, want 14", len(listed.Tools))
	}
	if n := count(t, b.pool, `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('outbox_events','idempotency_keys','work_schedules')`); n != 3 {
		t.Fatalf("the boot left %d of the 3 tables the tools need", n)
	}
}

// The read tools answer from real Postgres what the use cases hold.
func TestTheReadToolsAnswerFromPostgres(t *testing.T) {
	b := boot(t)
	b.seedRules()
	assoc := b.draft("A", 0)
	got := b.call("get_work_rules", map[string]any{"site": "WH1"})
	if got.IsError || got.Data["publish_notice_days"] != 7.0 {
		t.Fatalf("get_work_rules = %+v", got)
	}
	from, to := period(0)
	sched := b.call("get_work_schedule", map[string]any{"site": "WH1", "from": from, "to": to})
	if sched.IsError || sched.Data["status"] != "DRAFT" || sched.Data["assignment_count"] != 1.0 {
		t.Fatalf("get_work_schedule = %+v", sched)
	}
	if a := sched.Data["assignments"].([]any)[0].(map[string]any); a["associate_id"] != assoc {
		t.Fatalf("assignment = %v", a)
	}
	if p := b.call("list_work_profiles", map[string]any{"qualified_for": "PICK", "on": day(5), "site": "WH1"}); p.IsError || len(p.Data["items"].([]any)) != 1 {
		t.Fatalf("list_work_profiles = %+v", p)
	}
	if miss := b.call("get_work_profile", map[string]any{"associate_id": "EMP-NOPE"}); !miss.IsError || miss.Data["slug"] != "profile-not-found" {
		t.Fatalf("a missing profile = %+v", miss)
	}
}

// The publication through MCP commits the schedule, its events (stamped with the agent) and its replay record in one
// transaction; the relay of cmd/api then carries the stamped event onto the topic, which this process never does itself.
func TestPublishWritesTheStampedEventToTheOutboxAndTheRelayDeliversIt(t *testing.T) {
	b := boot(t)
	b.seedRules()
	b.draft("A", 0)
	from, to := period(0)
	baseline := b.unpublished()
	res := b.call("publish_work_schedule", b.publishArgs(from, to, map[string]any{"initiated_by": map[string]any{"agent": "planner-7"}}))
	if res.IsError || res.Data["status"] != "PUBLISHED" || res.Replayed {
		t.Fatalf("publish = %+v", res)
	}
	if n := b.outboxRows(publishedType); n != 1 {
		t.Fatalf("%d SchedulePublished rows in the outbox", n)
	}
	if got := b.unpublished(); got <= baseline {
		t.Fatalf("the MCP process published rows itself: unpublished %d, was %d", got, baseline)
	}
	var data []byte
	if err := b.pool.QueryRow(context.Background(), `SELECT value FROM outbox_events WHERE event_type = $1`, publishedType).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"initiated_by"`) {
		t.Fatalf("the stored envelope does not carry initiated_by: %s", data)
	}
	if b.mcpKeys() != 1 {
		t.Fatalf("%d mcp idempotency rows, want 1", b.mcpKeys())
	}

	kafkatest.EnsureTopic(t, events.TopicEvents)
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	b.startRelay()
	eventually(t, "the relay to drain the outbox", 60*time.Second, func() bool { return b.unpublished() == 0 })
	var found map[string]any
	for _, m := range decode(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, b.outboxRows("%"), 90*time.Second)) {
		if m["type"] == publishedType {
			found = m["data"].(map[string]any)
		}
	}
	by, _ := found["initiated_by"].(map[string]any)
	if by["agent"] != "planner-7" || by["via"] != "mcp" || found["site"] != "WH1" {
		t.Fatalf("SchedulePublished on the topic = %v", found)
	}
}

func decode(t *testing.T, msgs []kafkatest.Message) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(msgs))
	for i, m := range msgs {
		if err := json.Unmarshal(m.Value, &out[i]); err != nil {
			t.Fatalf("message %d is not JSON: %s", i, m.Value)
		}
	}
	return out
}

// A replay of the call, in a new connection, answers the stored answer and raises nothing; the same key with another
// period is refused; both in real Postgres.
func TestPublishReplayAndKeyReuseOverPostgres(t *testing.T) {
	b := boot(t)
	b.seedRules()
	b.draft("A", 0)
	from, to := period(0)
	args := b.publishArgs(from, to, nil)
	first := b.call("publish_work_schedule", args)
	rows := b.outboxRows("%")
	again := b.call("publish_work_schedule", args)
	if first.IsError || again.IsError || first.Replayed || !again.Replayed || again.Data["published_at"] != first.Data["published_at"] {
		t.Fatalf("first %+v, replay %+v", first, again)
	}
	if b.outboxRows("%") != rows {
		t.Fatal("the replay raised events")
	}
	reuse := map[string]any{"site": "WH1", "from": from, "to": day(30), "idempotency_key": args["idempotency_key"]}
	if got := b.call("publish_work_schedule", reuse); !got.IsError || got.Data["slug"] != "idempotency-key-reused" {
		t.Fatalf("key reuse = %+v", got)
	}
}

// A refusal for the roster is retryable, so it is NOT stored: the key is free again, and once the roster is mended the same
// key publishes. Nothing is raised by the refusal.
func TestARefusedPublicationStoresNothingAndFreesItsKey(t *testing.T) {
	b := boot(t)
	b.seedRules()
	assoc := b.draft("A", 0)
	if _, err := b.uc.Profiles.RevokeQualification(context.Background(), assoc, "PICK"); err != nil {
		t.Fatal(err)
	}
	from, to := period(0)
	args := b.publishArgs(from, to, nil)
	rows := b.outboxRows("%")
	got := b.call("publish_work_schedule", args)
	if !got.IsError || got.Data["slug"] != "schedule-not-publishable" || got.Data["retryable"] != true || len(got.Data["violations"].([]any)) != 1 {
		t.Fatalf("refusal = %+v", got)
	}
	if b.outboxRows("%") != rows || b.mcpKeys() != 0 {
		t.Fatalf("a retryable refusal left %d new rows and %d keys", b.outboxRows("%")-rows, b.mcpKeys())
	}
	must(t, grant(b, assoc))
	if again := b.call("publish_work_schedule", args); again.IsError || again.Replayed || again.Data["status"] != "PUBLISHED" {
		t.Fatalf("the same key after the roster was mended = %+v", again)
	}
}

// A final refusal (the schedule is already published) is stored with the REST status and replays as the same problem.
func TestAFinalRefusalIsStoredAndReplaysOverPostgres(t *testing.T) {
	b := boot(t)
	b.seedRules()
	b.draft("A", 0)
	from, to := period(0)
	if res := b.call("publish_work_schedule", b.publishArgs(from, to, nil)); res.IsError {
		t.Fatalf("first publication = %+v", res)
	}
	args := b.publishArgs(from, to, nil)
	first, again := b.call("publish_work_schedule", args), b.call("publish_work_schedule", args)
	if !first.IsError || first.Data["slug"] != "schedule-already-published" || first.Replayed || !again.IsError || !again.Replayed || again.Data["slug"] != "schedule-already-published" {
		t.Fatalf("first %+v again %+v", first, again)
	}
	var status int
	if err := b.pool.QueryRow(context.Background(), `SELECT status FROM idempotency_keys WHERE key = $1`, storedKey("publish_work_schedule", args["idempotency_key"].(string))).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != 409 {
		t.Fatalf("stored status = %d, want the 409 of the REST problem", status)
	}
}

// Many identical calls at once, over real connections to real Postgres, are ONE publication and replays of it.
func TestConcurrentIdenticalPublicationsAreOnePublicationOverPostgres(t *testing.T) {
	b := boot(t)
	b.seedRules()
	b.draft("A", 0)
	from, to := period(0)
	args := b.publishArgs(from, to, nil)
	const n = 20
	results := make([]toolResult, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = b.call("publish_work_schedule", args) }()
	}
	wg.Wait()
	fresh := 0
	for i, r := range results {
		if r.IsError {
			t.Errorf("call %d refused: %v", i, r.Data)
		} else if !r.Replayed {
			fresh++
		}
	}
	if fresh != 1 || b.outboxRows(publishedType) != 1 {
		t.Fatalf("%d calls ran the publication and %d SchedulePublished rows exist, want 1 and 1", fresh, b.outboxRows(publishedType))
	}
}

// The idempotency record of an MCP call and the one of a REST call never meet: the same key text on both surfaces is two
// requests (the MCP row is prefixed), and the purger of cmd/api sees both in the one table.
func TestAKeyOfTheRESTAPIAndTheSameKeyOfMCPAreDifferentRecords(t *testing.T) {
	b := boot(t)
	b.seedRules()
	b.draft("A", 0)
	ctx := context.Background()
	if err := b.uc.UoW.Do(ctx, func(ctx context.Context) error {
		return b.uc.Idempotency.Save(ctx, restRecord("shared-key"))
	}); err != nil {
		t.Fatal(err)
	}
	from, to := period(0)
	res := b.call("publish_work_schedule", map[string]any{"site": "WH1", "from": from, "to": to, "idempotency_key": "shared-key"})
	if res.IsError || res.Replayed {
		t.Fatalf("an MCP call under a key that REST holds = %+v", res)
	}
	if n := count(t, b.pool, `SELECT count(*) FROM idempotency_keys WHERE key IN ($1, $2)`, "shared-key", storedKey("publish_work_schedule", "shared-key")); n != 2 {
		t.Fatalf("%d idempotency rows, want the REST one and the MCP one", n)
	}
}

// Stopping the context drains the server and closes the pool: no goroutine of the binary outlives it (the cleanup of boot
// fails the test when it does not return).
func TestTheServerStopsWhenItsContextEnds(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	env := map[string]string{"DATABASE_URL": dsn, "MCP_ADDR": "127.0.0.1:0", "LOG_LEVEL": "error"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	up := make(chan struct{})
	go func() { done <- runWith(ctx, func(k string) string { return env[k] }, func(string) { close(up) }) }()
	select {
	case <-up:
	case err := <-done:
		t.Fatalf("stopped before it listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("did not listen")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not stop")
	}
}
