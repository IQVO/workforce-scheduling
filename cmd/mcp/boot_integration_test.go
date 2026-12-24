//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const newProtocol = "2026-07-28"

// booted is one cmd/mcp process-in-a-goroutine over a fresh database, with a pool and the shared use cases of its own on
// that database, to seed state (no tool seeds anything: this server has one write) and to look at the rows.
type booted struct {
	t    *testing.T
	base string
	dsn  string
	pool *pgxpool.Pool
	uc   composition.UseCases
	keys int
}

func boot(t *testing.T) *booted {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	env := map[string]string{"DATABASE_URL": dsn, "MCP_ADDR": "127.0.0.1:0", "LOG_LEVEL": "error"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	addr := make(chan string, 1)
	go func() { done <- runWith(ctx, func(k string) string { return env[k] }, func(a string) { addr <- a }) }()
	b := &booted{t: t, dsn: dsn}
	select {
	case a := <-addr:
		b.base = "http://" + a
	case err := <-done:
		t.Fatalf("cmd/mcp stopped before it listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("cmd/mcp did not listen within 60s")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("cmd/mcp did not stop within 30s of its context ending")
		}
	})
	b.pool = pgtest.Open(t, dsn)
	b.uc = composition.NewUseCases(b.pool, adherence.DefaultConfig(), system.Clock{})
	return b
}

// rawPost sends one JSON-RPC request with the 2026-07-28 headers and returns the status and the decoded answer. A
// text/event-stream body is unwrapped to its first data: line.
func (b *booted) rawPost(method, name string, params map[string]any) (int, map[string]any) {
	b.t.Helper()
	p := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    newProtocol,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
	for k, v := range params {
		p[k] = v
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": p})
	if err != nil {
		b.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, b.base+"/mcp", strings.NewReader(string(body)))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", newProtocol)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("POST %s: %v", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	payload := string(raw)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, line := range strings.Split(payload, "\n") {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				payload = strings.TrimSpace(data)
				break
			}
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		b.t.Fatalf("%s: not JSON (%v): %s", method, err, raw)
	}
	return resp.StatusCode, out
}

// toolResult is the answer of a tools/call.
type toolResult struct {
	IsError  bool
	Replayed bool
	Data     map[string]any
}

func (b *booted) call(tool string, args map[string]any) toolResult {
	b.t.Helper()
	_, resp := b.rawPost("tools/call", tool, map[string]any{"name": tool, "arguments": args})
	if e, ok := resp["error"]; ok {
		b.t.Fatalf("%s: JSON-RPC error %v", tool, e)
	}
	res := resp["result"].(map[string]any)
	meta, _ := res["_meta"].(map[string]any)
	data, _ := res["structuredContent"].(map[string]any)
	return toolResult{IsError: res["isError"] == true, Replayed: meta["com.warehouse/idempotency-replayed"] == true, Data: data}
}

func (b *booted) key() string {
	b.keys++
	return fmt.Sprintf("itest-%d", b.keys)
}

func day(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format("2006-01-02") }

// period is the schedule the fixtures open: from day(2) for 20 days.
func period(offset int) (from, to string) { return day(2 + offset), day(21 + offset) }

func (b *booted) publishArgs(from, to string, extra map[string]any) map[string]any {
	args := map[string]any{"site": "WH1", "from": from, "to": to, "idempotency_key": b.key()}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

// seedRules defines the work rules of WH1.
func (b *booted) seedRules() {
	b.t.Helper()
	_, _, err := b.uc.Rules.SetWorkRules(context.Background(), usecases.SetWorkRulesCmd{Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7})
	must(b.t, err)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// draft opens the schedule of the period with one associate on one shift of the period (the second day of it), holding the
// qualification PICK that the assignment names as its intended path, and returns the associate id.
func (b *booted) draft(label string, offset int) (associate string) {
	b.t.Helper()
	ctx := context.Background()
	from, to := period(offset)
	associate = "EMP-" + label
	_, err := b.uc.Profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: associate, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}})
	must(b.t, err)
	_, err = b.uc.Profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: associate, Qualification: "PICK", ValidFrom: "2026-01-01"})
	must(b.t, err)
	date := day(5 + offset)
	shift, err := b.uc.Calendar.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH1", Code: "S" + label, Date: date, Window: usecases.WindowInput{Start: date + "T08:00:00Z", End: date + "T16:00:00Z"}})
	must(b.t, err)
	ref := usecases.ScheduleRef{Site: "WH1", From: from, To: to}
	_, err = b.uc.Schedules.OpenSchedule(ctx, ref)
	must(b.t, err)
	_, err = b.uc.Schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: ref, AssociateId: associate, ScheduledShiftId: shift.Id, IntendedPath: "PICK"})
	must(b.t, err)
	return associate
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (b *booted) outboxRows(typeLike string) int {
	b.t.Helper()
	return count(b.t, b.pool, `SELECT count(*) FROM outbox_events WHERE event_type LIKE $1`, typeLike)
}

func (b *booted) unpublished() int {
	b.t.Helper()
	return count(b.t, b.pool, `SELECT count(*) FROM outbox_events WHERE published_at IS NULL`)
}

func (b *booted) mcpKeys() int {
	b.t.Helper()
	return count(b.t, b.pool, `SELECT count(*) FROM idempotency_keys WHERE key LIKE 'mcp:%'`)
}

// startRelay runs the outbox relay the way cmd/api does (cmd/api drains the rows cmd/mcp writes), on the real broker, and
// returns its stop. It is built from the same parts as cmd/api's newOutboxRelay with the same cap, in this package because
// two binaries cannot import each other.
func (b *booted) startRelay() (stop func()) {
	b.t.Helper()
	kafkatest.EnsureTopic(b.t, events.TopicEvents)
	sink := outboundkafka.NewSink(kafkatest.Brokers(b.t))
	relay := postgres.NewOutboxRelay(b.pool, sink, slog.New(slog.NewTextHandler(io.Discard, nil)),
		postgres.WithInterval(50*time.Millisecond), postgres.WithBatchSize(100), postgres.WithMaxAttempts(20))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = relay.Run(ctx) }()
	var once bool
	stop = func() {
		if once {
			return
		}
		once = true
		cancel()
		<-done
		_ = sink.Close()
	}
	b.t.Cleanup(stop)
	return stop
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
