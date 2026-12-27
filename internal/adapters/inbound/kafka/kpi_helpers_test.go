package kafka

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// golden reads the golden CloudEvents message the producer's own encoder is tested to emit: the consumer reads the producer's
// messages, byte for byte.
func golden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "outbound", "events", "testdata", name+".golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(raw)
}

// edited returns raw with its top-level attributes and its data changed by the two functions (either may be nil).
func edited(t *testing.T, raw []byte, top, data func(map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if top != nil {
		top(m)
	}
	if data != nil {
		data(m["data"].(map[string]any))
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func kpiMsg(value []byte) segmentio.Message {
	return segmentio.Message{Topic: KPITopic, Key: []byte("k"), Value: value}
}

// scriptedReader serves a script of fetch steps and then waits for the context to end; every commit answers the next scripted
// error (nil after the script), and a commit that succeeds is recorded.
type scriptedReader struct {
	mu         sync.Mutex
	steps      []fetchStep
	commitErrs []error
	committed  []segmentio.Message
	commitCall int
	cancel     context.CancelFunc
}

type fetchStep struct {
	msg segmentio.Message
	err error
}

func (r *scriptedReader) FetchMessage(ctx context.Context) (segmentio.Message, error) {
	r.mu.Lock()
	if len(r.steps) == 0 {
		r.mu.Unlock()
		r.cancel()
		<-ctx.Done()
		return segmentio.Message{}, ctx.Err()
	}
	s := r.steps[0]
	r.steps = r.steps[1:]
	r.mu.Unlock()
	return s.msg, s.err
}

func (r *scriptedReader) CommitMessages(_ context.Context, msgs ...segmentio.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var err error
	if r.commitCall < len(r.commitErrs) {
		err = r.commitErrs[r.commitCall]
	}
	r.commitCall++
	if err == nil {
		r.committed = append(r.committed, msgs...)
	}
	return err
}

func (r *scriptedReader) Close() error { return nil }

// kpiHarness is the projector's consumer over the in-memory twin with a scripted message source.
type kpiHarness struct {
	consumer *KPIConsumer
	reader   *scriptedReader
	dlq      *fakeDLQ
	store    *memory.KPIStore
	observer *recordingObserver
	logs     *bytes.Buffer
}

func newKPIHarness(t *testing.T) *kpiHarness {
	t.Helper()
	store := memory.NewKPIStore()
	h := &kpiHarness{reader: &scriptedReader{}, dlq: &fakeDLQ{}, store: store, observer: &recordingObserver{}, logs: &bytes.Buffer{}}
	h.build(&usecases.ProjectKPI{Store: store})
	return h
}

func (h *kpiHarness) build(apply kpiApplier) {
	h.consumer = newKPIConsumer(h.reader, h.dlq, apply, h.observer, slog.New(slog.NewJSONHandler(h.logs, nil)))
	h.consumer.retryInitial, h.consumer.retryMax = time.Millisecond, 4*time.Millisecond
}

// run serves the steps and returns what Run returned once the script is spent.
func (h *kpiHarness) run(steps ...fetchStep) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.reader.steps, h.reader.cancel = steps, cancel
	return h.consumer.Run(ctx)
}

func (h *kpiHarness) mustRun(t *testing.T, msgs ...[]byte) {
	t.Helper()
	steps := make([]fetchStep, len(msgs))
	for i, m := range msgs {
		steps[i] = fetchStep{msg: kpiMsg(m)}
	}
	if err := h.run(steps...); err != nil {
		t.Fatalf("Run = %v", err)
	}
}

func (h *kpiHarness) committed() int {
	h.reader.mu.Lock()
	defer h.reader.mu.Unlock()
	return len(h.reader.committed)
}

// stubApplier answers from a script: the errors in order, then the real use case.
type stubApplier struct {
	errs  []error
	next  kpiApplier
	calls int
}

func (s *stubApplier) Execute(ctx context.Context, ev repository.KPIEvent, f kpi.Fact) (string, error) {
	s.calls++
	if s.calls <= len(s.errs) {
		return "", s.errs[s.calls-1]
	}
	return s.next.Execute(ctx, ev, f)
}

var errDatabaseDown = errors.New("connection refused")
