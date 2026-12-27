//go:build integration

package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	inboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/kpistream"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// asText renders the items of a report the way kpistream renders the rows of a store.
func asText(items []any, line func(map[string]any) string) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString(line(it.(map[string]any)) + "\n")
	}
	return b.String()
}

func n(m map[string]any, k string) int { return int(m[k].(float64)) }

// Events in, reports out, with both binaries as real processes of one image: the projector is built and run as a child, the
// stream goes through a real broker into a real Postgres, the reports process serves it, and what it answers over HTTP equals the
// figures recomputed from the stream alone.
func TestEventsInReportsOutThroughTheTwoProcesses(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "scheduling-projector")
	build := exec.Command("go", "build", "-o", bin, "../scheduling-projector")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build the projector: %v\n%s", err, out)
	}
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic)
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic+inboundkafka.KPIDLQTopicSuffix)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	admin := ln.Addr().String()
	_ = ln.Close()
	group := fmt.Sprintf("kpi-e2e-%d", time.Now().UnixNano())
	child := exec.Command(bin)
	child.Env = append(os.Environ(), "ANALYTICS_DATABASE_URL="+dsn, "KAFKA_BROKERS="+strings.Join(kafkatest.Brokers(t), ","),
		"ANALYTICS_CONSUMER_GROUP="+group, "ADMIN_ADDR="+admin, "SHUTDOWN_DRAIN_DELAY=0s", "LOG_LEVEL=error")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	deadline := time.Now().Add(60 * time.Second)
	for {
		if resp, err := http.Get("http://" + admin + "/readyz"); err == nil {
			code := resp.StatusCode
			_ = resp.Body.Close()
			if code == 200 {
				break
			}
		}
		select {
		case err := <-exited:
			t.Fatalf("the projector exited before it was ready: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the projector was not ready within 60s")
		}
		time.Sleep(100 * time.Millisecond)
	}

	messages := kpistream.Generate(4, 60)
	before := kafkatest.EndOffset(t, inboundkafka.KPITopic)
	out := make([]kafkatest.Message, len(messages))
	for i, m := range messages {
		out[i] = kafkatest.Message{Key: "k", Value: m}
	}
	kafkatest.Produce(t, inboundkafka.KPITopic, out...)
	end := before + int64(len(messages))
	deadline = time.Now().Add(120 * time.Second)
	for kafkatest.CommittedOffset(t, group, inboundkafka.KPITopic) < end {
		if time.Now().After(deadline) {
			t.Fatal("the projector did not commit the stream within 120s")
		}
		time.Sleep(100 * time.Millisecond)
	}

	b := bootAt(t, dsn, kpistream.AsOf)
	win := "site=" + kpistream.SiteA + "&from=2027-01-01&to=2027-01-31&limit=500"
	var got strings.Builder
	list := func(path string, line func(map[string]any) string) {
		code, _, body := b.do("GET", "/reports/"+path+"?"+win)
		if code != 200 {
			t.Fatalf("/reports/%s = %d %v", path, code, body)
		}
		if body["nextCursor"] != nil {
			t.Fatalf("/reports/%s has a second page: the comparison is cut", path)
		}
		got.WriteString(asText(body["items"].([]any), line))
	}
	list("coverage", func(m map[string]any) string {
		return fmt.Sprintf("coverage %s %s required=%d published=%d counted=%d", m["shift_date"], m["path_id"], n(m, "required_heads"), n(m, "scheduled_heads"), n(m, "counted_heads"))
	})
	list("stability", func(m map[string]any) string {
		return fmt.Sprintf("stability %s added=%d removed=%d", m["week_start"], n(m, "late_added"), n(m, "late_removed"))
	})
	list("adherence", func(m map[string]any) string {
		return fmt.Sprintf("adherence %s %s heads=%d no_shows=%d late=%d", m["shift_date"], m["shift_code"], n(m, "scheduled_heads"), n(m, "no_shows"), n(m, "late_starts"))
	})
	list("flex", func(m map[string]any) string {
		return fmt.Sprintf("flex %s vet=%d filled=%d ended_offered=%d ended_accepted=%d vto=%d vto_offered=%d vto_accepted=%d", m["shift_date"], n(m, "vet_offers_opened"),
			n(m, "vet_offers_filled"), n(m, "vet_ended_heads_offered"), n(m, "vet_ended_heads_accepted"), n(m, "vto_offers_opened"), n(m, "vto_heads_offered"), n(m, "vto_heads_accepted"))
	})
	want := kpistream.Expected(kpistream.SiteA, messages)
	for _, kind := range []string{"coverage ", "stability ", "adherence ", "flex "} {
		var g, w []string
		for _, l := range strings.Split(got.String(), "\n") {
			if strings.HasPrefix(l, kind) {
				g = append(g, l)
			}
		}
		for _, l := range strings.Split(want, "\n") {
			if strings.HasPrefix(l, kind) {
				w = append(w, l)
			}
		}
		if strings.Join(g, "\n") != strings.Join(w, "\n") || len(w) == 0 {
			t.Errorf("%sreport over HTTP differs from the recomputation\n--- http\n%s\n--- recomputed\n%s", kind, strings.Join(g, "\n"), strings.Join(w, "\n"))
		}
	}
	code, _, fresh := b.do("GET", "/reports/freshness")
	if code != 200 || fresh["last_event_at"] == nil {
		t.Errorf("freshness = %d %v: the projection holds events", code, fresh)
	}
	if err := child.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("the projector did not stop cleanly on SIGTERM: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Error("the projector did not stop on SIGTERM")
	}
}
