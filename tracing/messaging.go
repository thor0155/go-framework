package tracing

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Message describes a message for its span, whatever the broker; a broker's
// package builds it (mq.PublishMessage, mq.ConsumeMessage).
type Message struct {
	System        string                     // messaging.system.name: "nats", "kafka"
	Destination   string                     // the NATS subject, the Kafka topic
	Carrier       propagation.TextMapCarrier // the message's header; nil: carries no trace
	ConsumerGroup string                     // consuming: the durable consumer, the Kafka group; optional
	Attributes    []attribute.KeyValue       // the broker's own, e.g. a Kafka partition; optional
}

// Inject implements Propagator.
func (t *Tracing) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	if !t.Active() || carrier == nil {
		return
	}
	t.prop.Inject(ctx, carrier)
}

// Extract implements Propagator.
func (t *Tracing) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	if !t.Active() || carrier == nil {
		return ctx
	}
	return t.prop.Extract(ctx, carrier)
}

// StartPublish implements Messaging.
func (t *Tracing) StartPublish(ctx context.Context, m Message) (context.Context, trace.Span) {
	if !t.Active() {
		return ctx, noop.Span{}
	}
	ctx, span := t.Tracer(instrumentation).Start(ctx, "send "+m.Destination,
		trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(m.attributes(semconv.MessagingOperationTypeSend)...))
	t.Inject(ctx, m.Carrier)
	return ctx, span
}

// StartConsume implements Messaging.
func (t *Tracing) StartConsume(ctx context.Context, m Message) (context.Context, trace.Span) {
	if !t.Active() {
		return ctx, noop.Span{}
	}
	ctx = t.Extract(ctx, m.Carrier)
	attrs := m.attributes(semconv.MessagingOperationTypeProcess)
	if m.ConsumerGroup != "" {
		attrs = append(attrs, semconv.MessagingConsumerGroupNameKey.String(m.ConsumerGroup))
	}
	return t.Tracer(instrumentation).Start(ctx, "process "+m.Destination,
		trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attrs...))
}

func (m Message) attributes(op attribute.KeyValue) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, len(m.Attributes)+4)
	attrs = append(attrs, semconv.MessagingSystemNameKey.String(m.System), op,
		semconv.MessagingDestinationNameKey.String(m.Destination))
	return append(attrs, m.Attributes...)
}

// End ends span, recording err and marking the span failed when err is not
// nil.
func End(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
	}
	span.End()
}
