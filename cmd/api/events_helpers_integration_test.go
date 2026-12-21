//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// withHeaders is booted.call with extra request headers.
func (b *booted) withHeaders(method, path, key, body string, headers map[string]string) (int, http.Header, []byte) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

// definePattern defines the DAY pattern of WH1 and fails the test on anything but a 201.
func (b *booted) definePattern() {
	b.t.Helper()
	if code, _, body := b.call("POST", "/sites/WH1/shift-patterns", "def-"+b.dsn[len(b.dsn)-6:], dayBody); code != 201 {
		b.t.Fatalf("define = %d %s", code, body)
	}
}

// scheduleRange schedules the pattern from..to under key and returns the ids of the shifts created.
func (b *booted) scheduleRange(key, from, to string, headers map[string]string) []string {
	b.t.Helper()
	code, _, body := b.withHeaders("POST", "/sites/WH1/shift-patterns/DAY/schedulings", key, `{"from":"`+from+`","to":"`+to+`"}`, headers)
	if code != 201 {
		b.t.Fatalf("range %s..%s = %d %s", from, to, code, body)
	}
	var ids []string
	for _, c := range asMap(b.t, body)["created"].([]any) {
		ids = append(ids, c.(map[string]any)["scheduled_shift_id"].(string))
	}
	return ids
}

// outboxPool is a pool on the database of the booted api.
func (b *booted) outboxPool() *pgxpool.Pool { return pgtest.Open(b.t, b.dsn) }

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// unpublished is how many outbox rows the relay has not published.
func unpublished(t *testing.T, pool *pgxpool.Pool) int {
	return count(t, pool, `SELECT count(*) FROM outbox_events WHERE published_at IS NULL`)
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

// wireEvent is a message of the topic, decoded to what the tests compare.
type wireEvent struct {
	ID, Type, Subject, Source, DataSchema, DataContentType, SpecVersion, Time string
	Key                                                                       string
	Headers                                                                   map[string]string
	Data                                                                      map[string]any
}

func decodeMessages(t *testing.T, msgs []kafkatest.Message) []wireEvent {
	t.Helper()
	out := make([]wireEvent, len(msgs))
	for i, m := range msgs {
		var env struct {
			ID              string         `json:"id"`
			Type            string         `json:"type"`
			Subject         string         `json:"subject"`
			Source          string         `json:"source"`
			DataSchema      string         `json:"dataschema"`
			DataContentType string         `json:"datacontenttype"`
			SpecVersion     string         `json:"specversion"`
			Time            string         `json:"time"`
			Data            map[string]any `json:"data"`
		}
		if err := json.Unmarshal(m.Value, &env); err != nil {
			t.Fatalf("message %d is not JSON: %s", i, m.Value)
		}
		out[i] = wireEvent{ID: env.ID, Type: env.Type, Subject: env.Subject, Source: env.Source, DataSchema: env.DataSchema,
			DataContentType: env.DataContentType, SpecVersion: env.SpecVersion, Time: env.Time, Key: m.Key, Headers: m.Headers, Data: env.Data}
	}
	return out
}
