package mq

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel/trace"
)

func TestTraceGoesThroughAHeader(t *testing.T) {
	tracingtest.Recorder()
	ctx, span := tracer.Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()

	h := nats.Header{}
	InjectTrace(ctx, h)
	assert.NotEmpty(t, h["traceparent"], "the W3C key as other clients expect it, not canonicalised")

	got := trace.SpanContextFromContext(ExtractTrace(context.Background(), h))
	assert.Equal(t, span.SpanContext().TraceID(), got.TraceID())
	assert.True(t, got.IsRemote())
}

func TestExtractTraceWithoutHeader(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, ctx, ExtractTrace(ctx, nil))
	assert.False(t, trace.SpanContextFromContext(ExtractTrace(ctx, nats.Header{"x": {"y"}})).IsValid())
}

func TestStartPublishIsAProducerSpanInTheTrace(t *testing.T) {
	tracingtest.Recorder()
	ctx, req := tracer.Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	_, span := StartPublish(ctx, "orders.created")
	span.End()
	req.End()

	got := tracingtest.Ended("send orders.created")
	if assert.Len(t, got, 1) {
		assert.Equal(t, trace.SpanKindProducer, got[0].SpanKind())
		assert.Equal(t, req.SpanContext().TraceID(), got[0].SpanContext().TraceID())
	}
}

// With tracing off, nothing goes into the header and no span starts.
func TestUntracedWhenTracingIsOff(t *testing.T) {
	rec := tracingtest.Recorder()
	ctx, req := tracer.Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	defer req.End()
	tracingtest.Disabled(t)
	before := len(rec.Ended())

	h := nats.Header{}
	InjectTrace(ctx, h)
	assert.Empty(t, h)
	pctx, span := StartPublish(ctx, "orders.created")
	span.End()
	assert.Equal(t, ctx, pctx)
	assert.Len(t, rec.Ended(), before)
}
