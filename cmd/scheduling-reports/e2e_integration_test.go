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

// The four lists over HTTP, each line the way the recomputation writes it.
var reportLines = []struct {
	path, label string
	line        func(map[string]any) string
}{
	{"coverage", "coverage", func(m map[string]any) string {
		return fmt.Sprintf("coverage %s %s required=%d published=%d counted=%d gap_alerts=%d", m["shift_date"], m["path_id"], n(m, "required_heads"), n(m, "scheduled_heads"), n(m, "counted_heads"), n(m, "gap_alerts"))
	}},
	{"overtime/days", "overtime", func(m map[string]any) string {
		return fmt.Sprintf("overtime %s heads=%d minutes=%d over=%d uncounted=%d", m["shift_date"], n(m, "scheduled_heads"), n(m, "scheduled_minutes"), n(m, "overtime_minutes"), n(m, "heads_without_threshold"))
	}},
	{"overtime/weeks", "overtime_week", func(m map[string]any) string {
		return fmt.Sprintf("overtime_week %s heads=%d minutes=%d over=%d uncounted=%d", m["week_start"], n(m, "scheduled_heads"), n(m, "scheduled_minutes"), n(m, "overtime_minutes"), n(m, "heads_without_threshold"))
	}},
	{"stability", "stability", func(m map[string]any) string {
		return fmt.Sprintf("stability %s added=%d removed=%d", m["week_start"], n(m, "late_added"), n(m, "late_removed"))
	}},
	{"adherence", "adherence", func(m map[string]any) string {
		return fmt.Sprintf("adherence %s %s heads=%d no_shows=%d late=%d", m["shift_date"], m["shift_code"], n(m, "scheduled_heads"), n(m, "no_shows"), n(m, "late_starts"))
	}},
	{"flex", "flex", func(m map[string]any) string {
		return fmt.Sprintf("flex %s vet=%d filled=%d ended_offered=%d ended_accepted=%d vto=%d vto_offered=%d vto_accepted=%d", m["shift_date"], n(m, "vet_offers_opened"),
			n(m, "vet_offers_filled"), n(m, "vet_ended_heads_offered"), n(m, "vet_ended_heads_accepted"), n(m, "vto_offers_opened"), n(m, "vto_heads_offered"), n(m, "vto_heads_accepted"))
	}},
}

// projector is the built projector running as a child process.
type projector struct {
	cmd    *exec.Cmd
	exited chan error
	admin  string
	group  string
}

// startProjector builds the projector, runs it over the database and the broker, and returns once its /readyz answers 200.
func startProjector(t *testing.T, dsn string) *projector {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "scheduling-projector")
	if out, err := exec.Command("go", "build", "-o", bin, "../scheduling-projector").CombinedOutput(); err != nil {
		t.Fatalf("go build the projector: %v\n%s", err, out)
	}
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic)
	kafkatest.EnsureTopic(t, inboundkafka.KPITopic+inboundkafka.KPIDLQTopicSuffix)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &projector{admin: ln.Addr().String(), group: fmt.Sprintf("kpi-e2e-%d", time.Now().UnixNano()), exited: make(chan error, 1)}
	_ = ln.Close()
	p.cmd = exec.Command(bin)
	p.cmd.Env = append(os.Environ(), "ANALYTICS_DATABASE_URL="+dsn, "KAFKA_BROKERS="+strings.Join(kafkatest.Brokers(t), ","),
		"ANALYTICS_CONSUMER_GROUP="+p.group, "ADMIN_ADDR="+p.admin, "SHUTDOWN_DRAIN_DELAY=0s", "LOG_LEVEL=error")
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.exited <- p.cmd.Wait() }()
	t.Cleanup(func() { _ = p.cmd.Process.Kill() })
	p.waitReady(t)
	return p
}

func (p *projector) waitReady(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get("http://" + p.admin + "/readyz"); err == nil {
			code := resp.StatusCode
			_ = resp.Body.Close()
			if code == 200 {
				return
			}
		}
		select {
		case err := <-p.exited:
			t.Fatalf("the projector exited before it was ready: %v", err)
		default:
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the projector was not ready within 60s")
}

// feed puts the messages on the topic and waits until the projector's group has committed past them.
func (p *projector) feed(t *testing.T, messages [][]byte) {
	t.Helper()
	end := kafkatest.EndOffset(t, inboundkafka.KPITopic) + int64(len(messages))
	out := make([]kafkatest.Message, len(messages))
	for i, m := range messages {
		out[i] = kafkatest.Message{Key: "k", Value: m}
	}
	kafkatest.Produce(t, inboundkafka.KPITopic, out...)
	deadline := time.Now().Add(120 * time.Second)
	for kafkatest.CommittedOffset(t, p.group, inboundkafka.KPITopic) < end {
		if time.Now().After(deadline) {
			t.Fatal("the projector did not commit the stream within 120s")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// terminate sends SIGTERM and expects a clean end.
func (p *projector) terminate(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.exited:
		if err != nil {
			t.Errorf("the projector did not stop cleanly on SIGTERM: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Error("the projector did not stop on SIGTERM")
	}
}

// linesOf keeps the lines of text that start with the prefix.
func linesOf(text, prefix string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Events in, reports out, with both binaries as real processes of one image: the projector is built and run as a child, the
// stream goes through a real broker into a real Postgres, the reports process serves it, and what it answers over HTTP equals the
// figures recomputed from the stream alone.
func TestEventsInReportsOutThroughTheTwoProcesses(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	p := startProjector(t, dsn)
	messages := kpistream.Generate(4, 60)
	p.feed(t, messages)

	b := bootAt(t, dsn, kpistream.AsOf)
	var got strings.Builder
	for _, r := range reportLines {
		code, _, body := b.do("GET", "/reports/"+r.path+"?site="+kpistream.SiteA+"&from=2027-01-01&to=2027-01-31&limit=500")
		if code != 200 || body["nextCursor"] != nil {
			t.Fatalf("/reports/%s = %d, next page %v: the comparison would be cut", r.path, code, body["nextCursor"])
		}
		got.WriteString(asText(body["items"].([]any), r.line))
	}
	want := kpistream.Expected(kpistream.SiteA, messages)
	for _, r := range reportLines {
		g, w := linesOf(got.String(), r.label+" "), linesOf(want, r.label+" ")
		if g != w || w == "" {
			t.Errorf("%s over HTTP differs from the recomputation\n--- http\n%s\n--- recomputed\n%s", r.path, g, w)
		}
	}
	if code, _, fresh := b.do("GET", "/reports/freshness"); code != 200 || fresh["last_event_at"] == nil {
		t.Errorf("freshness = %d %v: the projection holds events", code, fresh)
	}
	p.terminate(t)
}
