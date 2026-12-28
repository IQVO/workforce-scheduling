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

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

var now = time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)

type booted struct {
	t      *testing.T
	base   string
	cancel context.CancelFunc
	done   chan error
}

func boot(t *testing.T, dsn string) *booted { return bootAt(t, dsn, now) }

// bootAt boots the reports on a clock that reads the instant given: it is the instant the adherence takes as now.
func bootAt(t *testing.T, dsn string, at time.Time) *booted {
	t.Helper()
	env := map[string]string{"ANALYTICS_DATABASE_URL": dsn, "HTTP_ADDR": "127.0.0.1:0", "SHUTDOWN_DRAIN_DELAY": "0s", "LOG_LEVEL": "error"}
	ctx, cancel := context.WithCancel(context.Background())
	b := &booted{t: t, cancel: cancel, done: make(chan error, 1)}
	addr := make(chan string, 1)
	go func() {
		b.done <- runWith(ctx, func(k string) string { return env[k] }, func(a string) { addr <- a }, memory.NewFixedClock(at))
	}()
	select {
	case a := <-addr:
		b.base = "http://" + a
	case err := <-b.done:
		t.Fatalf("the reports stopped before they listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("the reports did not listen within 60s")
	}
	t.Cleanup(func() { cancel(); <-time.After(50 * time.Millisecond) })
	return b
}

func (b *booted) do(method, path string) (int, http.Header, map[string]any) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.base+path, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	return resp.StatusCode, resp.Header, body
}

// seed projects a small month through the real projection: a covered shift with a gap, a late change, two heads that started and
// one that missed, and a VET that filled.
func seed(t *testing.T, dsn string) {
	t.Helper()
	pool, err := analyticsstore.NewPool(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	p := analyticsstore.NewProjection(pool)
	shift := shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000001")
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	for i, f := range []kpi.Fact{
		kpi.ShiftFact{Shift: shift, Site: "WH1", Date: shared.LocalDate{Year: 2027, Month: 1, Day: 4}, Code: "DAY", Version: 1},
		kpi.CoverageFact{Site: "WH1", Shift: shift, Path: "PICK", Required: 10, Published: 8, Version: 1},
		kpi.AssignmentFact{Site: "WH1", Shift: shift, Associate: "EMP-1", Present: true, Late: true, Start: start, End: start.Add(8 * time.Hour), Version: 1},
		kpi.AssignmentFact{Site: "WH1", Shift: shift, Associate: "EMP-2", Present: true, Start: start, End: start.Add(8 * time.Hour), Version: 1},
		kpi.MissFact{Site: "WH1", Shift: shift, Associate: "EMP-2", Outcome: kpi.OutcomeNoShow, Version: 1},
		kpi.OfferFact{Site: "WH1", Offer: "o1", Shift: shift, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Accepted: 2, Closed: true, Reason: "FILLED", Version: 3},
	} {
		ev := repository.KPIEvent{ID: "e" + string(rune('a'+i)), Type: "t", Time: now.Add(-time.Minute)}
		if _, err := p.Apply(context.Background(), ev, f); err != nil {
			t.Fatal(err)
		}
	}
}

const window = "site=WH1&from=2027-01-01&to=2027-01-31"

// projected is a migrated analytical database holding the small month of seed.
func projected(t *testing.T) string {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	if err := analyticsstore.Migrate(dsn); err != nil {
		t.Fatal(err)
	}
	seed(t, dsn)
	return dsn
}

// The process boots over an analytical database it never migrates and answers every report from it.
func TestReportsBootFromTheProjectedDatabase(t *testing.T) {
	b := boot(t, projected(t))
	for _, probe := range []string{"/healthz", "/readyz"} {
		if code, _, _ := b.do("GET", probe); code != 200 {
			t.Errorf("%s = %d", probe, code)
		}
	}
	code, h, body := b.do("GET", "/reports/coverage?"+window)
	row := body["items"].([]any)[0].(map[string]any)
	if code != 200 || row["required_heads"] != 10.0 || row["counted_heads"] != 8.0 || row["coverage"] != 0.8 || h.Get("Cache-Control") != "no-store" {
		t.Errorf("coverage = %d %v %v", code, row, h)
	}
	_, _, body = b.do("GET", "/reports/adherence?"+window)
	if row = body["items"].([]any)[0].(map[string]any); row["scheduled_heads"] != 2.0 || row["no_shows"] != 1.0 || row["no_show_rate"] != 0.5 {
		t.Errorf("adherence = %v", row)
	}
	_, _, body = b.do("GET", "/reports/flex?"+window)
	if row = body["items"].([]any)[0].(map[string]any); row["vet_fill_rate"] != 1.0 {
		t.Errorf("flex = %v", row)
	}
	_, _, body = b.do("GET", "/reports/summary?"+window)
	if o := body["overtime"].(map[string]any); o["available"] != false || o["missing_field"] == "" {
		t.Errorf("summary overtime = %v", o)
	}
	_, _, body = b.do("GET", "/reports/freshness")
	if body["lag_seconds"] != 60.0 {
		t.Errorf("freshness = %v, want a minute of lag", body)
	}
}

// What goes over the wire names no associate, and the process refuses what it cannot answer.
func TestNoReportOverTheWireHoldsAnAssociateAndTheEdgeRefusesWhatItCannotAnswer(t *testing.T) {
	b := boot(t, projected(t))
	for _, id := range []string{"EMP-1", "EMP-2"} {
		for _, path := range []string{"coverage", "stability", "adherence", "flex", "summary"} {
			resp, err := http.Get(b.base + "/reports/" + path + "?" + window)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if strings.Contains(string(raw), id) {
				t.Errorf("/reports/%s answers the associate %s", path, id)
			}
		}
	}
	if code, _, _ := b.do("POST", "/reports/coverage?"+window); code != 405 {
		t.Errorf("POST = %d, want 405", code)
	}
	if code, _, body := b.do("GET", "/reports/coverage?"+window+"&limit=0"); code != 400 || body["type"] == nil {
		t.Errorf("limit 0 = %d %v", code, body)
	}
}

// The process stops on its signal and a database that goes away turns readiness to 503, never a crash.
func TestReadinessFollowsTheDatabaseAndTheProcessStopsCleanly(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := analyticsstore.Migrate(dsn); err != nil {
		t.Fatal(err)
	}
	b := boot(t, dsn)
	if code, _, _ := b.do("GET", "/readyz"); code != 200 {
		t.Fatalf("/readyz = %d", code)
	}
	pgtest.Drop(t, dsn)
	deadline := time.Now().Add(30 * time.Second)
	for {
		code, _, _ := b.do("GET", "/readyz")
		if code == 503 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz stayed %d over a database that is gone", code)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// the database itself is gone (3D000 on a new connection): not a retryable refusal, but never a crash and never a leak of the cause
	// (the 503 of a refusal that is transient is held by TestATransientRefusalOfTheDatabaseIsA503WithRetryAfter)
	if code, h, body := b.do("GET", "/reports/coverage?"+window); code < 500 || !strings.HasPrefix(h.Get("Content-Type"), "application/problem+json") || body["type"] == nil {
		t.Errorf("a report over a database that is gone = %d %v %v, want a 5xx problem", code, h, body)
	}
	b.cancel()
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the reports did not stop")
	}
}
