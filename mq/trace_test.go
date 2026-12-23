package mq

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel/trace"
)

// The trace goes through a NATS header under the W3C key as other clients
// expect it, not canonicalised.
func TestHeaderCarrierKeepsTheW3CKey(t *testing.T) {
	rec := tracingtest.New(t)
	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	defer req.End()

	h := nats.Header{}
	rec.Inject(ctx, HeaderCarrier(h))
	assert.NotEmpty(t, h["traceparent"])

	got := trace.SpanContextFromContext(rec.Extract(context.Background(), HeaderCarrier(h)))
	assert.Equal(t, req.SpanContext().TraceID(), got.TraceID())
	assert.True(t, got.IsRemote())
}

func TestPublishMessageIsAProducerSpanInTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	h := nats.Header{}
	_, span := rec.StartPublish(ctx, PublishMessage("orders.created", h))
	span.End()
	req.End()

	got := rec.Named("send orders.created")
	require.Len(t, got, 1)
	assert.Equal(t, trace.SpanKindProducer, got[0].SpanKind())
	assert.Equal(t, req.SpanContext().TraceID(), got[0].SpanContext().TraceID())
	assert.NotEmpty(t, h["traceparent"], "StartPublish writes the trace into the header")
	attrs := map[string]string{}
	for _, a := range got[0].Attributes() {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	assert.Equal(t, "nats", attrs["messaging.system.name"])
}
