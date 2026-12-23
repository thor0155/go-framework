package realtime

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	reqTraced MessageType = 50 // traced; the handler reports its span
	reqFailed MessageType = 51 // traced; the handler fails
)

type tracedHandlers struct{ spans chan trace.SpanContext }

func (h tracedHandlers) Register(r *Router) {
	r.Trace(reqTraced, "Traced")
	r.Trace(reqFailed, "Failed")
	r.OnStream(reqTraced, func(ctx Context) error {
		h.spans <- trace.SpanContextFromContext(ctx)
		return ctx.Reply(respEcho, ctx.Payload())
	})
	r.OnStream(reqFailed, func(Context) error { return errors.New("boom") })
}

func endedSpan(t *testing.T, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	var got []sdktrace.ReadOnlySpan
	require.Eventually(t, func() bool { // the span ends after the reply went out
		got = tracingtest.Ended(name)
		return len(got) > 0
	}, 2*time.Second, 10*time.Millisecond)
	return got[len(got)-1]
}

func TestTracedMessageGetsASpan(t *testing.T) {
	tracingtest.Recorder()
	h := tracedHandlers{spans: make(chan trace.SpanContext, 1)}
	nodes := newCluster(t, 1, h)
	c, sid := login(t, nodes[0], "u1", false)

	c.primary.send(reqTraced, "hi")
	assert.Equal(t, respEcho, c.primary.recv(t).Type)
	inHandler := <-h.spans
	span := endedSpan(t, "realtime Traced")
	assert.Equal(t, span.SpanContext().SpanID(), inHandler.SpanID(), "handlers run in the span")
	assert.Equal(t, trace.SpanKindServer, span.SpanKind())
	assert.False(t, span.Parent().IsValid(), "a message starts a trace")
	attrs := map[string]any{}
	for _, a := range span.Attributes() {
		attrs[string(a.Key)] = a.Value.AsInterface()
	}
	assert.Equal(t, sid, attrs["realtime.session"])
	assert.EqualValues(t, reqTraced, attrs["realtime.message.type"])
}

func TestFailedTracedMessageMarksItsSpan(t *testing.T) {
	tracingtest.Recorder()
	nodes := newCluster(t, 1, tracedHandlers{spans: make(chan trace.SpanContext, 1)})
	c, _ := login(t, nodes[0], "u1", false)
	c.primary.send(reqFailed, "")
	span := endedSpan(t, "realtime Failed")
	assert.Equal(t, otelcodes.Error, span.Status().Code)
	assert.Equal(t, "boom", span.Status().Description)
}

// Only the types Router.Trace names get a span: not the handshake, not the
// others.
func TestUntracedMessagesGetNoSpan(t *testing.T) {
	rec := tracingtest.Recorder()
	before := len(rec.Ended())
	nodes := newCluster(t, 1)
	c, _ := login(t, nodes[0], "u1", false)
	c.primary.send(reqEcho, "hi")
	assert.Equal(t, respEcho, c.primary.recv(t).Type)
	time.Sleep(50 * time.Millisecond)
	for _, s := range rec.Ended()[before:] {
		assert.NotContains(t, s.Name(), "realtime", s.Name())
	}
}

// With tracing off, a type Router.Trace names gets no span.
func TestTracedMessageUntracedWhenTracingIsOff(t *testing.T) {
	rec := tracingtest.Recorder()
	tracingtest.Disabled(t)
	before := len(rec.Ended())
	h := tracedHandlers{spans: make(chan trace.SpanContext, 1)}
	nodes := newCluster(t, 1, h)
	c, _ := login(t, nodes[0], "u1", false)

	c.primary.send(reqTraced, "hi")
	assert.Equal(t, respEcho, c.primary.recv(t).Type)
	assert.False(t, (<-h.spans).IsValid(), "handlers run in no span")
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, rec.Ended(), before)
}
