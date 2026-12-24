package kafka

import (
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
	"gopkg.in/yaml.v3"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var errStore = errors.New("the database is down")

// fakeReader serves its queue and then cancels the context it was given by Run, so Run returns nil: a loop driven to the
// end without a sleep.
type fakeReader struct {
	queue     []segmentio.Message
	committed []segmentio.Message
	commitErr error
	cancel    context.CancelFunc
}

func (r *fakeReader) FetchMessage(ctx context.Context) (segmentio.Message, error) {
	if len(r.queue) == 0 {
		r.cancel()
		return segmentio.Message{}, ctx.Err()
	}
	m := r.queue[0]
	r.queue = r.queue[1:]
	return m, nil
}

func (r *fakeReader) CommitMessages(_ context.Context, msgs ...segmentio.Message) error {
	if r.commitErr != nil {
		return r.commitErr
	}
	r.committed = append(r.committed, msgs...)
	return nil
}

func (r *fakeReader) Close() error { return nil }

type fakeDLQ struct {
	written []segmentio.Message
	err     error
}

func (d *fakeDLQ) WriteMessages(_ context.Context, msgs ...segmentio.Message) error {
	if d.err != nil {
		return d.err
	}
	d.written = append(d.written, msgs...)
	return nil
}

func (d *fakeDLQ) Close() error { return nil }

// recordingObserver keeps the outcome of every message: the counters a test waits on instead of sleeping.
type recordingObserver struct {
	mu       sync.Mutex
	outcomes []string
	applied  int
}

func (o *recordingObserver) MessageHandled(_ context.Context, outcome string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.outcomes = append(o.outcomes, outcome)
}

func (o *recordingObserver) Applied(context.Context, time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.applied++
}

func (o *recordingObserver) count(outcome string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, got := range o.outcomes {
		if got == outcome {
			n++
		}
	}
	return n
}

// harness is a consumer over the in-memory twin with a fake message source.
type harness struct {
	consumer *LabourPlanConsumer
	reader   *fakeReader
	dlq      *fakeDLQ
	store    *memory.Store
	observer *recordingObserver
	applier  labourPlanApplier
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	s := memory.NewStore()
	rec := &usecases.RecordLabourRequirement{
		Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s,
		Clock: memory.NewFixedClock(time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)), Events: s,
	}
	h := &harness{reader: &fakeReader{}, dlq: &fakeDLQ{}, store: s, observer: &recordingObserver{}, applier: rec}
	h.build(t, rec)
	return h
}

// build wires the consumer over an applier (a decorator of the real one, in the policy tests).
func (h *harness) build(t *testing.T, apply labourPlanApplier) {
	t.Helper()
	h.applier = apply
	h.consumer = newLabourPlanConsumer(h.reader, h.dlq, apply, h.observer, slog.New(slog.DiscardHandler))
	h.consumer.retryInitial, h.consumer.retryMax = time.Millisecond, 4*time.Millisecond
}

// run serves the messages and returns what Run returned once the queue is empty.
func (h *harness) run(t *testing.T, msgs ...segmentio.Message) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.reader.queue, h.reader.cancel = msgs, cancel
	return h.consumer.Run(ctx)
}

func (h *harness) mustRun(t *testing.T, msgs ...segmentio.Message) {
	t.Helper()
	if err := h.run(t, msgs...); err != nil {
		t.Fatalf("Run = %v", err)
	}
}

func (h *harness) row(t *testing.T, shift, path string) coverage.Row {
	t.Helper()
	r, err := h.store.CoverageReader().Get(context.Background(), coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: shared.QualificationName(path)})
	if err != nil {
		t.Fatal(err)
	}
	return r.Row
}

// --- the producer's own examples -------------------------------------------

// pinnedSpec is the part of the producer's AsyncAPI the tests read.
type pinnedSpec struct {
	Channels map[string]struct {
		Address   string `yaml:"address"`
		Subscribe *struct {
			Message struct {
				OneOf []struct {
					Ref string `yaml:"$ref"`
				} `yaml:"oneOf"`
			} `yaml:"message"`
		} `yaml:"subscribe"`
	} `yaml:"channels"`
	Components struct {
		Messages map[string]struct {
			Examples []struct {
				Name    string         `yaml:"name"`
				Payload map[string]any `yaml:"payload"`
			} `yaml:"examples"`
		} `yaml:"messages"`
	} `yaml:"components"`
}

func loadPinned(t *testing.T) *pinnedSpec {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "warehouse-planning.asyncapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var s pinnedSpec
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatalf("parse the pinned spec: %v", err)
	}
	return &s
}

// example returns a deep copy of the producer's example payload, so a test may break it.
func example(t *testing.T, message, name string) map[string]any {
	t.Helper()
	for _, ex := range loadPinned(t).Components.Messages[message].Examples {
		if ex.Name == name {
			var out map[string]any
			raw, err := json.Marshal(ex.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("the pinned spec has no example %s/%s", message, name)
	return nil
}

// messageOf is the Kafka message of an event: the key is the subject, as the producer writes it.
func messageOf(t *testing.T, event map[string]any) segmentio.Message {
	t.Helper()
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	subject, _ := event["subject"].(string)
	return segmentio.Message{Topic: LabourPlanTopic, Key: []byte(subject), Value: raw}
}

// withData sets data fields of an example; a nil value removes the field.
func withData(event map[string]any, fields map[string]any) map[string]any {
	data := event["data"].(map[string]any)
	for k, v := range fields {
		if v == nil {
			delete(data, k)
		} else {
			data[k] = v
		}
	}
	return event
}

const namedShift = "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"

func coverageListAll() repository.CoverageFilter { return repository.CoverageFilter{Limit: 1000} }

// withKey is the subject of an event as it stands.
func withKey(event map[string]any) string { s, _ := event["subject"].(string); return s }
