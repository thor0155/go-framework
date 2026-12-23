package mq

import (
	"context"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// tracer records the spans of publishing and handling messages.
var tracer = otel.Tracer("github.com/thor0155/go-framework/mq")

// system is the messaging.system.name of the spans.
var system = semconv.MessagingSystemNameKey.String("nats")

// headerCarrier lets the propagator read and write a NATS header. Its keys
// are kept as given ("traceparent"), as other languages' clients expect:
// NATS header keys are case sensitive.
type headerCarrier nats.Header

func (c headerCarrier) Get(key string) string { return nats.Header(c).Get(key) }
func (c headerCarrier) Set(key, value string) { nats.Header(c).Set(key, value) }
func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}

// InjectTrace writes ctx's trace context (W3C traceparent, tracestate,
// baggage) into h, a message's header. It does nothing when the process does
// not trace (package tracing), as do ExtractTrace, StartPublish and
// StartConsume.
func InjectTrace(ctx context.Context, h nats.Header) {
	if !tracing.Enabled() {
		return
	}
	otel.GetTextMapPropagator().Inject(ctx, headerCarrier(h))
}

// ExtractTrace returns ctx in the trace that h, a message's header, carries.
func ExtractTrace(ctx context.Context, h nats.Header) context.Context {
	if len(h) == 0 || !tracing.Enabled() {
		return ctx
	}
	return otel.GetTextMapPropagator().Extract(ctx, headerCarrier(h))
}

// StartPublish starts the producer span of publishing to subject, named
// "send <subject>", in ctx's trace. Inject its context into the message with
// InjectTrace, and end it when the publish returns.
func StartPublish(ctx context.Context, subject string) (context.Context, trace.Span) {
	if !tracing.Enabled() {
		return ctx, noop.Span{}
	}
	return tracer.Start(ctx, "send "+subject, trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
		system, semconv.MessagingOperationTypeSend, semconv.MessagingDestinationNameKey.String(subject)))
}

// StartConsume starts the consumer span of handling msg, named "process
// <subject>", in the trace the message carries (a child of the span that
// published it), or in a new trace when it carries none. Handle the message
// in the returned context, and end the span when done.
//
//	func (c *Consumer) handle(msg jetstream.Msg) {
//		ctx, span := mq.StartConsume(c.ctx, msg)
//		defer span.End()
//		...
//	}
func StartConsume(ctx context.Context, msg jetstream.Msg) (context.Context, trace.Span) {
	if !tracing.Enabled() {
		return ctx, noop.Span{}
	}
	ctx = ExtractTrace(ctx, msg.Headers())
	attrs := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(
		system, semconv.MessagingOperationTypeProcess, semconv.MessagingDestinationNameKey.String(msg.Subject()))}
	if md, err := msg.Metadata(); err == nil {
		attrs = append(attrs, trace.WithAttributes(semconv.MessagingConsumerGroupNameKey.String(md.Consumer)))
	}
	return tracer.Start(ctx, "process "+msg.Subject(), attrs...)
}

var _ propagation.TextMapCarrier = headerCarrier(nil)
