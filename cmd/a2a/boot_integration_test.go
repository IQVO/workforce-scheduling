//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// booted is one cmd/a2a process-in-a-goroutine over a fresh database, with a pool and the shared use cases of its own on that
// database to seed state (no skill seeds anything: the agent reads) and to look at the rows.
type booted struct {
	t      *testing.T
	base   string
	pool   *pgxpool.Pool
	uc     composition.UseCases
	client *a2aclient.Client
}

const advertisedURL = "http://workforce-scheduling-a2a.itest.svc.cluster.local:8093/"

func boot(t *testing.T) *booted {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	env := map[string]string{"DATABASE_URL": dsn, "A2A_ADDR": "127.0.0.1:0", "A2A_AGENT_URL": advertisedURL, "LOG_LEVEL": "error"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	addr := make(chan string, 1)
	go func() { done <- runWith(ctx, func(k string) string { return env[k] }, func(a string) { addr <- a }) }()
	b := &booted{t: t}
	select {
	case a := <-addr:
		b.base = "http://" + a
	case err := <-done:
		t.Fatalf("cmd/a2a stopped before it listened: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("cmd/a2a did not listen within 60s")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("cmd/a2a did not stop within 30s of its context ending")
		}
	})
	b.pool = pgtest.Open(t, dsn)
	b.uc = composition.NewUseCases(b.pool, adherence.DefaultConfig(), system.Clock{})
	// The card of the test names the booted address, so the client dials the binary; the card the binary serves is read apart.
	client, err := a2aclient.NewFromCard(ctx, inbounda2a.Card(inbounda2a.Config{AgentURL: b.base + "/", Version: "itest"}))
	if err != nil {
		t.Fatalf("NewFromCard: %v", err)
	}
	b.client = client
	return b
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func day(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format("2006-01-02") }

// ask sends one skill call over the wire and returns the decoded answer.
func (b *booted) ask(skill string, args map[string]any) answer {
	b.t.Helper()
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
	resp, err := b.client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		b.t.Fatalf("%s: %v", skill, err)
	}
	reply, ok := resp.(*a2a.Message)
	if !ok || len(reply.Parts) < 2 {
		b.t.Fatalf("%s: reply = %T", skill, resp)
	}
	data, ok := reply.Parts[0].Content.(a2a.Data)
	if !ok {
		b.t.Fatalf("%s: first part is %T", skill, reply.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var out answer
	must(b.t, json.Unmarshal(raw, &out))
	text, _ := reply.Parts[1].Content.(a2a.Text)
	out.text = string(text)
	return out
}

// answer is the test-local copy of the envelope contract.
type answer struct {
	Skill   string         `json:"skill"`
	Data    map[string]any `json:"data"`
	Problem *struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
	} `json:"problem"`
	text string
}

func (a answer) section(t *testing.T, key string) map[string]any {
	t.Helper()
	if a.Problem != nil {
		t.Fatalf("unexpected problem %+v", a.Problem)
	}
	m, ok := a.Data[key].(map[string]any)
	if !ok {
		t.Fatalf("no %q in %+v", key, a.Data)
	}
	return m
}

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// footprint is the row count of every table of the database: whatever a write would move, the outbox and the idempotency store
// included, moves it. The tables are listed, not named, so a table a later migration adds is covered without an edit here.
func (b *booted) footprint() string {
	b.t.Helper()
	rows, err := b.pool.Query(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`)
	if err != nil {
		b.t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		must(b.t, rows.Scan(&name))
		tables = append(tables, name)
	}
	rows.Close()
	must(b.t, rows.Err())
	if len(tables) < 10 {
		b.t.Fatalf("only %d tables found: the footprint would prove nothing", len(tables))
	}
	var s string
	for _, table := range tables {
		s += fmt.Sprintf("%s=%d ", table, count(b.t, b.pool, "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()))
	}
	return s
}

// seed gives WH1 the work rules, two associates, one shift each in the next week, an open schedule with both assigned and
// published, and a labour plan of two heads for the first shift: a gap of one head there.
func (b *booted) seed() (shiftA, shiftB, from, to string) {
	b.t.Helper()
	ctx := context.Background()
	_, _, err := b.uc.Rules.SetWorkRules(ctx, usecases.SetWorkRulesCmd{Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7})
	must(b.t, err)
	shifts := map[string]string{}
	for i, who := range []string{"EMP-ITEST-A", "EMP-ITEST-B"} {
		_, err = b.uc.Profiles.RegisterProfile(ctx, usecases.RegisterProfileCmd{AssociateId: who, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400}})
		must(b.t, err)
		_, err = b.uc.Profiles.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: who, Qualification: "PICK", ValidFrom: "2026-01-01"})
		must(b.t, err)
		date := day(5 + i)
		v, err := b.uc.Calendar.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH1", Code: fmt.Sprintf("S%d", i), Date: date, Window: usecases.WindowInput{Start: date + "T08:00:00Z", End: date + "T16:00:00Z"}})
		must(b.t, err)
		shifts[who] = v.Id
	}
	from, to = day(2), day(21)
	ref := usecases.ScheduleRef{Site: "WH1", From: from, To: to}
	_, err = b.uc.Schedules.OpenSchedule(ctx, ref)
	must(b.t, err)
	for who, shift := range shifts {
		_, err = b.uc.Schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: ref, AssociateId: who, ScheduledShiftId: shift, IntendedPath: "PICK"})
		must(b.t, err)
	}
	_, err = b.uc.RecordLabour.Execute(ctx, "plan-a", coverage.Requirement{
		Key:          coverage.PlanKey{Site: "WH1", ShiftId: "SHIFT-A", Path: "PICK"},
		PlannedHeads: 2, Hours: 8, HeadsSource: coverage.SourceRequest, ScheduledShift: shared.ScheduledShiftId(shifts["EMP-ITEST-A"]), Version: 1,
	})
	must(b.t, err)
	_, err = b.uc.Schedules.PublishSchedule(ctx, ref)
	must(b.t, err)
	return shifts["EMP-ITEST-A"], shifts["EMP-ITEST-B"], from, to
}

func (b *booted) get(path string) (int, []byte) {
	b.t.Helper()
	resp, err := http.Get(b.base + path)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}
