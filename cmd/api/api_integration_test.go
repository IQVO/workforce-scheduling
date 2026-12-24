//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// booted is one running api process-in-a-goroutine over a fresh database.
type booted struct {
	t      *testing.T
	base   string
	dsn    string
	cancel context.CancelFunc
	done   chan error
}

func boot(t *testing.T, dsn string, extra map[string]string) *booted {
	t.Helper()
	return bootWithClock(t, dsn, extra, system.Clock{})
}

// bootWithClock boots the api on the clock given: a test that needs a shift to start moves it.
func bootWithClock(t *testing.T, dsn string, extra map[string]string, clock ports.Clock) *booted {
	t.Helper()
	kafkatest.EnsureTopic(t, events.TopicEvents)
	env := map[string]string{
		"DATABASE_URL": dsn, "HTTP_ADDR": "127.0.0.1:0", "SHUTDOWN_DRAIN_DELAY": "0s", "LOG_LEVEL": "error",
		"KAFKA_BROKERS": strings.Join(kafkatest.Brokers(t), ","), "OUTBOX_RELAY_INTERVAL": "50ms",
	}
	for k, v := range extra {
		env[k] = v
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &booted{t: t, dsn: dsn, cancel: cancel, done: make(chan error, 1)}
	addr := make(chan string, 1)
	go func() {
		b.done <- runWithClock(ctx, func(k string) string { return env[k] }, func(a string) { addr <- a }, clock)
	}()
	select {
	case a := <-addr:
		b.base = "http://" + a
	case err := <-b.done:
		t.Fatalf("the api stopped before it listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("the api did not listen within 60s")
	}
	t.Cleanup(func() { cancel(); <-time.After(50 * time.Millisecond) })
	return b
}

func (b *booted) call(method, path, key, body string) (int, http.Header, []byte) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

func asMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not JSON: %s", raw)
	}
	return m
}

const dayBody = `{"code":"DAY","name":"Day","zone":"Europe/Lisbon","weekdays":["monday","tuesday","wednesday","thursday","friday"],"start":"06:00","end":"14:00"}`

// The whole flow through HTTP, the use cases and a real Postgres: define, schedule a range, page
// the listing, reschedule, cancel and replay under one key.
func TestFlowThroughHTTPOverPostgres(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil) // the boot runs the migrations itself
	if code, _, body := b.call("POST", "/sites/WH1/shift-patterns", "def-1", dayBody); code != 201 {
		t.Fatalf("define = %d %s", code, body)
	}
	code, _, body := b.call("POST", "/sites/WH1/shift-patterns/DAY/schedulings", "range-1", `{"from":"2027-03-01","to":"2027-03-14"}`)
	rng := asMap(t, body)
	if code != 201 || len(rng["created"].([]any)) != 10 {
		t.Fatalf("range = %d %s", code, body)
	}
	if seen, pages := b.walkListing("/sites/WH1/scheduled-shifts?limit=4"); seen != 10 || pages != 3 {
		t.Fatalf("listing walked %d shifts in %d pages, want 10 in 3", seen, pages)
	}
	id := rng["created"].([]any)[0].(map[string]any)["scheduled_shift_id"].(string)
	b.rescheduleCancelAndReplay(id)
}

// walkListing follows nextCursor to the end and returns the shifts and pages it read.
func (b *booted) walkListing(path string) (seen, pages int) {
	b.t.Helper()
	cursor := ""
	for {
		p := path
		if cursor != "" {
			p += "&cursor=" + cursor
		}
		code, _, body := b.call("GET", p, "", "")
		page := asMap(b.t, body)
		if code != 200 {
			b.t.Fatalf("list = %d %s", code, body)
		}
		seen += len(page["items"].([]any))
		pages++
		next, _ := page["nextCursor"].(string)
		if next == "" {
			return seen, pages
		}
		cursor = next
	}
}

func (b *booted) rescheduleCancelAndReplay(id string) {
	b.t.Helper()
	if code, _, body := b.call("POST", "/scheduled-shifts/"+id+"/reschedules", "re-1", `{"start":"2027-03-01T07:00:00Z","end":"2027-03-01T15:00:00Z"}`); code != 200 {
		b.t.Fatalf("reschedule = %d %s", code, body)
	}
	code, _, first := b.call("POST", "/scheduled-shifts/"+id+"/cancellations", "cancel-1", `{"reason":"SITE_CLOSED"}`)
	if code != 200 {
		b.t.Fatalf("cancel = %d %s", code, first)
	}
	code, hdr, again := b.call("POST", "/scheduled-shifts/"+id+"/cancellations", "cancel-1", `{"reason":"SITE_CLOSED"}`)
	if code != 200 || hdr.Get("Idempotency-Replayed") != "true" || !bytes.Equal(first, again) {
		b.t.Fatalf("replay = %d %v %s", code, hdr, again)
	}
	if code, _, body := b.call("POST", "/scheduled-shifts/"+id+"/reschedules", "re-2", `{"start":"2027-03-01T08:00:00Z","end":"2027-03-01T16:00:00Z"}`); code != 409 || !strings.Contains(string(body), "shift-cancelled") {
		b.t.Fatalf("reschedule of a cancelled shift = %d %s", code, body)
	}
	if code, _, body := b.call("POST", "/scheduled-shifts/"+id+"/cancellations", "cancel-1", `{"reason":"OTHER_REASON"}`); code != 409 || !strings.Contains(string(body), "idempotency-key-reused") {
		b.t.Fatalf("key reuse = %d %s", code, body)
	}
}

func TestMetricsAndProbesAreServed(t *testing.T) {
	b := boot(t, pgtest.URL(t), nil)
	b.call("GET", "/healthz", "", "")
	if code, _, body := b.call("GET", "/readyz", "", ""); code != 200 || !strings.Contains(string(body), "ready") {
		t.Fatalf("readyz = %d %s", code, body)
	}
	_, _, body := b.call("GET", "/metrics", "", "")
	if !strings.Contains(string(body), "workforce_scheduling_http_requests_total") {
		t.Fatalf("metrics lack the request counter: %.300s", body)
	}
}

func TestMissingDatabaseURLIsABootErrorBeforeTheListenerBinds(t *testing.T) {
	listened := false
	err := runWith(context.Background(), func(k string) string {
		if k == "HTTP_ADDR" {
			return "127.0.0.1:0"
		}
		return ""
	}, func(string) { listened = true })
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || listened {
		t.Fatalf("error = %v, listened = %v", err, listened)
	}
}

// Shutdown: /readyz flips to 503 first, the process waits the drain delay with /healthz still up,
// then it returns nil and the port is closed.
func TestShutdownFlipsReadinessWaitsTheDrainDelayThenStops(t *testing.T) {
	b := boot(t, pgtest.URL(t), map[string]string{"SHUTDOWN_DRAIN_DELAY": "1500ms"})
	if code, _, _ := b.call("GET", "/readyz", "", ""); code != 200 {
		t.Fatalf("readyz before = %d", code)
	}
	start := time.Now()
	b.cancel()
	deadline := time.Now().Add(time.Second)
	for {
		code, _, body := b.call("GET", "/readyz", "", "")
		if code == 503 && strings.Contains(string(body), "not_ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readyz did not flip to 503 in the drain window: %d %s", code, body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _, _ := b.call("GET", "/healthz", "", ""); code != 200 {
		t.Fatalf("healthz during the drain = %d", code)
	}
	select {
	case err := <-b.done:
		if err != nil || time.Since(start) < 1400*time.Millisecond {
			t.Fatalf("stopped with %v after %v, want nil after the drain delay", err, time.Since(start))
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the api did not stop")
	}
	if resp, err := http.Get(b.base + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("the port is still open after the shutdown")
	}
}

// With Postgres gone /readyz answers 503 dependency-unavailable (once the cached verdict expires);
// liveness stays 200.
func TestReadyzIsUnavailableWhenPostgresIsGone(t *testing.T) {
	dsn := pgtest.URL(t)
	b := boot(t, dsn, nil)
	if code, _, _ := b.call("GET", "/readyz", "", ""); code != 200 {
		t.Fatalf("readyz before = %d", code)
	}
	pgtest.Drop(t, dsn)
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, _, body := b.call("GET", "/readyz", "", "")
		if code == 503 && strings.Contains(string(body), "dependency-unavailable") && strings.Contains(string(body), "postgres") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readyz never reported postgres down: %d %s", code, body)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if code, _, _ := b.call("GET", "/healthz", "", ""); code != 200 {
		t.Fatalf("healthz = %d", code)
	}
}
