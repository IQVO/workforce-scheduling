package producespan_test

import (
	"context"
	"errors"
	"testing"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/producespan"
)

const stored = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"

func recorded(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(nooptrace.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
	return sr
}

func TestTheStoredContextIsContinuedAndReplaced(t *testing.T) {
	sr := recorded(t)
	headers := []segmentio.Header{{Key: "content-type", Value: []byte("c")}, {Key: "traceparent", Value: []byte(stored)}}
	msg := segmentio.Message{Headers: headers}
	_, end := producespan.Start(context.Background(), "t", &msg)
	end(nil)
	s := sr.Ended()[0]
	if s.Name() != "kafka.produce t" || s.SpanKind() != trace.SpanKindProducer || s.Parent().SpanID().String() != "b7ad6b7169203331" {
		t.Fatalf("span = %s %v parent %s", s.Name(), s.SpanKind(), s.Parent().SpanID())
	}
	want := "00-" + s.SpanContext().TraceID().String() + "-" + s.SpanContext().SpanID().String() + "-01"
	if got := string(msg.Headers[1].Value); got != want {
		t.Errorf("traceparent = %s, want %s", got, want)
	}
	if string(headers[1].Value) != stored {
		t.Error("the caller's headers were changed in place")
	}
}

func TestAMessageWithoutContextStaysAsItIsAndAFailureMarksTheSpan(t *testing.T) {
	sr := recorded(t)
	msg := segmentio.Message{Headers: []segmentio.Header{{Key: "content-type", Value: []byte("c")}}}
	_, end := producespan.Start(context.Background(), "t", &msg)
	end(errors.New("key ASSOC-1 refused"))
	if len(msg.Headers) != 1 {
		t.Errorf("headers = %v", msg.Headers)
	}
	if st := sr.Ended()[0].Status(); st.Code != codes.Error || st.Description != "send failed" {
		t.Errorf("status = %+v", st)
	}
}
