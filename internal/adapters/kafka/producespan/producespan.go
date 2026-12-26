// Package producespan opens one producer span per published Kafka message, relayed outbox rows and dead letters alike.
package producespan

import (
	"context"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	tracerName  = "github.com/claudioed/workforce-scheduling/internal/adapters/kafka/producespan"
	traceparent = "traceparent"
	tracestate  = "tracestate"
)

// Start opens the span of sending msg to topic. A message that carries a trace context continues it and has it replaced
// by the producer span's; one without stays as it is. msg's headers are copied, never changed in place. end records a
// failed send by class only and ends the span.
func Start(ctx context.Context, topic string, msg *segmentio.Message) (context.Context, func(error)) {
	carrier := propagation.MapCarrier{}
	for _, h := range msg.Headers {
		if h.Key == traceparent || h.Key == tracestate {
			carrier[h.Key] = string(h.Value)
		}
	}
	if carrier[traceparent] != "" {
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	ctx, span := otel.Tracer(tracerName).Start(ctx, "kafka.produce "+topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(semconv.MessagingSystemKafka, semconv.MessagingDestinationName(topic), semconv.MessagingOperationName("send")))
	if carrier[traceparent] != "" {
		out := propagation.MapCarrier{}
		otel.GetTextMapPropagator().Inject(ctx, out)
		headers := append([]segmentio.Header(nil), msg.Headers...)
		for i, h := range headers {
			if v := out[h.Key]; v != "" {
				headers[i].Value = []byte(v)
			}
		}
		msg.Headers = headers
	}
	return ctx, func(err error) {
		if err != nil {
			span.SetStatus(codes.Error, "send failed")
		}
		span.End()
	}
}
